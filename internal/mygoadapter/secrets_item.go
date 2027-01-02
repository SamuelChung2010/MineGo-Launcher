package mygoadapter

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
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
	value    string
	name     string // the item that changes with the value
	modified time.Time
	read     time.Time
	expiry   *time.Timer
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
	name := key // of the item that changes with the value
	if g.count == 0 {
		name += itemSuffix
	}
	modified, modErr := s.items.Modified(name)
	var value string
	if g.count > 0 {
		value, err = s.old.read(g)
	} else {
		value, err = s.item(name)
	}
	if err != nil {
		return "", err
	}
	// Changed in the same second as it was read, it would look unchanged.
	if modErr == nil && start.Sub(modified) >= timeSlack {
		s.remember(key, &cachedItem{value: value, name: name, modified: modified, read: start})
	}
	return value, nil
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

// add makes the item anew and reads it back. It never changes one in place: an item that another
// program made first could let others read it, and would go on doing so.
func (s *itemStore) add(name, value string) error {
	if err := s.items.Delete(name); err != nil {
		return err
	}
	raw := encodeItem(value)
	defer clear(raw)
	if err := s.items.Add(name, raw); err != nil {
		return err
	}
	if got, err := s.item(name); err != nil {
		return err
	} else if got != value {
		return account.ErrCredentials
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
	last, known := s.cached(key)
	s.forget(key)
	g, err := s.old.current(key)
	if err != nil {
		return err
	}
	name := key + itemSuffix
	if g.count == 0 && !known {
		last, err = s.item(name)
		if err != nil && !errors.Is(err, account.ErrNotFound) && !errors.Is(err, account.ErrCredentials) {
			return err
		}
	}
	if err := s.add(name, value); err != nil {
		if g.count == 0 && last != "" {
			_ = s.add(name, last)
		}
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
// and would come back in its place. It reads no secret: that may ask for the
// password, and a refusal must not keep a login that has to go.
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
	modified, err := s.items.Modified(c.name)
	if fresh && err == nil && modified.Equal(c.modified) {
		// An old version may have signed in again.
		if _, err := s.items.Modified(key); c.name == key || errors.Is(err, mygo.ErrSecretNotFound) {
			return c.value, true
		}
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
