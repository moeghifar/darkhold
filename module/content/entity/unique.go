package entity

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/flexstack/uuid"
	json "github.com/goccy/go-json"
)

// canonicalTimeLayout is RFC3339 with a fixed six-digit fraction.
//
// A variable-width layout (RFC3339Nano) drops trailing zeros, so the same
// instant would canonicalize two different ways depending on how it was
// written. Six digits is Postgres' timestamptz resolution.
const canonicalTimeLayout = "2006-01-02T15:04:05.000000Z07:00"

// BuildUniqueKey derives the natural key from the fields a schema marks
// x-unique.
//
//	users            (no x-unique)              -> "users:<uuid>"
//	user_identities  (kind, hash)               -> "user_identities:EMAIL|9f2a…"
//	user_credentials (kind, provider, subject)  -> "user_credentials:OIDC|google|1085…"
//
// The fallback to the object's own id always succeeds, which means a projection
// that failed to see x-unique degrades to "everything is unique" with no error.
// Callers must log the resolved unique-field count per schema at compile time so
// that failure is observable.
func BuildUniqueKey(p *Projection, data map[string]any, id uuid.UUID) (string, error) {
	if p == nil {
		return "", fmt.Errorf("build unique key: nil projection")
	}

	uniques := p.UniqueDirectives()
	if len(uniques) == 0 {
		return p.SchemaKey + ":" + id.String(), nil
	}

	parts := make([]string, len(uniques))
	for i, d := range uniques {
		// An absent field yields an empty segment rather than a shorter key:
		// dropping it would make (A, absent) collide with (A) alone.
		v, _ := ResolvePath(data, d.Path)

		s, err := Canonical(v, d.ValueType)
		if err != nil {
			return "", fmt.Errorf("build unique key: field %q: %w", d.Path, err)
		}
		parts[i] = s
	}

	return p.SchemaKey + ":" + strings.Join(parts, "|"), nil
}

// Canonical renders v in the one form used for both unique keys and index rows.
//
// There is exactly one implementation on purpose. If the unique-key builder and
// the indexer normalized differently, the result would be duplicate accounts
// that no constraint rejects — a correctness bug visible only in production data.
//
// A nil value canonicalizes to "" so an absent field can hold its position in a
// composite key.
func Canonical(v any, t ValueType) (string, error) {
	if v == nil {
		return "", nil
	}

	switch t {
	case ValueString:
		// As-is. Domain normalization — lowercasing an email, E.164 for a phone
		// — belongs upstream of the write, where the domain rules are known.
		return toString(v)

	case ValueNumber:
		f, err := toFloat(v)
		if err != nil {
			return "", err
		}
		// Shortest round-trip, no exponent: 100 and 100.0 both render "100".
		return strconv.FormatFloat(f, 'f', -1, 64), nil

	case ValueBool:
		b, err := toBool(v)
		if err != nil {
			return "", err
		}
		return strconv.FormatBool(b), nil

	case ValueDatetime:
		ts, err := toTime(v)
		if err != nil {
			return "", err
		}
		return ts.UTC().Truncate(time.Microsecond).Format(canonicalTimeLayout), nil

	case ValueUUID:
		s, err := toString(v)
		if err != nil {
			return "", err
		}
		s = strings.TrimSpace(s)
		if parsed, err := uuid.FromString(s); err == nil {
			// String(), not Format(): Format and MarshalText both honour the
			// package-global uuid.DefaultFormat, so a host that switched it to
			// base58 would silently change every unique_key this builds.
			// String() is hard-wired to the canonical RFC-4122 form.
			return parsed.String(), nil
		}
		// Not a well-formed UUID. Lowercase it rather than failing: rejecting
		// here would turn a validation problem into a write crash, and the
		// schema validator is the layer that owns that error.
		return strings.ToLower(s), nil

	case ValueFulltext:
		// A tsvector has no stable scalar form and is meaningless as an identity.
		return "", fmt.Errorf("canonical: fulltext is never valid in a unique key")

	default:
		return "", fmt.Errorf("canonical: unknown value type %q", t)
	}
}

// ResolvePath resolves a dotted path such as "lockout.failed_count" against
// decoded JSON data. It reports whether the path was present.
func ResolvePath(data map[string]any, path string) (any, bool) {
	if data == nil || path == "" {
		return nil, false
	}

	var cur any = data
	for _, seg := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		cur, ok = m[seg]
		if !ok {
			return nil, false
		}
	}

	// A JSON null is present-but-empty, and canonicalizes the same as absent.
	return cur, cur != nil
}

func toString(v any) (string, error) {
	switch s := v.(type) {
	case string:
		return s, nil
	case fmt.Stringer:
		return s.String(), nil
	default:
		return "", fmt.Errorf("canonical: expected string, got %T", v)
	}
}

func toFloat(v any) (float64, error) {
	switch n := v.(type) {
	case float64:
		return n, nil
	case float32:
		return float64(n), nil
	case int:
		return float64(n), nil
	case int64:
		return float64(n), nil
	case json.Number:
		f, err := n.Float64()
		if err != nil {
			return 0, fmt.Errorf("canonical: %q is not a number: %w", n, err)
		}
		return f, nil
	default:
		return 0, fmt.Errorf("canonical: expected number, got %T", v)
	}
}

func toBool(v any) (bool, error) {
	switch b := v.(type) {
	case bool:
		return b, nil
	default:
		return false, fmt.Errorf("canonical: expected bool, got %T", v)
	}
}

func toTime(v any) (time.Time, error) {
	switch t := v.(type) {
	case time.Time:
		return t, nil
	case string:
		ts, err := time.Parse(time.RFC3339Nano, t)
		if err != nil {
			return time.Time{}, fmt.Errorf("canonical: %q is not an RFC3339 datetime: %w", t, err)
		}
		return ts, nil
	default:
		return time.Time{}, fmt.Errorf("canonical: expected datetime, got %T", v)
	}
}
