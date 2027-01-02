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
	// Set changes an existing item in place, so that the system keeps what
	// the user allowed.
	Set(key string, value []byte) error
	Delete(key string) error
	// Modified tells when the item changed last, without asking the user.
	Modified(key string) (time.Time, error)
}

// itemStore keeps every secret in one item, where the system may ask for the
// user's password for each item it reads (macOS). It takes over what
// secretStore, the old format, left.
//
// Both can exist: after an interrupted takeover, or after the user went back
// to an old version and signed in there. The record names the old generation
// that it replaces. If the index still has that one, only the clean-up is
// missing. Any other generation was written later, so it counts.
type itemStore struct {
	old   secretStore
	items itemBackend

	mu    sync.Mutex
	cache map[string]*cachedItem
}

type cachedItem struct {
	value    string
	modified time.Time
	expiry   *time.Timer
}

func newItemStore(old backend, items itemBackend) *itemStore {
	return &itemStore{old: secretStore{old}, items: items, cache: make(map[string]*cachedItem)}
}

func (s *itemStore) Get(key string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if value, ok := s.cached(key); ok {
		return value, nil
	}
	value, err := s.read(key)
	if errors.Is(err, account.ErrCredentials) {
		// Another MineGo may have taken the old format over meanwhile.
		value, err = s.read(key)
	}
	return value, err
}

func (s *itemStore) read(key string) (string, error) {
	start := time.Now()
	modified, modErr := s.items.Modified(key + itemSuffix)
	raw, err := s.items.Get(key + itemSuffix)
	found := err == nil
	if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
		return "", err
	}
	replaces, value, valid := decodeItem(raw)
	g, err := s.old.current(key) // no prompt when there is none
	if err != nil {
		return "", err
	}
	switch {
	case g.count == 0 && !found:
		return "", account.ErrNotFound
	case g.count == 0 && !valid:
		return "", account.ErrCredentials
	case g.count == 0:
		// Changed in the same second as it was read, it would look unchanged.
		if modErr == nil && start.Sub(modified) >= timeSlack {
			s.remember(key, value, modified)
		}
		return value, nil
	case valid && replaces == nonceOf(key, g):
		_ = s.removeOld(key, g) // tried again next time
		return value, nil
	}
	value, err = s.old.read(g)
	if err != nil {
		return "", err
	}
	// Until this succeeds the old format stays in use.
	_ = s.replace(key, g, value)
	return value, nil
}

// replace writes the record and removes generation g, if there is one, once
// the record reads back the same.
func (s *itemStore) replace(key string, g generation, value string) error {
	raw := encodeItem(nonceOf(key, g), value)
	if err := s.items.Set(key+itemSuffix, raw); err != nil {
		return err
	}
	if g.count == 0 {
		return nil
	}
	back, err := s.items.Get(key + itemSuffix)
	if err != nil {
		return err
	}
	if string(back) != string(raw) {
		return account.ErrCredentials // its checksum is wrong, so g still counts
	}
	_ = s.removeOld(key, g) // the record counts now; Get tries again
	return nil
}

func (s *itemStore) removeOld(key string, g generation) error {
	// The index last: it is the way to the chunks.
	if err := s.old.clear(g); err != nil {
		return err
	}
	return s.old.backend.Delete(key)
}

func (s *itemStore) Set(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forget(key)
	if len(value) == 0 || len(value) > 64*mygo.MaxSecretSize {
		return account.ErrCredentials
	}
	g, err := s.old.current(key)
	if err != nil {
		return err
	}
	return s.replace(key, g, value)
}

// Delete removes the old format first: left alone, it would bring the account
// back.
func (s *itemStore) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forget(key)
	if err := s.old.Delete(key); err != nil {
		return err
	}
	return s.items.Delete(key + itemSuffix)
}

// cached returns a value read shortly before if its item certainly has not
// changed since, in this process or another. Any doubt means reading again.
func (s *itemStore) cached(key string) (string, bool) {
	c := s.cache[key]
	if c == nil {
		return "", false
	}
	modified, err := s.items.Modified(key + itemSuffix)
	if err == nil && modified.Equal(c.modified) {
		// An old version may have signed in again.
		if _, err := s.items.Modified(key); errors.Is(err, mygo.ErrSecretNotFound) {
			return c.value, true
		}
	}
	s.forget(key)
	return "", false
}

func (s *itemStore) remember(key, value string, modified time.Time) {
	s.forget(key)
	c := &cachedItem{value: value, modified: modified}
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

func nonceOf(key string, g generation) string {
	return strings.Trim(strings.TrimPrefix(g.prefix, key), "/")
}

// A record is "2:<replaced generation>:<SHA-256 of the value>:<value>".
func encodeItem(replaces, value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return []byte("2:" + replaces + ":" + hex.EncodeToString(sum[:]) + ":" + value)
}

func decodeItem(raw []byte) (replaces, value string, ok bool) {
	parts := strings.SplitN(string(raw), ":", 4)
	if len(parts) != 4 || parts[0] != "2" {
		return "", "", false
	}
	sum := sha256.Sum256([]byte(parts[3]))
	if parts[2] != hex.EncodeToString(sum[:]) {
		return "", "", false
	}
	return parts[1], parts[3], true
}
