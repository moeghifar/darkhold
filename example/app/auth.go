package app

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/flexstack/uuid"
	json "github.com/goccy/go-json"
	"github.com/uptrace/bun"
	"golang.org/x/crypto/argon2"

	darkhold "github.com/moeghifar/darkhold/pkg"
)

// Auth implements the user and authentication use case on top of Darkhold's
// content types: users, user_identities, user_credentials, user_sessions,
// user_histories, user_tokens.
//
// # What is real here and what is scaffolding
//
// Real, and the point of this file: every write derives its unique_key with
// darkhold.BuildUniqueKey, so uniqueness is enforced by Postgres. Registering a
// second account on the same email fails on the index, inside the transaction,
// with no pre-check and no race.
//
// Scaffolding, because Darkhold has not built it yet:
//
//   - writeObject inserts into `objects` directly. Milestone M2 replaces it with
//     an object service that does the same validation and key derivation.
//   - authProjections is hand-written. Milestone M1's Compile() derives exactly
//     this from the x- annotations in each schema.
//   - Nothing writes darkhold_object_index (M3), so queries here go through unique_key
//     and the primary key only. That is not a limitation of the demo — it is how
//     the hot paths are designed to work.
type Auth struct {
	db      bun.IDB
	schemas darkhold.SchemaService

	// identityKey is the HMAC key for identifier hashes, and sessionKey for
	// token hashes. Separate keys so compromising one does not read the other.
	// In production these come from a KMS and are rotated; key_version on
	// user_identities exists for exactly that.
	identityKey []byte
	sessionKey  []byte
}

// NewAuth wires the auth use case. Keys are the caller's to supply and rotate.
func NewAuth(db bun.IDB, identityKey, sessionKey []byte) *Auth {
	return &Auth{
		db:          db,
		schemas:     darkhold.NewSchemaService(darkhold.NewSchemaRepository(db)),
		identityKey: identityKey,
		sessionKey:  sessionKey,
	}
}

// ErrInvalidCredentials is returned for every authentication failure.
//
// One error for "no such identity", "wrong password" and "credential revoked",
// deliberately: distinguishing them tells an attacker which emails are
// registered.
var ErrInvalidCredentials = errors.New("invalid credentials")

// ErrAccountNotUsable covers blocked, locked-out and not-yet-activated accounts.
var ErrAccountNotUsable = errors.New("account is not usable")

// authProjections is what Compile() will produce from each schema's x-unique
// annotations. Order matters: it fixes the segment order of unique_key, and a
// key built in a different order would not collide with the rows already
// stored — silently disabling the constraint instead of failing.
var authProjections = map[string]*darkhold.Projection{
	// No x-unique fields: identity lives in user_identities, so the key falls
	// back to users:<id>.
	"users": {SchemaKey: "users", Version: 1},

	"user_identities": {SchemaKey: "user_identities", Version: 1, Directives: []darkhold.IndexDirective{
		{Path: "kind", ValueType: darkhold.ValueString, IsUnique: true},
		{Path: "hash", ValueType: darkhold.ValueString, IsUnique: true},
	}},

	"user_credentials": {SchemaKey: "user_credentials", Version: 1, Directives: []darkhold.IndexDirective{
		{Path: "kind", ValueType: darkhold.ValueString, IsUnique: true},
		{Path: "provider", ValueType: darkhold.ValueString, IsUnique: true},
		{Path: "subject", ValueType: darkhold.ValueString, IsUnique: true},
	}},

	"user_sessions": {SchemaKey: "user_sessions", Version: 1, Directives: []darkhold.IndexDirective{
		{Path: "hash_session_token", ValueType: darkhold.ValueString, IsUnique: true},
	}},

	// Append-only, no natural key.
	"user_histories": {SchemaKey: "user_histories", Version: 1},

	"user_tokens": {SchemaKey: "user_tokens", Version: 1, Directives: []darkhold.IndexDirective{
		{Path: "kind", ValueType: darkhold.ValueString, IsUnique: true},
		{Path: "hash", ValueType: darkhold.ValueString, IsUnique: true},
	}},
}

// ---------------------------------------------------------------------------
// Signup
// ---------------------------------------------------------------------------

// SignUpResult reports what a signup produced.
type SignUpResult struct {
	UserID          uuid.UUID
	ActivationToken string
}

// SignUp creates an account: a user, an email identity, a password credential,
// an activation token, and the audit record — five objects in one transaction.
//
// A duplicate email surfaces as SQLSTATE 23505 on uq_darkhold_objects_unique_key, which
// callers map to 409. There is no SELECT-before-INSERT: the index is the
// enforcement point, and a pre-check would be racy.
func (a *Auth) SignUp(ctx context.Context, email, password string) (SignUpResult, error) {
	db, ok := a.db.(*bun.DB)
	if !ok {
		return SignUpResult{}, fmt.Errorf("SignUp needs a *bun.DB to open a transaction")
	}

	var out SignUpResult

	err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		w := a.writer(tx)
		now := time.Now().UTC()

		userID, err := w.write(ctx, "users", map[string]any{
			"state": "PENDING_ACTIVATION",
			// Real deployments put the AEAD ciphertext of name/email/phone here.
			// It is never indexed, so it never reaches object_index — which is a
			// plaintext store.
			"encrypted_profile": "AEAD(...)",
			"policy":            map[string]any{},
			"lockout":           map[string]any{"failed_count": 0},
		})
		if err != nil {
			return err
		}

		if _, err := w.write(ctx, "user_identities", map[string]any{
			"user_id":     userID.String(),
			"kind":        "EMAIL",
			"hash":        a.hashIdentity(normalizeEmail(email)),
			"is_primary":  true,
			"state":       "ACTIVE",
			"key_version": 1,
		}); err != nil {
			return err
		}

		if _, err := w.write(ctx, "user_credentials", map[string]any{
			"user_id": userID.String(),
			"kind":    "PASSWORD",
			// Empty for non-federated credentials; the segment still holds its
			// position in the key: user_credentials:PASSWORD||<user_id>
			"provider": "",
			"subject":  userID.String(),
			"secret":   hashPassword(password),
			"state":    "ACTIVE",
		}); err != nil {
			return err
		}

		token := newToken()
		if _, err := w.write(ctx, "user_tokens", map[string]any{
			"user_id":    userID.String(),
			"kind":       "ACTIVATION",
			"hash":       a.hashToken(token),
			"state":      "PENDING",
			"expires_at": now.Add(24 * time.Hour).Format(time.RFC3339),
			"attempts":   0,
		}); err != nil {
			return err
		}

		if err := a.history(ctx, w, userID, "USER_CREATED", "SUCCESS", nil); err != nil {
			return err
		}

		out = SignUpResult{UserID: userID, ActivationToken: token}
		return nil
	})
	if err != nil {
		return SignUpResult{}, err
	}

	return out, nil
}

// Activate consumes an activation token and moves the account to ACTIVE.
func (a *Auth) Activate(ctx context.Context, token string) error {
	db, ok := a.db.(*bun.DB)
	if !ok {
		return fmt.Errorf("Activate needs a *bun.DB to open a transaction")
	}

	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		w := a.writer(tx)

		// One index hit: the token's own unique_key.
		rec, err := w.byUniqueKey(ctx, "user_tokens:ACTIVATION|"+a.hashToken(token))
		if err != nil {
			return err
		}
		if state, _ := rec.data["state"].(string); state != "PENDING" {
			return fmt.Errorf("activation token already %s", strings.ToLower(state))
		}

		rec.data["state"] = "CONSUMED"
		rec.data["consumed_at"] = time.Now().UTC().Format(time.RFC3339)
		if err := w.update(ctx, "user_tokens", rec); err != nil {
			return err
		}

		userID, err := uuid.FromString(rec.data["user_id"].(string))
		if err != nil {
			return fmt.Errorf("token has no valid user_id: %w", err)
		}

		user, err := w.byID(ctx, userID)
		if err != nil {
			return err
		}
		user.data["state"] = "ACTIVE"
		// The schema's allOf/if/then requires activated_at whenever state is
		// ACTIVE. Omitting it here would fail validation inside update — which
		// is the invariant doing its job.
		user.data["activated_at"] = time.Now().UTC().Format(time.RFC3339)
		if err := w.update(ctx, "users", user); err != nil {
			return err
		}

		return a.history(ctx, w, userID, "ACCOUNT_ACTIVATED", "SUCCESS", nil)
	})
}

// ---------------------------------------------------------------------------
// Login
// ---------------------------------------------------------------------------

// LoginResult carries the tokens a successful login issues.
type LoginResult struct {
	UserID       uuid.UUID
	SessionToken string
}

// Login authenticates an email/password pair and opens a session.
//
// The lookup path is the one the design is built around: the identifier hashes
// to a unique_key, so step ① is a single index hit with no scan and no join —
// see docs/usecase/users-and-auth.md.
func (a *Auth) Login(ctx context.Context, email, password string) (LoginResult, error) {
	db, ok := a.db.(*bun.DB)
	if !ok {
		return LoginResult{}, fmt.Errorf("Login needs a *bun.DB to open a transaction")
	}

	var (
		out LoginResult
		// authErr carries an authentication failure out of the transaction
		// WITHOUT rolling it back.
		//
		// This is the subtle part. A failed login still has to write: the
		// LOGIN_FAILED audit row, and — once lockout lands — the incremented
		// failed_count. Returning the error from inside RunInTx would roll both
		// back, so brute-force attempts would leave no trace and the lockout
		// counter would never move. The transaction commits the evidence; the
		// caller gets the error afterwards.
		authErr error
	)

	err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		w := a.writer(tx)

		// ① identifier -> identity, one index hit on uq_darkhold_objects_unique_key
		identity, err := w.byUniqueKey(ctx, "user_identities:EMAIL|"+a.hashIdentity(normalizeEmail(email)))
		if errors.Is(err, darkhold.ErrNotFound) {
			// No user_id to attribute it to; the attempted identifier belongs in
			// metadata, never the audit row's indexed fields.
			if err := a.historyAnonymous(ctx, w, "LOGIN_FAILED", map[string]any{"reason": "unknown_identity"}); err != nil {
				return err
			}
			authErr = ErrInvalidCredentials
			return nil
		}
		if err != nil {
			return err
		}

		userID, err := uuid.FromString(identity.data["user_id"].(string))
		if err != nil {
			return fmt.Errorf("identity has no valid user_id: %w", err)
		}

		// ② identity.user_id -> user, by primary key
		user, err := w.byID(ctx, userID)
		if err != nil {
			return err
		}

		// ③ gate on state — in memory, no query
		if state, _ := user.data["state"].(string); state != "ACTIVE" {
			if err := a.history(ctx, w, userID, "LOGIN_FAILED", "FAILURE",
				map[string]any{"reason": "state_" + strings.ToLower(state)}); err != nil {
				return err
			}
			authErr = fmt.Errorf("%w: state is %s", ErrAccountNotUsable, state)
			return nil
		}

		// ④ password credential, one index hit
		cred, err := w.byUniqueKey(ctx, "user_credentials:PASSWORD||"+userID.String())
		if err != nil {
			return err
		}

		// ⑤ verify
		stored, _ := cred.data["secret"].(string)
		if !verifyPassword(password, stored) {
			// Where the lockout ladder increments, once M2 lands: failed_count++,
			// last_failed_at, and locked_until from policy.lockout_ladder once the
			// count crosses max_failed_attempts. All of it has to commit.
			if err := a.history(ctx, w, userID, "LOGIN_FAILED", "FAILURE",
				map[string]any{"reason": "bad_password"}); err != nil {
				return err
			}
			authErr = ErrInvalidCredentials
			return nil
		}

		now := time.Now().UTC()
		token := newToken()

		if _, err := w.write(ctx, "user_sessions", map[string]any{
			"user_id":            userID.String(),
			"hash_session_token": a.hashToken(token),
			"hash_renewal_token": a.hashToken(newToken()),
			"renewal_generation": 0,
			"state":              "ACTIVE",
			"auth_method":        "email_pass",
			"expires_at":         now.Add(12 * time.Hour).Format(time.RFC3339),
			// Never slides. Caps total session life regardless of activity.
			"absolute_expires_at": now.Add(30 * 24 * time.Hour).Format(time.RFC3339),
		}); err != nil {
			return err
		}

		if err := a.history(ctx, w, userID, "LOGIN_SUCCESS", "SUCCESS", nil); err != nil {
			return err
		}

		out = LoginResult{UserID: userID, SessionToken: token}
		return nil
	})
	if err != nil {
		return LoginResult{}, err
	}
	// The audit row is committed by now; only then does the caller learn it failed.
	if authErr != nil {
		return LoginResult{}, authErr
	}

	return out, nil
}

// Session resolves a bearer token. This is the middleware path, run on every
// authenticated request.
//
// One index hit, no object_index, no join — and deliberately no write: updating
// a last_seen field here would turn every request into a write that rewrites the
// session's index rows.
func (a *Auth) Session(ctx context.Context, token string) (map[string]any, error) {
	w := a.writer(a.db)

	rec, err := w.byUniqueKey(ctx, "user_sessions:"+a.hashToken(token))
	if err != nil {
		return nil, err
	}

	if state, _ := rec.data["state"].(string); state != "ACTIVE" {
		return nil, fmt.Errorf("session is %s", strings.ToLower(state))
	}

	expires, err := time.Parse(time.RFC3339, rec.data["expires_at"].(string))
	if err != nil {
		return nil, fmt.Errorf("session has no valid expires_at: %w", err)
	}
	if time.Now().After(expires) {
		return nil, errors.New("session expired")
	}

	return rec.data, nil
}

// Logout revokes a session.
func (a *Auth) Logout(ctx context.Context, token string) error {
	db, ok := a.db.(*bun.DB)
	if !ok {
		return fmt.Errorf("Logout needs a *bun.DB to open a transaction")
	}

	return db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		w := a.writer(tx)

		rec, err := w.byUniqueKey(ctx, "user_sessions:"+a.hashToken(token))
		if err != nil {
			return err
		}

		rec.data["state"] = "REVOKED"
		rec.data["revoked_at"] = time.Now().UTC().Format(time.RFC3339)
		rec.data["revoked_reason"] = "logout"
		if err := w.update(ctx, "user_sessions", rec); err != nil {
			return err
		}

		userID, err := uuid.FromString(rec.data["user_id"].(string))
		if err != nil {
			return fmt.Errorf("session has no valid user_id: %w", err)
		}
		return a.history(ctx, w, userID, "LOGOUT", "SUCCESS", nil)
	})
}

// ---------------------------------------------------------------------------
// Audit
// ---------------------------------------------------------------------------

func (a *Auth) history(ctx context.Context, w *objectWriter, userID uuid.UUID, activity, outcome string, meta map[string]any) error {
	data := map[string]any{
		"user_id":     userID.String(),
		"activity":    activity,
		"outcome":     outcome,
		"occurred_at": time.Now().UTC().Format(time.RFC3339),
	}
	if meta != nil {
		data["metadata"] = meta
	}

	_, err := w.write(ctx, "user_histories", data)
	return err
}

// historyAnonymous records an event with no known user — a failed login against
// an unregistered identifier still deserves an audit row.
func (a *Auth) historyAnonymous(ctx context.Context, w *objectWriter, activity string, meta map[string]any) error {
	_, err := w.write(ctx, "user_histories", map[string]any{
		"user_id":     nil,
		"activity":    activity,
		"outcome":     "FAILURE",
		"occurred_at": time.Now().UTC().Format(time.RFC3339),
		"metadata":    meta,
	})
	return err
}

// ---------------------------------------------------------------------------
// Crypto helpers
// ---------------------------------------------------------------------------

// normalizeEmail must run identically at write and at lookup. Skipping it makes
// User@x.com and user@x.com two separate accounts — the exact failure the
// identity split exists to prevent.
func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// hashIdentity is HMAC-SHA256, not a plain hash: an unkeyed digest of an email
// is trivially reversible from a wordlist.
func (a *Auth) hashIdentity(normalized string) string {
	mac := hmac.New(sha256.New, a.identityKey)
	mac.Write([]byte(normalized))
	return hex.EncodeToString(mac.Sum(nil))
}

// hashToken keeps bearer tokens out of the database. A dump yields hashes, not
// usable sessions.
func (a *Auth) hashToken(token string) string {
	mac := hmac.New(sha256.New, a.sessionKey)
	mac.Write([]byte(token))
	return hex.EncodeToString(mac.Sum(nil))
}

func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing is not a recoverable condition.
		panic("crypto/rand: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// Argon2id parameters. Tune per deployment; these are the RFC 9106 second
// recommended option.
const (
	argonTime    = 3
	argonMemory  = 64 * 1024
	argonThreads = 4
	argonKeyLen  = 32
)

func hashPassword(password string) string {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		panic("crypto/rand: " + err.Error())
	}

	key := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return "argon2id$" + hex.EncodeToString(salt) + "$" + hex.EncodeToString(key)
}

func verifyPassword(password, stored string) bool {
	parts := strings.Split(stored, "$")
	if len(parts) != 3 || parts[0] != "argon2id" {
		return false
	}

	salt, err := hex.DecodeString(parts[1])
	if err != nil {
		return false
	}
	want, err := hex.DecodeString(parts[2])
	if err != nil {
		return false
	}

	got := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)

	// Constant time: a byte-by-byte compare leaks the hash through timing.
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ---------------------------------------------------------------------------
// objectWriter — a stand-in for the M2 object service
// ---------------------------------------------------------------------------

// objectWriter performs the object write path Darkhold will own at M2:
// validate against the registered schema, derive unique_key, then insert.
//
// It writes `objects` directly. That is the documented escape hatch and it is
// used knowingly here — when the object service lands, every call below becomes
// a call into it, and the validation and key derivation move with it.
//
// What it does NOT do is populate object_index: that is the indexer, M3. Every
// read in this file is by unique_key or primary key, which is how the auth hot
// paths are designed to work anyway.
type objectWriter struct {
	db   bun.IDB
	auth *Auth
}

func (a *Auth) writer(db bun.IDB) *objectWriter {
	return &objectWriter{db: db, auth: a}
}

// record is one stored object.
type record struct {
	id   uuid.UUID
	data map[string]any
}

func (w *objectWriter) write(ctx context.Context, schemaKey string, data map[string]any) (uuid.UUID, error) {
	id := uuid.Must(uuid.NewV4())

	if err := w.validate(ctx, schemaKey, data); err != nil {
		return uuid.Nil, err
	}

	proj, ok := authProjections[schemaKey]
	if !ok {
		return uuid.Nil, fmt.Errorf("no projection for %q", schemaKey)
	}

	uniqueKey, err := darkhold.BuildUniqueKey(proj, data, id)
	if err != nil {
		return uuid.Nil, fmt.Errorf("derive unique_key for %s: %w", schemaKey, err)
	}

	body, err := json.Marshal(data)
	if err != nil {
		return uuid.Nil, fmt.Errorf("encode %s: %w", schemaKey, err)
	}

	_, err = w.db.NewInsert().
		Model(&darkhold.ObjectModel{}).
		Value("id", "?", id).
		Value("schema_key", "?", schemaKey).
		Value("unique_key", "?", uniqueKey).
		Value("data", "?::jsonb", string(body)).
		Exec(ctx)
	if err != nil {
		return uuid.Nil, fmt.Errorf("insert %s: %w", schemaKey, err)
	}

	return id, nil
}

func (w *objectWriter) update(ctx context.Context, schemaKey string, rec record) error {
	if err := w.validate(ctx, schemaKey, rec.data); err != nil {
		return err
	}

	body, err := json.Marshal(rec.data)
	if err != nil {
		return fmt.Errorf("encode %s: %w", schemaKey, err)
	}

	_, err = w.db.NewUpdate().
		Model(&darkhold.ObjectModel{}).
		Set("data = ?::jsonb", string(body)).
		Set("version = version + 1").
		Set("updated_at = now()").
		Where("id = ?", rec.id).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("update %s: %w", schemaKey, err)
	}
	return nil
}

// validate checks the payload against the schema as registered, not against a
// constant in this source file. If the two ever disagree, storage wins.
func (w *objectWriter) validate(ctx context.Context, schemaKey string, data map[string]any) error {
	schema, err := w.auth.schemas.GetByKey(ctx, schemaKey)
	if err != nil {
		return fmt.Errorf("load %s schema: %w", schemaKey, err)
	}

	payload, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode %s: %w", schemaKey, err)
	}

	if err := darkhold.ValidatePayload(schema.JSONSchema, payload); err != nil {
		return fmt.Errorf("invalid %s: %w", schemaKey, err)
	}
	return nil
}

func (w *objectWriter) byUniqueKey(ctx context.Context, uniqueKey string) (record, error) {
	var m darkhold.ObjectModel

	err := w.db.NewSelect().Model(&m).Where("unique_key = ?", uniqueKey).Scan(ctx)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return record{}, fmt.Errorf("object %q: %w", uniqueKey, darkhold.ErrNotFound)
		}
		return record{}, fmt.Errorf("select %q: %w", uniqueKey, err)
	}

	return record{id: m.ID, data: m.Data}, nil
}

func (w *objectWriter) byID(ctx context.Context, id uuid.UUID) (record, error) {
	var m darkhold.ObjectModel

	err := w.db.NewSelect().Model(&m).Where("id = ?", id).Scan(ctx)
	if err != nil {
		if strings.Contains(err.Error(), "no rows") {
			return record{}, fmt.Errorf("object %s: %w", id, darkhold.ErrNotFound)
		}
		return record{}, fmt.Errorf("select %s: %w", id, err)
	}

	return record{id: m.ID, data: m.Data}, nil
}
