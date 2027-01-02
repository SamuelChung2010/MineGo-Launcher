package account

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A session counts only with the public record that was saved with it.
func TestSessionMatchesPublicRecord(t *testing.T) {
	const uuid = "00000000-0000-4000-8000-000000000001"
	const id = "msa:" + uuid
	now := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, public, session string
		ok                    bool
	}{
		// v0.2.0 to v0.5.0 write the same time to both.
		{"as saved", "2027-01-04T08:00:00.123456789+08:00", "2027-01-04T08:00:00.123456789+08:00", true},
		{"whole seconds", "2027-01-04T00:00:00Z", "2027-01-04T00:00:00Z", true},
		{"another zone", "2027-01-04T08:00:00.5+08:00", "2027-01-04T00:00:00.500Z", true},
		{"no public time", "", "2027-01-04T00:00:00Z", true},
		{"no time in the session", "2027-01-04T00:00:00Z", "", true},
		{"no times", "", "", true},
		{"saved by another session", "2027-01-05T00:00:00Z", "2027-01-04T00:00:00Z", false},
		{"a little later", "2027-01-04T00:00:00.000000001Z", "2027-01-04T00:00:00Z", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "accounts.json")
			expires := func(v string) string {
				if v == "" {
					return ""
				}
				return `,"expiresAt":"` + v + `"`
			}
			write := func(public string) {
				t.Helper()
				file := `{"schema":1,"accounts":[{"id":"` + id + `","kind":"microsoft","name":"Fake","uuid":"` + uuid + `"` + expires(public) + `}]}`
				if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(tc.public)
			secrets := memorySecrets{
				"client/" + id: `{"Profile":{"id":"` + id + `","kind":"microsoft","name":"Fake","uuid":"` + uuid + `","verified":true` + expires(tc.session) + `},"Refresh":"fake","Access":"fake"}`,
			}
			store, err := NewFileStore(path)
			if err != nil {
				t.Fatal(err)
			}
			m := NewManager(store, secrets, nil, "client", func() time.Time { return now })
			saved := maps.Clone(secrets)
			file, _ := os.ReadFile(path)
			check := func(want bool) {
				t.Helper()
				list, err := m.List(t.Context())
				if err != nil || len(list) != 1 || list[0].Verified != want {
					t.Errorf("List = %+v, %v; want verified %v", list, err, want)
				}
				if want && tc.session == "" {
					return // expired, so playing would refresh it
				}
				if _, err := m.Player(t.Context(), id, ""); (err == nil) != want || !want && !errors.Is(err, ErrCredentials) {
					t.Errorf("Player: %v; want success %v", err, want)
				}
			}
			check(tc.ok)
			if after, _ := os.ReadFile(path); string(after) != string(file) || !maps.Equal(secrets, saved) {
				t.Error("the check changed a record")
			}
			if !tc.ok {
				// Another process was between its two writes.
				write(tc.session)
				check(true)
			}
			if strings.Contains(ErrCredentials.Error(), "fake") {
				t.Error("credentials in the error")
			}
		})
	}
}
