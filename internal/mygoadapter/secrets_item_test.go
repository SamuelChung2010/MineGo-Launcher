package mygoadapter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/egoist/mygo"
)

// fakeKeychain is a login keychain in memory. Both formats and several
// processes share it.
type fakeKeychain struct {
	items map[string]fakeItem
	reads int // each may ask for the password
	// fail, if set, decides whether an operation fails.
	fail func(op, key string) error
	// attrErr fails every look at attributes.
	attrErr error
	// garble changes what is stored.
	garble func([]byte) []byte
	// process is the lock between processes.
	process chan struct{}
}

type fakeItem struct {
	value    []byte
	modified time.Time
}

func (k *fakeKeychain) check(op, key string) error {
	if k.fail == nil {
		return nil
	}
	return k.fail(op, key)
}

func (k *fakeKeychain) Get(key string) ([]byte, error) {
	it, ok := k.items[key]
	if !ok {
		return nil, mygo.ErrSecretNotFound
	}
	k.reads++
	if err := k.check("get", key); err != nil {
		return nil, err
	}
	return bytes.Clone(it.value), nil
}

func (k *fakeKeychain) set(key string, value []byte) error {
	if err := k.check("set", key); err != nil {
		return err
	}
	if k.garble != nil {
		value = k.garble(value)
	}
	// The coarsest time a keychain keeps.
	k.items[key] = fakeItem{bytes.Clone(value), time.Now().Truncate(time.Second)}
	return nil
}

func (k *fakeKeychain) Delete(key string) error {
	if err := k.check("delete", key); err != nil {
		return err
	}
	delete(k.items, key)
	return nil
}

func (k *fakeKeychain) Modified(key string) (time.Time, error) {
	it, ok := k.items[key]
	switch {
	case k.attrErr != nil:
		return time.Time{}, k.attrErr
	case !ok:
		return time.Time{}, mygo.ErrSecretNotFound
	}
	return it.modified, nil
}

// oldSide is the keychain through MyGo, with its limit.
type oldSide struct{ *fakeKeychain }

func (k oldSide) Set(key string, value []byte, _ ...mygo.SecretOptions) error {
	if len(value) > mygo.MaxSecretSize {
		return errors.New("too large")
	}
	return k.set(key, value)
}

type newSide struct{ *fakeKeychain }

func (k newSide) Add(key string, value []byte) error {
	if err := k.check("add", key); err != nil {
		return err
	}
	if _, ok := k.items[key]; ok {
		return errors.New("duplicate")
	}
	return k.set(key, value)
}

func newFakeKeychain() *fakeKeychain {
	return &fakeKeychain{process: make(chan struct{}, 1), items: make(map[string]fakeItem)}
}

// open is MineGo's new version starting, openOld v0.5.0.
func (k *fakeKeychain) open() *itemStore {
	return newItemStore(oldSide{k}, newSide{k}, func() (func(), error) {
		k.process <- struct{}{}
		return func() { <-k.process }, nil
	})
}
func (k *fakeKeychain) openOld() secretStore { return secretStore{oldSide{k}} }

func (k *fakeKeychain) want(t *testing.T, s account.SecretStore, key, want string) {
	t.Helper()
	if got, err := s.Get(key); err != nil || got != want {
		t.Fatalf("Get = %.20q (%d bytes), %v; want %.20q", got, len(got), err, want)
	}
}

const testKey = "client/msa:1"

// Made up, as long as real sessions can be.
func fakeSession(name string) string { return name + strings.Repeat(".fake-token", 400) }

func TestItemStoreKeepsOneItem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := newFakeKeychain()
		s := k.open()
		if _, err := s.Get(testKey); !errors.Is(err, account.ErrNotFound) {
			t.Fatalf("empty keychain: %v", err)
		}
		for i := range 5 {
			if err := s.Set(testKey, fakeSession(fmt.Sprint(i))); err != nil {
				t.Fatal(err)
			}
			k.want(t, k.open(), testKey, fakeSession(fmt.Sprint(i)))
		}
		if len(k.items) != 1 {
			t.Errorf("%d items", len(k.items))
		}
		if err := s.Set(testKey, ""); err == nil {
			t.Error("stored an empty secret")
		}
		k.reads = 0
		if err := s.Delete(testKey); err != nil || len(k.items) != 0 || k.reads != 0 {
			t.Errorf("Delete: %v, %d items left, %d read", err, len(k.items), k.reads)
		}
		if _, err := s.Get(testKey); !errors.Is(err, account.ErrNotFound) {
			t.Errorf("after Delete: %v", err)
		}
	})
}

// Another program may make an item under the name that it can read.
func TestItemStoreNeverWritesIntoAnItem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const name = testKey + itemSuffix
		for _, old := range []bool{false, true} {
			for _, planted := range []string{"garbage", string(encodeItem("looks right"))} {
				k := newFakeKeychain()
				if old {
					if err := k.openOld().Set(testKey, fakeSession("old")); err != nil {
						t.Fatal(err)
					}
				}
				k.items[name] = fakeItem{value: []byte(planted)}
				deleted := false
				k.fail = func(op, key string) error {
					deleted = deleted || op == "delete" && key == name
					if op == "set" && key == name && !deleted {
						t.Error("wrote into the item of another program")
					}
					return nil
				}
				if err := k.open().Set(testKey, fakeSession("mine")); err != nil {
					t.Fatal(err)
				}
				k.want(t, k.open(), testKey, fakeSession("mine"))
			}

			// It can also come between the removal and the new item.
			k := newFakeKeychain()
			if old {
				if err := k.openOld().Set(testKey, fakeSession("old")); err != nil {
					t.Fatal(err)
				}
			}
			k.fail = func(op, _ string) error {
				if op == "add" {
					k.items[name] = fakeItem{value: []byte("planted")}
				}
				return nil
			}
			if err := k.open().Set(testKey, fakeSession("mine")); err == nil {
				t.Error("no error")
			}
			if string(k.items[name].value) != "planted" {
				t.Error("wrote into the item of another program")
			}
			if old {
				k.want(t, k.open(), testKey, fakeSession("old"))
			}
		}
	})
}

// A refreshed login that cannot be stored leaves the last one.
func TestItemStoreRestores(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, tc := range []struct {
			refuse string // not made, or not readable
			times  int
		}{{"add", 1}, {"get", 1}, {"get", 100}} {
			k := newFakeKeychain()
			if err := k.open().Set(testKey, fakeSession("last")); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
			s := k.open()
			k.want(t, s, testKey, fakeSession("last"))
			added, failed := false, 0
			k.fail = func(op, _ string) error {
				added = added || op == "add"
				if added && op == tc.refuse && failed < tc.times {
					failed++
					return errors.New("refused")
				}
				return nil
			}
			if err := s.Set(testKey, fakeSession("next")); err == nil {
				t.Error("no error")
			}
			k.fail = nil
			k.want(t, s, testKey, fakeSession("last"))
			if err := s.Set(testKey, fakeSession("next")); err != nil {
				t.Fatal(err)
			}
			k.want(t, k.open(), testKey, fakeSession("next"))
		}

		// Signing in again does not ask for the login that it replaces.
		k := newFakeKeychain()
		if err := k.open().Set(testKey, "last"); err != nil {
			t.Fatal(err)
		}
		k.fail = func(op, key string) error {
			if op == "get" && string(k.items[key].value) == string(encodeItem("last")) {
				t.Error("read the login that is replaced")
			}
			return nil
		}
		if err := k.open().Set(testKey, "next"); err != nil {
			t.Fatal(err)
		}
	})
}

func TestItemStoreReplacesTheOldFormat(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := func() *fakeKeychain {
			t.Helper()
			k := newFakeKeychain()
			if err := k.openOld().Set(testKey, fakeSession("old")); err != nil {
				t.Fatal(err)
			}
			return k
		}
		// Reading changes nothing, and the second check reads nothing.
		k := start()
		before := maps.Clone(k.items)
		time.Sleep(time.Minute)
		s := k.open()
		k.want(t, s, testKey, fakeSession("old"))
		k.reads = 0
		k.want(t, s, testKey, fakeSession("old"))
		if k.reads != 0 || len(k.items) != len(before) {
			t.Errorf("%d read again, %d items; want %d", k.reads, len(k.items), len(before))
		}
		k.want(t, k.openOld(), testKey, fakeSession("old"))

		// Another process gets only part of it removed: what this one
		// remembers is gone as well.
		for part := range 2 {
			k := start()
			time.Sleep(time.Minute)
			s := k.open()
			k.want(t, s, testKey, fakeSession("old"))
			n := 0
			k.fail = func(op, key string) error {
				if op == "delete" && key != testKey+itemSuffix {
					if n++; part == 0 && key == testKey || part == 1 && n == 1 {
						return errors.New("refused")
					}
				}
				return nil
			}
			if err := k.open().Delete(testKey); err == nil {
				t.Error("no error")
			}
			if _, err := s.Get(testKey); err == nil {
				t.Error("used a login that is partly removed")
			}
		}

		// Storing stops at every single step, as a failure and as a crash.
		for step := 1; ; step++ {
			k := start()
			n := 0
			k.fail = func(op, key string) error {
				if op == "delete" || op == "add" || op == "get" && strings.HasSuffix(key, itemSuffix) {
					if n++; n >= step {
						return errors.New("refused")
					}
				}
				return nil
			}
			err := k.open().Set(testKey, fakeSession("new"))
			done := n < step
			k.fail = nil
			want := fakeSession("new")
			if err != nil {
				want = fakeSession("old")
			}
			k.want(t, k.open(), testKey, want)
			if done {
				if err != nil || len(k.items) != 1 {
					t.Errorf("Set: %v, %d items left", err, len(k.items))
				}
				break
			}
			// Back in the old version the old login can be removed. Nothing
			// but a login that was never used may be left.
			if err != nil {
				k.want(t, k.openOld(), testKey, fakeSession("old"))
				if err := k.openOld().Delete(testKey); err != nil {
					t.Fatal(err)
				}
				if got, err := k.open().Get(testKey); err == nil && got != fakeSession("new") {
					t.Errorf("step %d: a removed login is back: %.20s", step, got)
				}
			}
		}

		// What was stored is not what was written.
		k = start()
		k.garble = func(b []byte) []byte { return b[:len(b)-1] }
		if err := k.open().Set(testKey, fakeSession("new")); err == nil {
			t.Error("no error")
		}
		k.want(t, k.open(), testKey, fakeSession("old"))
	})
}

func TestItemStoreAfterADowngrade(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := newFakeKeychain()
		if err := k.open().Set(testKey, fakeSession("first")); err != nil {
			t.Fatal(err)
		}
		// The old version finds nothing, and can sign in and out.
		if _, err := k.openOld().Get(testKey); !errors.Is(err, account.ErrNotFound) {
			t.Fatalf("the old version sees %v", err)
		}
		if err := k.openOld().Set(testKey, fakeSession("second")); err != nil {
			t.Fatal(err)
		}
		k.want(t, k.openOld(), testKey, fakeSession("second"))

		// Back in the new version the later login counts, and then its refresh.
		k.want(t, k.open(), testKey, fakeSession("second"))
		if err := k.open().Set(testKey, fakeSession("third")); err != nil {
			t.Fatal(err)
		}
		k.want(t, k.open(), testKey, fakeSession("third"))
		if err := k.open().Delete(testKey); err != nil || len(k.items) != 0 {
			t.Errorf("Delete: %v, %d items left", err, len(k.items))
		}
	})
}

// A removal that stops anywhere reports it, and never leaves an older login
// in place of the current one.
func TestItemStoreInterruptedRemoval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		interruptRemoval(t, "current", func(k *fakeKeychain) error {
			return errors.Join(k.open().Set(testKey, fakeSession("older")), k.openOld().Set(testKey, fakeSession("current")))
		})
	})
}

func interruptRemoval(t *testing.T, current string, prepare func(*fakeKeychain) error) {
	t.Helper()
	for step := 1; ; step++ {
		k := newFakeKeychain()
		if err := prepare(k); err != nil {
			t.Fatal(err)
		}
		s := k.open()
		n := 0
		k.fail = func(op, _ string) error {
			if op == "delete" {
				if n++; n == step {
					return errors.New("refused")
				}
			}
			return nil
		}
		err := s.Delete(testKey)
		if n < step {
			if err != nil || len(k.items) != 0 {
				t.Errorf("Delete: %v, %d items left", err, len(k.items))
			}
			return
		}
		if err == nil {
			t.Errorf("step %d: no error", step)
		}
		k.fail = nil
		if got, err := k.open().Get(testKey); err == nil && got != fakeSession(current) {
			t.Errorf("step %d: an earlier login is back: %.20s", step, got)
		}
		if err := s.Delete(testKey); err != nil || len(k.items) != 0 {
			t.Errorf("step %d again: %v, %d items left", step, err, len(k.items))
		}
	}
}

// One process stores a login while another removes, changes or reads it.
func TestItemStoreBetweenProcesses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, change := range []string{"remove", "refresh", "read"} {
			k := newFakeKeychain()
			if err := k.open().Set(testKey, fakeSession("old")); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			started := false
			k.fail = func(op, _ string) error {
				if op == "add" && !started {
					started = true
					go func() {
						switch change {
						case "remove":
							done <- k.open().Delete(testKey)
						case "refresh":
							done <- k.open().Set(testKey, fakeSession("new"))
						case "read":
							_, err := k.open().Get(testKey)
							done <- err
						}
					}()
					time.Sleep(time.Second) // time enough, were there no lock
				}
				return nil
			}
			if err := k.open().Set(testKey, fakeSession("first")); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Errorf("%s: %v", change, err)
			}
			got, err := k.open().Get(testKey)
			if change == "remove" && !errors.Is(err, account.ErrNotFound) {
				t.Errorf("a removed account is back: %v", err)
			}
			if change == "refresh" && got != fakeSession("new") {
				t.Errorf("the refreshed login is lost: %.20s, %v", got, err)
			}
		}
		// Without the lock nothing is read or written.
		k := newFakeKeychain()
		s := newItemStore(oldSide{k}, newSide{k}, func() (func(), error) { return nil, errors.New("locked") })
		_, err := s.Get(testKey)
		if err == nil || errors.Is(err, account.ErrNotFound) || s.Set(testKey, "x") == nil || s.Delete(testKey) == nil {
			t.Errorf("went on without the lock: %v", err)
		}
	})
}

func TestItemStoreReadsOnceForALaunch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := newFakeKeychain()
		if err := k.open().Set(testKey, "a"); err != nil {
			t.Fatal(err)
		}
		other := k.open() // another MineGo
		var s *itemStore
		begin := func() {
			t.Helper()
			time.Sleep(time.Minute)
			s = k.open()
			k.want(t, s, testKey, "a")
			k.reads = 0
		}
		begin()
		time.Sleep(time.Minute)
		k.want(t, s, testKey, "a")
		if k.reads != 0 {
			t.Errorf("the second check read %d items", k.reads)
		}
		time.Sleep(cacheFor)
		synctest.Wait()
		if len(s.cache) != 0 {
			t.Error("the secret stays in memory")
		}
		// The computer slept: the timer has not fired yet.
		begin()
		s.cache[testKey].expiry.Stop()
		time.Sleep(cacheFor)
		k.want(t, s, testKey, "a")
		if k.reads != 1 {
			t.Error("used an expired value")
		}

		for _, tc := range []struct {
			name   string
			change func() error
			want   string
			err    error
		}{
			{name: "removed elsewhere", change: func() error { return other.Delete(testKey) }, err: account.ErrNotFound},
			{name: "changed elsewhere", change: func() error { return other.Set(testKey, "b") }, want: "b"},
			{name: "changed by an old version", change: func() error { return k.openOld().Set(testKey, "c") }, want: "c"},
			{name: "changed here", change: func() error { return s.Set(testKey, "d") }, want: "d"},
			{name: "removed here", change: func() error { return s.Delete(testKey) }, err: account.ErrNotFound},
			{name: "attributes refused", change: func() error { k.attrErr = errors.New("refused"); return nil }, want: "a"},
			{name: "item refused", change: func() error {
				k.attrErr = errors.New("refused")
				k.fail = func(string, string) error { return errors.New("refused") }
				return nil
			}, err: errors.New("refused")},
		} {
			begin()
			if err := tc.change(); err != nil {
				t.Fatal(err)
			}
			got, err := s.Get(testKey)
			if got != tc.want || (err == nil) != (tc.err == nil) || errors.Is(tc.err, account.ErrNotFound) && !errors.Is(err, account.ErrNotFound) {
				t.Errorf("%s: %q, %v", tc.name, got, err)
			}
			k.attrErr, k.fail = nil, nil
			if err := k.open().Set(testKey, "a"); err != nil {
				t.Fatal(err)
			}
		}

		// Two changes within one second look the same.
		time.Sleep(time.Minute)
		if err := other.Set(testKey, "a"); err != nil {
			t.Fatal(err)
		}
		s = k.open()
		k.want(t, s, testKey, "a")
		if err := other.Set(testKey, "b"); err != nil {
			t.Fatal(err)
		}
		k.want(t, s, testKey, "b")
	})
}

// The account rules of Core hold with the remembered values.
func TestItemStoreWithManagers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := context.Background()
		k := newFakeKeychain()
		files, err := account.NewFileStore(filepath.Join(t.TempDir(), "accounts.json"))
		if err != nil {
			t.Fatal(err)
		}
		process := func() *account.Manager { return account.NewManager(files, k.open(), nil, "client", time.Now) }
		ids := []string{"00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"}
		signIn := func(s account.SecretStore, uuid string) {
			t.Helper()
			a := account.Account{ID: "msa:" + uuid, UUID: uuid, Kind: account.Microsoft, Name: "Fake", Verified: true, ExpiresAt: time.Now().Add(24 * time.Hour)}
			raw, err := json.Marshal(map[string]any{"Profile": a, "Refresh": fakeSession("r"), "Access": fakeSession("a")})
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Set("client/"+a.ID, string(raw)); err != nil {
				t.Fatal(err)
			}
			if err := files.Save(ctx, a); err != nil {
				t.Fatal(err)
			}
		}
		signIn(k.open(), ids[0])
		signIn(k.openOld(), ids[1])
		one, two := "msa:"+ids[0], "msa:"+ids[1]
		if err := process().BindOffline(ctx, "Steve", one); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)

		m := process()
		for range 2 {
			if a, err := m.Player(ctx, one, ""); err != nil || a.AccessToken != fakeSession("a") {
				t.Fatalf("online player: %v", err)
			}
		}
		k.reads = 0
		m = process()
		for range 2 {
			if _, err := m.Player(ctx, "", "Steve"); err != nil {
				t.Fatalf("offline player: %v", err)
			}
		}
		if k.reads != 2 {
			t.Errorf("an offline launch reads %d items", k.reads)
		}

		// The name goes to another account in another process.
		time.Sleep(time.Minute)
		m = process()
		if _, err := m.Player(ctx, "", "Steve"); err != nil {
			t.Fatal(err)
		}
		other := process()
		if err := other.RemoveOffline(ctx, "Steve", one); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Player(ctx, "", "Steve"); err == nil {
			t.Error("a removed name can still play")
		}
		if err := other.BindOffline(ctx, "Steve", two); err != nil {
			t.Fatal(err)
		}
		if a, err := m.Player(ctx, "", "Steve"); err != nil || a.Owner != two {
			t.Errorf("the name belongs to %q, %v", a.Owner, err)
		}

		// Only the protected part is gone: accounts.json still lists it.
		time.Sleep(time.Minute)
		m = process()
		if _, err := m.Player(ctx, two, ""); err != nil {
			t.Fatal(err)
		}
		if err := k.open().Delete("client/" + two); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Player(ctx, two, ""); err == nil {
			t.Error("an account without its login can still play")
		}
		if _, err := m.Player(ctx, "", "Steve"); err == nil {
			t.Error("a name whose owner is signed out can still play")
		}

		if err := process().Remove(ctx, one); err != nil {
			t.Fatal(err)
		}
		if _, err := m.Player(ctx, one, ""); err == nil {
			t.Error("an account removed elsewhere can still play")
		}
		for key := range k.items {
			if strings.Contains(key, "msa:") {
				t.Errorf("%s is left", key)
			}
		}
	})
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// After a downgrade the old version knows nothing of the records, so they can
// outlive what it removes (ADR 0015).
func TestItemStoreAfterAnOldVersionRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, refused := range []bool{false, true} {
			ctx := t.Context()
			k := newFakeKeychain()
			files, err := account.NewFileStore(filepath.Join(t.TempDir(), "accounts.json"))
			if err != nil {
				t.Fatal(err)
			}
			requests := 0
			web := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				requests++
				return &http.Response{StatusCode: 400, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_grant"}`))}, nil
			})}
			start := func(s account.SecretStore) *account.Manager {
				return account.NewManager(files, s, web, "client", time.Now)
			}
			const uuid = "00000000-0000-4000-8000-000000000001"
			signIn := func(s account.SecretStore, token string) {
				t.Helper()
				a := account.Account{ID: "msa:" + uuid, UUID: uuid, Kind: account.Microsoft, Name: "Fake", Verified: true, ExpiresAt: time.Now().Add(time.Hour)}
				raw, err := json.Marshal(map[string]any{"Profile": a, "Refresh": fakeSession(token), "Access": fakeSession("a")})
				if err != nil {
					t.Fatal(err)
				}
				if err := errors.Join(s.Set("client/"+a.ID, string(raw)), files.Save(ctx, a)); err != nil {
					t.Fatal(err)
				}
			}
			id := "msa:" + uuid
			signIn(k.open(), "new")
			if err := start(k.open()).BindOffline(ctx, "Steve", id); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Minute)
			signIn(k.openOld(), "old")
			time.Sleep(2 * time.Hour) // expired
			old := start(k.openOld())

			if !refused {
				if err := old.Remove(ctx, id); err != nil {
					t.Fatal(err)
				}
				// Upgraded: the login is left in the keychain, but of no use.
				m := start(k.open())
				if list, err := m.List(ctx); err != nil || len(list) != 1 || list[0].Kind != account.Offline || list[0].Verified {
					t.Errorf("accounts after the removal: %+v, %v", list, err)
				}
				if _, err := m.Player(ctx, id, ""); err == nil {
					t.Error("the removed account can play")
				}
				if _, err := m.Player(ctx, "", "Steve"); err == nil {
					t.Error("the removed account's offline name can play")
				}
				if err := m.BindOffline(ctx, "Alex", id); err == nil {
					t.Error("the removed account can take a name")
				}
				if requests != 0 {
					t.Error("used the removed login")
				}
				continue
			}

			if _, err := old.Player(ctx, id, ""); !errors.Is(err, account.ErrInvalidRefresh) {
				t.Fatalf("old version: %v", err)
			}
			// Upgraded: the earlier login is left, but it is not the last one.
			m := start(k.open())
			if list, err := m.List(ctx); err != nil || len(list) != 2 || list[0].Verified || list[1].Verified {
				t.Errorf("accounts after the refusal: %+v, %v", list, err)
			}
			requests = 0
			if _, err := m.Player(ctx, "", "Steve"); err == nil {
				t.Error("the offline name can play after the refusal")
			}
			if _, err := m.Player(ctx, id, ""); err == nil || requests != 0 {
				t.Errorf("used the earlier login: %v", err)
			}
			if err := m.BindOffline(ctx, "Alex", id); err == nil {
				t.Error("the account can take a name after the refusal")
			}
			// Signing in again makes it all good.
			signIn(k.open(), "again")
			if _, err := m.Player(ctx, "", "Steve"); err != nil {
				t.Errorf("after signing in again: %v", err)
			}
			// Even one left in both formats goes completely.
			signIn(k.openOld(), "both")
			time.Sleep(2 * time.Hour)
			m = start(k.open())
			if _, err := m.Player(ctx, id, ""); !errors.Is(err, account.ErrInvalidRefresh) {
				t.Fatalf("new version: %v", err)
			}
			for key := range k.items {
				if strings.Contains(key, "msa:") {
					t.Errorf("%s is left", key)
				}
			}
			for _, name := range []string{"", "Steve"} {
				player := id
				if name != "" {
					player = ""
				}
				if _, err := start(k.open()).Player(ctx, player, name); err == nil {
					t.Errorf("%q can play after the refusal", name)
				}
			}
		}
	})
}

// A binding that could not be stored must not hold the name.
func TestItemStoreFailedFirstSet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k := newFakeKeychain()
		k.fail = func(op, _ string) error {
			if op == "get" {
				return errors.New("refused")
			}
			return nil
		}
		if err := k.open().Set(testKey, "a"); err == nil {
			t.Error("no error")
		}
		if len(k.items) != 0 {
			t.Errorf("%d items left", len(k.items))
		}

		// One that cannot be removed is not touched again.
		k.fail = nil
		if err := k.open().Set(testKey, "a"); err != nil {
			t.Fatal(err)
		}
		deletes := 0
		k.fail = func(op, _ string) error {
			if op == "delete" {
				deletes++
				return errors.New("refused")
			}
			return nil
		}
		if err := k.open().Set(testKey, "b"); err == nil || deletes != 1 {
			t.Errorf("Set: %v, tried to remove %d times", err, deletes)
		}
		k.want(t, k.open(), testKey, "a")
	})
}

func TestItemStoreDamagedIndex(t *testing.T) {
	k := newFakeKeychain()
	k.items[testKey] = fakeItem{value: []byte(strings.Repeat("\xff", 26) + ":2")}
	s := k.open()
	if _, err := s.Get(testKey); !errors.Is(err, account.ErrCredentials) {
		t.Errorf("Get: %v", err)
	}
	if err := s.Set(testKey, "a"); !errors.Is(err, account.ErrCredentials) {
		t.Errorf("Set: %v", err)
	}
}

func TestItemEncoding(t *testing.T) {
	raw := encodeItem("a:b:c")
	if v, ok := decodeItem(raw); !ok || v != "a:b:c" {
		t.Errorf("decoded %q %v", v, ok)
	}
	for _, bad := range []string{"", "x", "2:a:b", string(raw[:len(raw)-1]), "3" + string(raw[1:])} {
		if _, ok := decodeItem([]byte(bad)); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}
