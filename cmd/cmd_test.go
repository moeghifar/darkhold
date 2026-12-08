package cmd_test

import (
	"testing"

	"github.com/moeghifar/darkhold/cmd"
)

// A container image's first smoke test is `docker run <image> --version`. If
// that needs a database, the image looks broken when it is not.
func TestNeedsConfig(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want bool
	}{
		{"bare invocation runs serve", nil, true},
		{"empty slice runs serve", []string{}, true},
		{"--version prints static text", []string{"--version"}, false},
		{"-v is the same", []string{"-v"}, false},
		{"--help prints static text", []string{"--help"}, false},
		{"-h is the same", []string{"-h"}, false},
		{"serve connects", []string{"serve"}, true},
		{"db up connects", []string{"db", "up"}, true},
		{"schema sync connects", []string{"schema", "sync"}, true},
		{"an unknown command still loads config", []string{"bogus"}, true},
		{"--version after a command is not the info flag", []string{"serve", "--version"}, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := cmd.NeedsConfig(tc.args); got != tc.want {
				t.Fatalf("NeedsConfig(%q) = %v, want %v", tc.args, got, tc.want)
			}
		})
	}
}
