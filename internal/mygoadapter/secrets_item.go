package mygoadapter

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/egoist/mygo"
)

const (
	// itemSuffix names the record beside the old format's index. v0.5.0 and
	// earlier fail on anything else at the index's own name, even to sign in
	// again, but do not look here.
	itemSuffix = "/v2"
	// cacheFor is how long a value is kept to save a second prompt: one
	// launch checks the account before and after preparing the game.
	cacheFor = 5 * time.Minute
	// Modification times can be whole seconds.
	timeSlack = 2 * time.Second
)

// itemBackend keeps values of any size, each in one item. Errors wrap
// mygo.ErrSecretNotFound for a missing one.
type itemBackend interface {
	Get(key string) ([]byte, error)
	// Add makes a new item that only this program may read without asking. It
	// fails if there is one.
	Add(key string, value []byte) error
	Delete(key string) error
	// Modified tells when the item changed last, without asking the user.
	Modified(key string) (time.Time, error)
}

// itemStore keeps every secret in one item, where the system may ask for the
// user's password for each item it reads (macOS). It reads what secretStore,
// the old format, left, and replaces it when the secret is next stored, which
// for a login is its next refresh.
//
// Both can exist: after an interrupted Set, or after the user went back to an
// old version and signed in there. While the old format has an index, it counts.
type itemStore struct {
	old   secretStore
	items itemBackend
	lock  func() (unlock func(), err error)

	mu    sync.Mutex
	cache map[string]*cachedItem
}

type cachedItem struct {
	value  string
	items  map[string]time.Time // all that hold the value, and their last change
	old    bool                 // in the old format
	read   time.Time
	expiry *time.Timer
}

// newItemStore's lock keeps other processes out until unlock: between its
// steps a change looks like a missing secret, and two at once could mix.
func newItemStore(old backend, items itemBackend, lock func() (unlock func(), err error)) *itemStore {
	return &itemStore{old: secretStore{old}, items: items, lock: lock, cache: make(map[string]*cachedItem)}
}

func (s *itemStore) Get(key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	unlock, err := s.lock()
	if err != nil {
		return "", err
	}
	defer unlock()
	if value, ok := s.cached(key); ok {
		return value, nil
	}
	start := time.Now()
	g, err := s.old.current(key) // no prompt when there is none
	if err != nil {
		return "", err
	}
	c := &cachedItem{items: make(map[string]time.Time), old: g.count > 0, read: start}
	names := []string{key + itemSuffix}
	if c.old {
		names = []string{key}
		for i := range g.count {
			names = append(names, g.prefix+strconv.Itoa(i))
		}
	}
	settled := true
	for _, name := range names {
		modified, err := s.items.Modified(name)
		// Changed in the same second as it was read, it would look unchanged.
		settled = settled && err == nil && start.Sub(modified) >= timeSlack
		c.items[name] = modified
	}
	if c.old {
		c.value, err = s.old.read(g)
	} else {
		c.value, err = s.item(key + itemSuffix)
	}
	if err != nil {
		return "", err
	}
	if settled {
		s.remember(key, c)
	}
	return c.value, nil
}

func (s *itemStore) item(name string) (string, error) {
	raw, err := s.items.Get(name)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return "", account.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	defer clear(raw)
	value, ok := decodeItem(raw)
	if !ok {
		return "", account.ErrCredentials
	}
	return value, nil
}

// replace makes the item anew and reads it back. If that fails it puts last
// back, if there is one. It never changes an item in place: one that another
// program made first could let others read it, and would go on doing so.
func (s *itemStore) replace(name, value, last string) error {
	if err := s.items.Delete(name); err != nil {
		return err
	}
	err := s.add(name, value)
	if err != nil && last != "" {
		// Unchecked: whatever is there is better than nothing.
		raw := encodeItem(last)
		defer clear(raw)
		_ = s.items.Add(name, raw)
	}
	return err
}

func (s *itemStore) add(name, value string) error {
	raw := encodeItem(value)
	defer clear(raw)
	if err := s.items.Add(name, raw); err != nil {
		return err
	}
	got, err := s.item(name)
	if err == nil && got != value {
		err = account.ErrCredentials
	}
	if err != nil {
		return errors.Join(err, s.items.Delete(name))
	}
	return nil
}

func (s *itemStore) Set(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(value) == 0 || len(value) > 64*mygo.MaxSecretSize {
		return account.ErrCredentials
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	// To put back if the new item fails. Not read for that, which may ask for
	// the password: a refresh has just read it.
	last, _ := s.cached(key)
	s.forget(key)
	g, err := s.old.current(key)
	if err != nil {
		return err
	}
	if g.count > 0 {
		last = "" // in the old format, which stays until the new item is there
	}
	if err := s.replace(key+itemSuffix, value, last); err != nil {
		return err
	}
	if g.count > 0 {
		if err := s.old.backend.Delete(key); err != nil {
			return err
		}
		_ = s.old.clear(g) // of no use without the index
	}
	return nil
}

// Delete removes the record first: it does not count if there is an old format,
// and would come back in its place. It does not read the record: that may
// ask for the password, and a refusal must not keep a login that has to go.
func (s *itemStore) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forget(key)
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.items.Delete(key + itemSuffix); err != nil {
		return err
	}
	return s.old.Delete(key)
}

// cached returns a value read shortly before if its item certainly has not
// changed since, in this process or another. Any doubt means reading again.
func (s *itemStore) cached(key string) (string, bool) {
	c := s.cache[key]
	if c == nil {
		return "", false
	}
	// The timer can be late, and stands still while the computer sleeps. So
	// does one of the two clocks.
	now := time.Now()
	wall := now.Round(0).Sub(c.read.Round(0))
	fresh := now.Sub(c.read) < cacheFor && wall >= 0 && wall < cacheFor
	for name, last := range c.items {
		modified, err := s.items.Modified(name)
		fresh = fresh && err == nil && modified.Equal(last)
	}
	if !c.old {
		// An old version may have signed in again.
		_, err := s.items.Modified(key)
		fresh = fresh && errors.Is(err, mygo.ErrSecretNotFound)
	}
	if fresh {
		return c.value, true
	}
	s.forget(key)
	return "", false
}

func (s *itemStore) remember(key string, c *cachedItem) {
	s.forget(key)
	c.expiry = time.AfterFunc(cacheFor, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.cache[key] == c {
			delete(s.cache, key)
		}
	})
	s.cache[key] = c
}

func (s *itemStore) forget(key string) {
	if c := s.cache[key]; c != nil {
		c.expiry.Stop()
		delete(s.cache, key)
	}
}

// An item is "2:<SHA-256 of the value>:<value>".
func encodeItem(value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return []byte("2:" + hex.EncodeToString(sum[:]) + ":" + value)
}

func decodeItem(raw []byte) (value string, ok bool) {
	parts := strings.SplitN(string(raw), ":", 3)
	if len(parts) != 3 || parts[0] != "2" {
		return "", false
	}
	sum := sha256.Sum256([]byte(parts[2]))
	return parts[2], parts[1] == hex.EncodeToString(sum[:])
}
