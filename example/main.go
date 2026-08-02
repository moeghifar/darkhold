// Command example is a host application that embeds Darkhold as a library.
//
//	make pg-up                  # a disposable Postgres on :55432
//	go run example/main.go
//
// Override the database with DB_DSN. Everything this program does, it does
// through github.com/moeghifar/darkhold/pkg — it never runs the darkhold binary.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/pgdialect"
	"github.com/uptrace/bun/driver/pgdriver"

	"github.com/moeghifar/darkhold/example/app"
	"github.com/moeghifar/darkhold/example/migrations"
	"github.com/moeghifar/darkhold/infra"
	darkhold "github.com/moeghifar/darkhold/pkg"
)

// defaultDSN matches `make pg-up`, so the example runs with no setup.
const defaultDSN = "postgres://darkhold:darkhold@localhost:55432/darkhold?sslmode=disable"

func main() {
	if err := run(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "\nerror: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	// The host owns its logger. Darkhold never calls slog.SetDefault.
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	dsn := os.Getenv("DB_DSN")
	if dsn == "" {
		dsn = defaultDSN
	}

	// ---------------------------------------------------------------------
	// 1. The host owns the connection. Darkhold opens none.
	// ---------------------------------------------------------------------
	step("1. open the database (the host's own pool)")

	sqldb := sql.OpenDB(pgdriver.NewConnector(pgdriver.WithDSN(dsn)))
	db := bun.NewDB(sqldb, pgdialect.New())
	defer db.Close()

	if err := db.PingContext(ctx); err != nil {
		return fmt.Errorf("connect to %s — is `make pg-up` running? %w", dsn, err)
	}
	fmt.Println("   connected")

	// ---------------------------------------------------------------------
	// 2. The host owns migration timing: Darkhold's DDL and its own, one run.
	// ---------------------------------------------------------------------
	step("2. migrate — Darkhold's 00001 then the host's 00002, one migrator")

	if err := migrations.Up(ctx, db); err != nil {
		return err
	}
	fmt.Println("   schemas, objects, object_index, host_invoices")

	// The alternative for a host that does not use bun: vendor the pair.
	if dir := os.Getenv("VENDOR_SQL_TO"); dir != "" {
		written, err := migrations.Vendor(dir)
		if err != nil {
			return err
		}
		for _, p := range written {
			fmt.Println("   wrote", p)
		}
	}

	// ---------------------------------------------------------------------
	// 3. Register the content types Darkhold ships with.
	// ---------------------------------------------------------------------
	step("3. sync built-in content types (idempotent)")

	dh, err := darkhold.New(db, darkhold.Options{})
	if err != nil {
		return err
	}
	results, err := dh.SyncSchemas(ctx)
	if err != nil {
		return err
	}
	for _, r := range results {
		fmt.Printf("   %-10s v%-3d %s\n", r.Key, r.Version, r.Outcome)
	}

	// ---------------------------------------------------------------------
	// 4. The host's own application, built on the layered constructors.
	// ---------------------------------------------------------------------
	step("4. register the host's own content type")

	application := app.New(db)

	res, err := application.RegisterInvoiceType(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("   %-10s v%-3d %s\n", res.Schema.Key, res.Schema.Version, res.Outcome)

	// Run it twice to show idempotency: an unchanged body writes nothing.
	again, err := application.RegisterInvoiceType(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("   %-10s v%-3d %s  (second call)\n", again.Schema.Key, again.Schema.Version, again.Outcome)

	// ---------------------------------------------------------------------
	// 5. Validate a payload against what is actually registered.
	// ---------------------------------------------------------------------
	step("5. validate payloads against the stored schema")

	valid := []byte(`{"reference":"INV-0001","amount":250,"status":"issued","issued_at":"2026-08-02T00:00:00Z"}`)
	if err := application.ValidateInvoice(ctx, valid); err != nil {
		return fmt.Errorf("a valid invoice was rejected: %w", err)
	}
	fmt.Println("   accepted: INV-0001")

	for _, bad := range []struct{ why, payload string }{
		{"reference fails the pattern", `{"reference":"nope","amount":1,"status":"draft"}`},
		{"status outside the enum", `{"reference":"INV-0002","amount":1,"status":"void"}`},
		{"negative amount", `{"reference":"INV-0003","amount":-5,"status":"draft"}`},
		{"unknown property", `{"reference":"INV-0004","amount":1,"status":"draft","admin":true}`},
	} {
		if err := application.ValidateInvoice(ctx, []byte(bad.payload)); err == nil {
			return fmt.Errorf("%s: expected rejection, got none", bad.why)
		}
		fmt.Printf("   rejected: %s\n", bad.why)
	}

	// ---------------------------------------------------------------------
	// 6. One transaction across the host's table and Darkhold's.
	// ---------------------------------------------------------------------
	step("6. write host row + Darkhold row in one transaction")

	ref := fmt.Sprintf("INV-%04d", os.Getpid()%10000)
	if err := application.RecordInvoice(ctx, ref, 250); err != nil {
		return err
	}

	var invoices int
	if err := db.NewRaw(`SELECT count(*) FROM host_invoices`).Scan(ctx, &invoices); err != nil {
		return err
	}
	fmt.Printf("   committed %s — host_invoices now holds %d row(s)\n", ref, invoices)

	// ---------------------------------------------------------------------
	// 7. Read back: the service API, then a direct query on the row models.
	// ---------------------------------------------------------------------
	step("7. read back")

	types, err := application.ContentTypes(ctx)
	if err != nil {
		return err
	}
	fmt.Println("   registered content types:")
	for _, s := range types {
		fmt.Printf("     %-10s v%-3d %s\n", s.Key, s.Version, s.Name)
	}

	unique, err := application.UniqueFieldTypes(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("   types declaring an x-unique field: %v\n", unique)

	// Errors are matched on the sentinel, never on the message.
	if _, err := dh.Schemas.GetByKey(ctx, "does-not-exist"); !errors.Is(err, darkhold.ErrNotFound) {
		return fmt.Errorf("expected ErrNotFound, got %v", err)
	}
	fmt.Println("   unknown type returns darkhold.ErrNotFound")

	// ---------------------------------------------------------------------
	// 8. The users and auth use case, on the six built-in content types.
	// ---------------------------------------------------------------------
	if err := runAuth(ctx, db); err != nil {
		return err
	}

	step("done")
	fmt.Println("Not shown: the indexer and the query engine (M3-M4). Every read")
	fmt.Println("above goes through unique_key or the primary key, which is how the")
	fmt.Println("auth hot paths are designed to work — see docs/usecase.")

	return nil
}

// runAuth walks the user lifecycle: sign up, activate, log in, resolve a
// session, log out. See docs/usecase/users-and-auth.md.
func runAuth(ctx context.Context, db *bun.DB) error {
	step("8. users + auth — six content types, one lifecycle")

	// In production these come from a KMS and rotate independently.
	auth := app.NewAuth(db, []byte("demo-identity-key"), []byte("demo-session-key"))

	email := fmt.Sprintf("Ada.Lovelace+%d@Example.COM", os.Getpid())
	const password = "correct horse battery staple"

	// --- sign up: 5 objects, one transaction ---
	signup, err := auth.SignUp(ctx, email, password)
	if err != nil {
		return fmt.Errorf("signup: %w", err)
	}
	fmt.Printf("   signed up %s\n", email)
	fmt.Printf("     user %s, state PENDING_ACTIVATION\n", signup.UserID)
	fmt.Println("     wrote users + user_identities + user_credentials + user_tokens + user_histories")

	// --- one account per email, enforced by Postgres, not by a pre-check ---
	// Different case and whitespace: normalization must collapse them, or this
	// would succeed and create a second account.
	_, err = auth.SignUp(ctx, "  ada.lovelace+"+fmt.Sprint(os.Getpid())+"@example.com  ", password)
	switch {
	case err == nil:
		return errors.New("a duplicate email was accepted — uniqueness is not being enforced")
	case infra.IsUniqueViolation(err):
		fmt.Printf("   duplicate email rejected: SQLSTATE 23505 on %s -> 409\n",
			infra.UniqueConstraint(err))
	default:
		return fmt.Errorf("duplicate signup failed for the wrong reason: %w", err)
	}

	// --- login before activation is refused by the state gate ---
	if _, err := auth.Login(ctx, email, password); !errors.Is(err, app.ErrAccountNotUsable) {
		return fmt.Errorf("expected an inactive account to be refused, got %v", err)
	}
	fmt.Println("   login before activation refused (state gate)")

	// --- activate: consumes the token, sets state + activated_at ---
	if err := auth.Activate(ctx, signup.ActivationToken); err != nil {
		return fmt.Errorf("activate: %w", err)
	}
	fmt.Println("   activated — state ACTIVE, activated_at set")
	fmt.Println("     the schema's allOf/if/then requires activated_at whenever state is ACTIVE")

	// --- wrong password: one generic error, one audit row ---
	if _, err := auth.Login(ctx, email, "hunter2"); !errors.Is(err, app.ErrInvalidCredentials) {
		return fmt.Errorf("expected invalid credentials, got %v", err)
	}
	fmt.Println("   wrong password rejected (generic error, LOGIN_FAILED recorded)")

	// --- unknown identity: same generic error, so it leaks no registration info ---
	if _, err := auth.Login(ctx, "nobody@example.com", password); !errors.Is(err, app.ErrInvalidCredentials) {
		return fmt.Errorf("expected invalid credentials, got %v", err)
	}
	fmt.Println("   unknown email rejected with the same error — no account enumeration")

	// --- login: identifier -> unique_key, one index hit ---
	login, err := auth.Login(ctx, email, password)
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}
	fmt.Printf("   logged in — session issued for user %s\n", login.UserID)

	// --- session resolution: the middleware path ---
	session, err := auth.Session(ctx, login.SessionToken)
	if err != nil {
		return fmt.Errorf("resolve session: %w", err)
	}
	fmt.Printf("   session resolved: state=%v auth_method=%v (one index hit, no join)\n",
		session["state"], session["auth_method"])

	// --- logout, then the token is dead ---
	if err := auth.Logout(ctx, login.SessionToken); err != nil {
		return fmt.Errorf("logout: %w", err)
	}
	if _, err := auth.Session(ctx, login.SessionToken); err == nil {
		return errors.New("a revoked session still resolved")
	}
	fmt.Println("   logged out — the token no longer resolves")

	// --- the audit trail, and what the objects table now holds ---
	var counts []struct {
		SchemaKey string `bun:"schema_key"`
		N         int    `bun:"n"`
	}
	err = db.NewRaw(`SELECT schema_key, count(*) AS n FROM darkhold_objects
	                 WHERE deleted_at IS NULL GROUP BY schema_key ORDER BY schema_key`).Scan(ctx, &counts)
	if err != nil {
		return err
	}
	fmt.Println("   objects written:")
	for _, c := range counts {
		fmt.Printf("     %-18s %d\n", c.SchemaKey, c.N)
	}

	var activities []string
	err = db.NewRaw(`SELECT data->>'activity' FROM darkhold_objects
	                 WHERE schema_key = 'user_histories' ORDER BY created_at`).Scan(ctx, &activities)
	if err != nil {
		return err
	}
	fmt.Printf("   audit trail: %s\n", strings.Join(activities, " -> "))

	return nil
}

func step(title string) {
	fmt.Printf("\n=== %s\n", title)
}
