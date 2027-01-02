package mygoadapter

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
)

// What can be tested without the keychain: nothing here calls SecItem*.
func TestKeychainQuery(t *testing.T) {
	err := call(func(k *securityAPI) error {
		data, wipe := k.secret([]byte("fake"))
		defer wipe()
		if n := k.dataLen(data); n != 4 || *k.dataBytes(data) != 'f' {
			t.Errorf("%d bytes", n)
		}
		q := k.query("service", "key", [2]uintptr{k.valueData, data}, [2]uintptr{k.authUI, k.authUIFail})
		defer k.release(q)
		if k.getValue(q, k.valueData) != data || k.getValue(q, k.class) != k.genericPassword || k.getValue(q, k.attrAccount) == 0 || k.getValue(q, k.attrLabel) != 0 {
			t.Error("the query lacks something")
		}
		if k.getValue(q, k.dataProtection) != k.cfFalse {
			t.Error("the query is not for the login keychain alone")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Neither gets as far as the keychain.
	if _, err := (keychain{}).Modified("\xff"); !errors.Is(err, errKey) {
		t.Errorf("Modified: %v", err)
	}
	if err := (keychain{}).Add("\xff", []byte("fake")); !errors.Is(err, errKey) {
		t.Errorf("Add: %v", err)
	}
	if got := cfTime(0.5); !got.Equal(time.Date(2001, 1, 1, 0, 0, 0, 5e8, time.UTC)) {
		t.Errorf("cfTime = %v", got)
	}
	if err := status("update", -25293); err == nil || !strings.Contains(err.Error(), "-25293") {
		t.Errorf("status = %v", err)
	}
	if !errors.Is(status("x", errSecItemNotFound), mygo.ErrSecretNotFound) {
		t.Error("a missing item is not recognized")
	}
}

// The real keychain, on GitHub's throwaway machines only: elsewhere it would
// ask the user for a password.
func TestRealKeychain(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" {
		t.Skip("uses the login keychain")
	}
	service := "io.github.samuelchung2010.minego.test." + rand.Text()
	m := mygo.Secrets.Service(service)
	c := keychain{m, service}
	lock := filepath.Join(t.TempDir(), "lock")
	s := newItemStore(m, c, func() (func(), error) { return fileLock(lock, time.Second) })
	t.Cleanup(func() {
		if err := s.Delete("k"); err != nil {
			t.Error(err)
		}
	})

	if _, err := c.Modified("k"); !errors.Is(err, mygo.ErrSecretNotFound) {
		t.Fatalf("a missing item: %v", err)
	}
	if err := (secretStore{m}).Set("k", fakeSession("old")); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{fakeSession("old"), fakeSession("new"), "short"} {
		name := "k" + itemSuffix
		if want == fakeSession("old") {
			name = "k"
		}
		if want != fakeSession("old") {
			if err := s.Set("k", want); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := s.Get("k"); err != nil || got != want {
			t.Fatalf("Get = %d bytes, %v", len(got), err)
		}
		at, err := c.Modified(name)
		if d := time.Since(at); err != nil || d < -2*time.Second || d > time.Minute {
			t.Fatalf("modified %v ago, %v", d, err)
		}
	}
	// Once the last change is old enough, a second look needs no reading.
	before, err := c.Modified("k" + itemSuffix)
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(30 * time.Second); len(s.cache) == 0; time.Sleep(200 * time.Millisecond) {
		if _, err := s.Get("k"); err != nil || time.Now().After(end) {
			t.Fatalf("nothing remembered: %v", err)
		}
	}
	if _, ok := s.cached("k"); !ok {
		t.Error("an unchanged item is read again")
	}
	if err := c.Add("k"+itemSuffix, []byte("x")); err == nil {
		t.Error("added an item twice")
	}
	if err := errors.Join(c.Delete("k"+itemSuffix), c.Add("k"+itemSuffix, encodeItem("elsewhere"))); err != nil {
		t.Fatal(err)
	}
	if after, err := c.Modified("k" + itemSuffix); err != nil || !after.After(before) {
		t.Errorf("modified %v, then %v, %v", before, after, err)
	}
	if got, err := s.Get("k"); err != nil || got != "elsewhere" {
		t.Errorf("after a change elsewhere: %q, %v", got, err)
	}
	if _, err := m.Get("k"); !errors.Is(err, mygo.ErrSecretNotFound) {
		t.Errorf("the old format is left: %v", err)
	}
	if err := s.Delete("k"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Modified("k" + itemSuffix); !errors.Is(err, mygo.ErrSecretNotFound) {
		t.Errorf("after Delete: %v", err)
	}
}

func TestFileLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "lock")
	unlock, err := fileLock(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fileLock(path, 0); err == nil {
		t.Error("locked twice")
	}
	done := make(chan error, 1)
	go func() {
		again, err := fileLock(path, time.Minute)
		if err == nil {
			again()
		}
		done <- err
	}()
	unlock()
	if err := <-done; err != nil {
		t.Errorf("after unlock: %v", err)
	}
}

// An item that every program may read does not get the login. Who made an
// item reads it without asking, or the test would wait for a password.
func TestRealKeychainPlantedItem(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" {
		t.Skip("uses the login keychain")
	}
	service := "io.github.samuelchung2010.minego.test." + rand.Text()
	m := mygo.Secrets.Service(service)
	s := newItemStore(m, keychain{m, service}, func() (func(), error) { return func() {}, nil })
	t.Cleanup(func() {
		if err := s.Delete("k"); err != nil {
			t.Error(err)
		}
	})
	security := func(args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "/usr/bin/security", args...).Output()
		return string(out), err
	}
	planted := string(encodeItem("planted"))
	if _, err := security("add-generic-password", "-A", "-s", service, "-a", "k"+itemSuffix, "-w", planted); err != nil {
		t.Fatal(err)
	}
	read := func() (string, error) {
		return security("find-generic-password", "-w", "-s", service, "-a", "k"+itemSuffix)
	}
	if got, err := read(); err != nil || strings.TrimSpace(got) != planted {
		t.Fatalf("another program reads %q, %v", got, err)
	}
	set := make(chan error, 1)
	go func() { set <- s.Set("k", "fake login") }()
	select {
	case err := <-set:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Minute):
		panic("replacing the item waits for a password")
	}
	if got, err := s.Get("k"); err != nil || got != "fake login" {
		t.Fatalf("Get = %q, %v", got, err)
	}
	// It is refused, or waits for a password that nobody types.
	got, err := read()
	var exit *exec.ExitError
	// Killed after the wait, or errSecInteractionNotAllowed, errSecAuthFailed
	// and errSecUserCanceled, of which security returns the low byte.
	if err == nil || got != "" || !errors.As(err, &exit) || !slices.Contains([]int{-1, 36, 51, 128}, exit.ExitCode()) {
		t.Fatalf("another program reads the login: %q, %v", got, err)
	}
	t.Logf("another program: %v %s", err, exit.Stderr)
}
