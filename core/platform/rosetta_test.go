package platform

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRosettaMissing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	dir := t.TempDir()
	present := filepath.Join(dir, "runtime")
	if err := os.WriteFile(present, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	absent := filepath.Join(dir, "absent")
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		runtime string
		command []string
		want    bool
	}{
		{"runtime installed", t.Context(), present, []string{"/bin/sh", "-c", "exit 1"}, false},
		{"Intel program runs", t.Context(), absent, []string{"/bin/sh", "-c", "exit 0"}, false},
		{"Intel program refused", t.Context(), absent, []string{"/bin/sh", "-c", "echo 'arch: posix_spawnp: true: Bad CPU type in executable' >&2; exit 1"}, true},
		{"failed otherwise", t.Context(), absent, []string{"/bin/sh", "-c", "echo 'Operation not permitted' >&2; exit 1"}, false},
		{"no arch command", t.Context(), absent, []string{absent}, false},
		{"cancelled", cancelled, absent, []string{"/bin/sh", "-c", "exit 1"}, false},
	} {
		if got := rosettaMissing(tc.ctx, tc.runtime, tc.command[0], tc.command[1:]...); got != tc.want {
			t.Errorf("%s: missing = %t, want %t", tc.name, got, tc.want)
		}
	}
}
