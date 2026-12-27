package mygoadapter

import (
	"errors"
	"strings"
	"testing"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/egoist/mygo"
)

type testBackend struct {
	entries map[string][]byte
	failAt  int
}

func (b *testBackend) Get(key string) ([]byte, error) {
	if v, ok := b.entries[key]; ok {
		return v, nil
	}
	return nil, mygo.ErrSecretNotFound
}
func (b *testBackend) Set(key string, v []byte, options ...mygo.SecretOptions) error {
	// The store keeps the default policy: no ThisDeviceOnly, no presence.
	if len(options) > 0 {
		return errors.New("unexpected secret options")
	}
	if len(v) > mygo.MaxSecretSize || len(b.entries) == b.failAt {
		return errors.New("set failed")
	}
	b.entries[key] = v
	return nil
}
func (b *testBackend) Delete(key string) error { delete(b.entries, key); return nil }

func TestSecretChunks(t *testing.T) {
	b := &testBackend{entries: map[string][]byte{}, failAt: -1}
	s := secretStore{b}
	value := strings.Repeat("opaque", 1500)
	if err := s.Set("profile", value); err != nil {
		t.Fatal(err)
	}
	n := len(b.entries)
	b.failAt = n + 1
	if err := s.Set("profile", value+"new"); err == nil || len(b.entries) != n {
		t.Fatal("partial write leaked a chunk")
	}
	if got, err := s.Get("profile"); err != nil || got != value {
		t.Fatal("failed update lost previous session")
	}
	b.failAt = -1
	if err := s.Set("profile", "replacement"); err != nil || len(b.entries) != 2 {
		t.Fatal("stale chunks")
	}
	if err := s.Delete("profile"); err != nil || len(b.entries) != 0 {
		t.Fatal("incomplete removal")
	}
}

func TestMissingSecret(t *testing.T) {
	b := &testBackend{entries: map[string][]byte{}}
	s := secretStore{b}
	if _, err := s.Get("binding"); !errors.Is(err, account.ErrNotFound) {
		t.Fatal(err)
	}
	b.entries["binding"] = []byte(strings.Repeat("x", 26) + ":1")
	if _, err := s.Get("binding"); !errors.Is(err, account.ErrCredentials) {
		t.Fatal("missing chunk treated as free name")
	}
}

type unavailableBackend struct{}

func (unavailableBackend) Get(string) ([]byte, error) { return nil, errors.ErrUnsupported }
func (unavailableBackend) Set(string, []byte, ...mygo.SecretOptions) error {
	return errors.ErrUnsupported
}
func (unavailableBackend) Delete(string) error { return errors.ErrUnsupported }

func TestUnavailableCredentialStore(t *testing.T) {
	s := secretStore{unavailableBackend{}}
	if err := s.Set("profile", "synthetic-test-secret"); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("missing credential service: %v", err)
	}
	if got, err := s.Get("profile"); got != "" || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatalf("credential store did not fail closed: %v", err)
	}
}
