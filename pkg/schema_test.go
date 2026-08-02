package darkhold_test

import (
	json "github.com/goccy/go-json"
	"io/fs"
	"strings"
	"testing"

	schemasvc "github.com/moeghifar/darkhold/module/content/service/schema"
	darkhold "github.com/moeghifar/darkhold/pkg"
)

func builtin(t *testing.T, key string) []byte {
	t.Helper()

	fsys, err := darkhold.BuiltinSchemas()
	if err != nil {
		t.Fatalf("BuiltinSchemas: %v", err)
	}

	body, err := fs.ReadFile(fsys, key+".json")
	if err != nil {
		t.Fatalf("read %s.json: %v", key, err)
	}
	return body
}

func TestUsersSchemaIsAValidJSONSchema(t *testing.T) {
	if err := schemasvc.Validate(builtin(t, "users")); err != nil {
		t.Fatalf("schema/users.json does not compile: %v", err)
	}
}

// The allOf/if/then pair is what enforces state = BLOCKED <=> block != null at
// validation time. It is the whole reason `block` is embedded in `users` rather
// than split into its own content type — so if it stops firing, the type split
// needs revisiting, not a patch in Go.
func TestUsersSchemaEnforcesItsInvariants(t *testing.T) {
	body := builtin(t, "users")

	tests := []struct {
		name    string
		payload string
		valid   bool
	}{
		{
			name:    "minimal pending user",
			payload: `{"state":"PENDING_ACTIVATION","policy":{}}`,
			valid:   true,
		},
		{
			name:    "blocked without a block object",
			payload: `{"state":"BLOCKED","policy":{}}`,
			valid:   false,
		},
		{
			name: "blocked with a complete block object",
			payload: `{"state":"BLOCKED","policy":{},"block":{
				"kind":"TEMPORARY","reason":"too many attempts",
				"blocked_at":"2026-08-02T00:00:00Z","strikes":1}}`,
			valid: true,
		},
		{
			name:    "active without activated_at",
			payload: `{"state":"ACTIVE","policy":{}}`,
			valid:   false,
		},
		{
			name:    "active with activated_at",
			payload: `{"state":"ACTIVE","policy":{},"activated_at":"2026-08-02T00:00:00Z"}`,
			valid:   true,
		},
		{
			name:    "unknown top-level property",
			payload: `{"state":"ACTIVE","policy":{},"activated_at":"2026-08-02T00:00:00Z","admin":true}`,
			valid:   false,
		},
		{
			name:    "state outside the enum",
			payload: `{"state":"SUSPENDED","policy":{}}`,
			valid:   false,
		},
		{
			name:    "missing the required policy",
			payload: `{"state":"PENDING_ACTIVATION"}`,
			valid:   false,
		},
		{
			name:    "negative failed_count",
			payload: `{"state":"PENDING_ACTIVATION","policy":{},"lockout":{"failed_count":-1}}`,
			valid:   false,
		},
		{
			name:    "zero failed_count is a real value",
			payload: `{"state":"PENDING_ACTIVATION","policy":{},"lockout":{"failed_count":0}}`,
			valid:   true,
		},
		{
			name: "encrypted_profile is carried but never structured",
			payload: `{"state":"PENDING_ACTIVATION","policy":{},
				"encrypted_profile":"YWVhZC1jaXBoZXJ0ZXh0"}`,
			valid: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := schemasvc.ValidateInstance(body, []byte(tc.payload))
			if tc.valid && err != nil {
				t.Fatalf("expected valid, got: %v", err)
			}
			if !tc.valid && err == nil {
				t.Fatal("expected validation to fail")
			}
		})
	}
}

// encrypted_profile is AEAD ciphertext. Indexing it would put PII in
// object_index, which is a plaintext store — the encryption model in
// 05-auth-domain depends on that never happening.
func TestUsersSchemaNeverIndexesEncryptedProfile(t *testing.T) {
	var doc struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(builtin(t, "users"), &doc); err != nil {
		t.Fatalf("decode schema: %v", err)
	}

	profile, ok := doc.Properties["encrypted_profile"]
	if !ok {
		t.Fatal("encrypted_profile is missing from the schema")
	}

	// Checked against the parsed keys, not the raw text: the field's own
	// description contains the string "x-index", and a substring search would
	// report a violation that is not there.
	for key := range profile {
		if strings.HasPrefix(key, "x-") {
			t.Errorf("encrypted_profile carries %q — it is AEAD ciphertext and "+
				"object_index is a plaintext store", key)
		}
	}
}
