# Users and authentication

Accounts, identities, credentials, sessions, audit and one-time tokens — six
content types, still three tables.

Runnable: [`example/app/auth.go`](../../example/app/auth.go), section 8 of
`go run example/main.go`.

## The type map

| Type | Cardinality | Why it is its own type |
| --- | --- | --- |
| `users` | 1 per person | identity root, state machine, policy |
| `user_identities` | 0..N | **email and phone each need independent uniqueness** |
| `user_credentials` | 0..N | five kinds, different shapes, correlated lookup |
| `user_sessions` | 0..N | high churn, its own lifecycle |
| `user_histories` | 0..N | append-only, unbounded, separate retention |
| `user_tokens` | 0..N | short-lived, one-time |

Adding a content type is a row in `darkhold_schemas`, so six types cost nothing
structurally.

### Why identities are split out

This is the decision the rest of the model follows from.

`darkhold_objects.unique_key` enforces **one tuple per object**. Email and phone are two
*independent* constraints. Putting both on the user would give
`users:<email>|<phone>`, which enforces only the pair — two accounts could share
an email as long as their phones differed.

Splitting each identifier into its own object gives each its own key:

```
user_identities:EMAIL|9f2a7c1e…      one row, one constraint
user_identities:PHONE|4b1d88a0…      another row, another constraint
```

That also buys N identifiers per user, per-identifier verification state,
per-identifier revocation, and future kinds (`USERNAME`, `WALLET`) with no schema
change.

### Why block, lockout and policy are *not* split out

The same reasoning, run the other way. Each is 0..1, always read together with
the user, and `block` must stay consistent with `users.state`. Embedding them
lets the schema enforce that consistency:

```json
"allOf": [
  { "if":   { "properties": { "state": { "const": "BLOCKED" } }, "required": ["state"] },
    "then": { "required": ["block"] } },
  { "if":   { "properties": { "state": { "const": "ACTIVE" } }, "required": ["state"] },
    "then": { "required": ["activated_at"] } }
]
```

`state = BLOCKED ⟺ block != null` is enforced **at validation time**, by the
schema, not by application code someone can forget to call. If that invariant
ever moves into Go, the type split needs revisiting first.

## `unique_key` derivation

| Type | `x-unique` fields | Example key | Enforces |
| --- | --- | --- | --- |
| `users` | — | `users:8d578334-…` | nothing (id fallback) |
| `user_identities` | `kind`, `hash` | `user_identities:EMAIL\|9f2a…` | one account per email; one per phone |
| `user_credentials` | `kind`, `provider`, `subject` | `user_credentials:OIDC\|google\|1085…` | one link per provider-subject; one password per user |
| `user_sessions` | `hash_session_token` | `user_sessions:7d3e…` | token collision impossible |
| `user_histories` | — | `user_histories:0f1c-…` | nothing (append-only) |
| `user_tokens` | `kind`, `hash` | `user_tokens:ACTIVATION\|a1c9…` | one live token per hash |

All of it is enforced by exactly one index:

```sql
CREATE UNIQUE INDEX uq_darkhold_objects_unique_key ON darkhold_objects(unique_key) WHERE deleted_at IS NULL;
```

Absent fields keep their position — `user_credentials:PASSWORD||<user_id>` has an
empty middle segment because `provider` is `""` for non-federated credentials.
Dropping it would make `(PASSWORD, absent, x)` collide with `(PASSWORD, x)`.

### The OIDC correlation bug this fixes

`provider` and `subject` are top-level scalars **on one object**, so matching
both cannot span two different accounts. A model that stored providers and
subjects in parallel arrays could match `provider[0]` against one account and
`subject[1]` against another — an account-takeover primitive. Here it is
impossible by construction.

## Normalization is mandatory

```go
func normalizeEmail(email string) string {
    return strings.ToLower(strings.TrimSpace(email))
}
```

It must run identically at write and at lookup. Skip it and `User@x.com` and
`user@x.com` become two accounts — defeating the entire identity split. The
example proves it: the second signup uses `"  ada.lovelace+…@example.com  "`
against a registered `"Ada.Lovelace+…@Example.COM"` and is rejected by Postgres.

Phones normalize to E.164 by the same rule.

## What is stored, and what is never stored

| Value | Stored as | Indexed? |
| --- | --- | --- |
| Email, phone | `HMAC-SHA256(normalized, k_ident)`, hex | yes — the hash only |
| Name, DOB, raw contact details | `encrypted_profile`, AEAD ciphertext | **never** |
| Password | argon2id hash | **never** |
| TOTP seed | AEAD ciphertext | **never** |
| Session token, renewal token | `HMAC(token, k_session)` | yes — the hash only |
| One-time tokens | `HMAC(token, …)` | yes — the hash only |

Two rules behind that table:

**`darkhold_object_index` is a plaintext store.** Nothing in it is covered by encryption
at rest. Indexing a PII field would move that PII into a searchable plaintext
table — so `encrypted_profile`, `secret` and `metadata` carry no `x-index`, ever.

**Identifiers are HMAC'd, not hashed.** An unkeyed SHA-256 of an email address is
trivially reversible from a wordlist. The key is what makes the digest opaque,
and `key_version` on `user_identities` exists so it can be rotated.

## The flows

### Sign up

Five objects, one transaction:

```
users              state PENDING_ACTIVATION, lockout.failed_count 0
user_identities    EMAIL, HMAC(normalized email), is_primary
user_credentials   PASSWORD, provider "", subject <user_id>, argon2id secret
user_tokens        ACTIVATION, HMAC(token), expires in 24h
user_histories     USER_CREATED
```

A duplicate email surfaces as SQLSTATE `23505` on `uq_darkhold_objects_unique_key` →
**409**. There is no `SELECT` before the `INSERT`: the index is the enforcement
point, and a pre-check is racy under concurrency. Two simultaneous signups on the
same address resolve in the database, not in application logic.

### Activate

One index hit on `user_tokens:ACTIVATION|<hash>`, mark the token `CONSUMED`, set
the user to `ACTIVE`. Setting `state` without `activated_at` fails validation —
the `if/then` invariant catching a real mistake, in the example, at runtime.

### Login (`email_pass`)

```sql
-- ① identifier -> identity      one index hit, no scan, no join
SELECT * FROM darkhold_objects WHERE unique_key = 'user_identities:EMAIL|' || :hash AND deleted_at IS NULL;

-- ② identity.user_id -> user    primary key
SELECT * FROM darkhold_objects WHERE id = :user_id AND deleted_at IS NULL;

-- ③ gate: state, block, lockout  in memory, no query

-- ④ password credential          one index hit
SELECT * FROM darkhold_objects WHERE unique_key = 'user_credentials:PASSWORD||' || :user_id AND deleted_at IS NULL;

-- ⑤ verify argon2id, then open a session
```

**Three of the five steps never touch `darkhold_object_index`.** `unique_key` and the
primary key carry them. That is the point of deriving a natural key: the hottest
path in the system is index lookups on one column.

Failure returns one generic error for "no such identity", "wrong password" and
"credential revoked" alike. Distinguishing them tells an attacker which addresses
are registered.

### Resolve a session (middleware, hottest path)

```sql
SELECT * FROM darkhold_objects WHERE unique_key = 'user_sessions:' || :hash_token AND deleted_at IS NULL;
```

One index hit, no `darkhold_object_index`, no join. Then in memory: `state = ACTIVE`,
`expires_at > now()`, `absolute_expires_at > now()`, fingerprint match.

**Do not update a `last_seen` field here.** It would turn every authenticated
request into a write that rewrites all ten of the session's index rows. Batch it
or drop it.

### Renew

`hash_renewal_token` is indexed but **not** unique — 256 bits of entropy makes
collision a non-failure-mode, and one object can hold only one unique tuple.

On renewal: rotate both tokens, move the old hash to `prev_renewal_hash`,
increment `renewal_generation`, slide `expires_at` (capped at
`absolute_expires_at`, which never moves).

**A renewal request matching `prev_renewal_hash` is token theft**: the old token
was replayed, so revoke every session for that user and write
`SESSION_THEFT_DETECTED`.

### Logout

Set `state = REVOKED` and `revoked_at`, re-sync the index rows, write `LOGOUT`.
`?all=true` revokes every `ACTIVE` session for the user.

## The trap: failed logins must commit

Found while building the example, and worth stating plainly because it is easy
to get backwards.

A failed login still has to **write**: the `LOGIN_FAILED` audit row, the
incremented `lockout.failed_count`, and — once the count crosses
`max_failed_attempts` — `locked_until` from `policy.lockout_ladder`.

The obvious implementation returns the authentication error from inside the
transaction. That **rolls back the audit row and the counter**. The result is
silent and severe: brute-force attempts leave no trace, and the lockout counter
never moves, so the ladder never fires.

The transaction must commit, and the error is returned after it:

```go
var authErr error

err := db.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
    ...
    if !verifyPassword(password, stored) {
        if err := a.history(ctx, w, userID, "LOGIN_FAILED", "FAILURE", meta); err != nil {
            return err          // a real failure — roll back
        }
        authErr = ErrInvalidCredentials
        return nil              // commit the evidence
    }
    ...
})
if err != nil {
    return LoginResult{}, err
}
if authErr != nil {
    return LoginResult{}, authErr
}
```

The example's audit trail is the regression test:

```
USER_CREATED -> LOGIN_FAILED -> ACCOUNT_ACTIVATED -> LOGIN_FAILED
             -> LOGIN_FAILED -> LOGIN_SUCCESS -> LOGOUT
```

Three `LOGIN_FAILED` rows for three failed attempts. Before the fix there were
none, and nothing else in the output changed.

## Cost model

Row count in `darkhold_object_index` is the cost, not table count. One fully configured
user is roughly 56 index rows across 7 objects.

A session write touches 10 index rows. Renewal changes 2 fields but a blind
delete-then-insert rewrites all 10 — which is why the indexer should ship
**diff-based sync** (M3), far cheaper to build now than to retrofit.

Partial index predicates keep this affordable: a row with only `type_string` set
touches PK + `ix_darkhold_idx_string` + `ix_darkhold_idx_object` — 3 index writes, not 9. One wide
table with six typed columns is not the write disaster it looks like.

## Retention

`user_histories` and `user_tokens` grow without bound in the same physical table
as content. Consumed and expired `user_tokens` need a sweeper that hard-deletes
them; histories need a retention policy and, past a threshold, `darkhold_objects`
partitioned by `schema_key`.

## Status

Implemented and runnable today:

- All six content types registered and validated ✅
- `unique_key` derivation, and Postgres enforcing it (409 on duplicate email) ✅
- Sign up, activate, login, session resolution, logout ✅
- Audit trail, including failed attempts ✅
- Identifier normalization + HMAC, argon2id passwords, hashed tokens ✅

Not implemented — the example uses documented stand-ins and says so:

| Missing | Milestone | Stand-in in the example |
| --- | --- | --- |
| Object service (validate → derive key → write) | M2 | `objectWriter` inserts into `darkhold_objects` directly |
| `Compile()` — projections from `x-` annotations | M1 | `authProjections`, hand-written |
| The indexer — populating `darkhold_object_index` | M3 | nothing; every read uses `unique_key` or the PK |
| Query language — filter, sort, paginate | M4 | raw SQL where a listing is needed |
| Lockout ladder, MFA, OIDC, renewal, theft detection | — | not built; the shapes are documented above |

## Open questions

These are unresolved, not oversights:

1. **Multi-object transactions have no API primitive.** Login writes 3 objects,
   signup 5. In-process this is a `RunInTx`; over HTTP there is no `POST /tx`.
   Blocking for M2.
2. **`is_primary` uniqueness per user is not expressible** in `unique_key` — it
   is a second independent constraint on one type. Enforce it in the service and
   add an audit command.
3. **Admin search by name is blocked** by `encrypted_profile`. Options: a blind
   index (HMAC of normalized name tokens, equality-only), decrypt-on-read for
   small pages, or drop the feature.
4. **Optimistic locking is unused.** `darkhold_objects.version` exists and nothing reads
   it. Concurrent failed logins incrementing `lockout.failed_count` will lose
   updates without it.
5. **Sessions and tokens may not belong in this store.** Both are TTL'd and
   high-churn; Redis is the natural home. Keeping them as objects is simpler but
   pollutes `darkhold_objects` and costs index writes on every session change.
6. **HMAC key rotation** requires decrypting `encrypted_profile` to recover raw
   identifiers and re-hash them. Plan it before the first rotation, not during.
