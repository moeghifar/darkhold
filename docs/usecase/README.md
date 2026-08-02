# Use cases

Worked implementations of real domains on Darkhold's three tables. Each one is
runnable in [`example/`](../../example), not a sketch.

| | |
| --- | --- |
| [users-and-auth.md](users-and-auth.md) | Accounts, identities, credentials, sessions, audit, tokens |

## Why auth is the first one

Auth is deliberately the worst case for this design: a hot path run on every
request, high write churn, real concurrency, PII that must never reach a
plaintext index, and multiple independent uniqueness constraints. If the
three-table model holds here, it holds for ordinary content.

It also exercises every part of the design at once — `x-unique` becoming a
Postgres constraint, `x-ref` relations, embedded-versus-split objects, and the
audit trail — so it doubles as the reference for how to model anything else.

## Run it

```sh
make pg-up
go run example/main.go
```

Section 8 of the output is the whole user lifecycle:

```
=== 8. users + auth — six content types, one lifecycle
   signed up Ada.Lovelace+…@Example.COM
     user 8d578334-…, state PENDING_ACTIVATION
     wrote users + user_identities + user_credentials + user_tokens + user_histories
   duplicate email rejected: SQLSTATE 23505 on uq_darkhold_objects_unique_key -> 409
   login before activation refused (state gate)
   activated — state ACTIVE, activated_at set
   wrong password rejected (generic error, LOGIN_FAILED recorded)
   unknown email rejected with the same error — no account enumeration
   logged in — session issued
   session resolved: state=ACTIVE auth_method=email_pass (one index hit, no join)
   logged out — the token no longer resolves
   audit trail: USER_CREATED -> LOGIN_FAILED -> ACCOUNT_ACTIVATED -> LOGIN_FAILED
                -> LOGIN_FAILED -> LOGIN_SUCCESS -> LOGOUT
```

The code is [`example/app/auth.go`](../../example/app/auth.go).
