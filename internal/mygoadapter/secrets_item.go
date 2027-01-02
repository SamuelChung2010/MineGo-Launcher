package mygoadapter

import (
	"bytes"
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
	lock  func() (unlock func(), err error)

	mu    sync.Mutex
	cache map[string]*cachedItem
}

type cachedItem struct {
	value    string
	modified time.Time
	read     time.Time
	expiry   *time.Timer
}

// newItemStore's lock keeps other processes out until unlock: one that took
// over an old login it had read before could bring back an account that
// another has just removed.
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
	modified, modErr := s.items.Modified(key + itemSuffix)
	st, err := s.state(key)
	if err != nil {
		return "", err
	}
	switch {
	case st.useOld:
		value, err := s.old.read(st.old)
		if err != nil {
			return "", err
		}
		// Until this succeeds the old format stays in use.
		_ = s.replace(key, st, value)
		return value, nil
	case !st.found:
		return "", account.ErrNotFound
	case !st.valid:
		return "", account.ErrCredentials
	case st.old.count > 0:
		_ = s.removeOld(key, st.old) // tried again next time
	case modErr == nil && start.Sub(modified) >= timeSlack:
		// Changed in the same second as it was read, it would look unchanged.
		s.remember(key, st.value, modified, start)
	}
	return st.value, nil
}

// itemState is what both formats hold for a key.
type itemState struct {
	found, valid bool // the record is there, and intact
	replaces     string
	value        string
	old          generation // count is 0 without one
	useOld       bool       // old counts, not the record
}

func (s *itemStore) state(key string) (itemState, error) {
	raw, err := s.items.Get(key + itemSuffix)
	if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
		return itemState{}, err
	}
	defer clear(raw)
	st := itemState{found: err == nil}
	st.replaces, st.value, st.valid = decodeItem(raw)
	if st.old, err = s.old.current(key); err != nil { // no prompt when there is none
		return itemState{}, err
	}
	st.useOld = st.old.count > 0 && !(st.valid && st.replaces == nonceOf(key, st.old))
	return st, nil
}

// replace writes the record over st and removes the old generation, if there
// is one, once the record reads back the same.
func (s *itemStore) replace(key string, st itemState, value string) error {
	g := st.old
	raw := encodeItem(nonceOf(key, g), value)
	defer clear(raw)
	// Never in place: an item that another program made first could let others
	// read it, and would go on doing so.
	if err := s.items.Delete(key + itemSuffix); err != nil {
		return err
	}
	if err := s.items.Add(key+itemSuffix, raw); err != nil {
		if st.valid && !st.useOld {
			last := encodeItem(st.replaces, st.value)
			defer clear(last)
			_ = s.items.Add(key+itemSuffix, last)
		}
		return err
	}
	if g.count == 0 {
		return nil
	}
	back, err := s.items.Get(key + itemSuffix)
	if err != nil {
		return err
	}
	defer clear(back)
	if !bytes.Equal(back, raw) {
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
	if len(value) == 0 || len(value) > 64*mygo.MaxSecretSize {
		return account.ErrCredentials
	}
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	st := itemState{valid: true}
	var ok bool
	if st.value, ok = s.cached(key); !ok { // else there is no old format
		if st, err = s.state(key); err != nil {
			return err
		}
	}
	s.forget(key)
	return s.replace(key, st, value)
}

// Delete removes what does not count first. Were it interrupted in the other
// order, an earlier login would come back.
func (s *itemStore) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forget(key)
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	// Usually there is only the record. It goes unread: reading may ask for
	// the password, and a refusal must not keep a login that has to go.
	if _, err := s.items.Modified(key); errors.Is(err, mygo.ErrSecretNotFound) {
		return s.items.Delete(key + itemSuffix)
	}
	st, err := s.state(key)
	if err != nil {
		return err
	}
	if st.useOld {
		if err := s.items.Delete(key + itemSuffix); err != nil {
			return err
		}
		return s.old.Delete(key)
	}
	if st.old.count > 0 {
		if err := s.removeOld(key, st.old); err != nil {
			return err
		}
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
	// The timer can be late, and stands still while the computer sleeps. So
	// does one of the two clocks.
	now := time.Now()
	wall := now.Round(0).Sub(c.read.Round(0))
	fresh := now.Sub(c.read) < cacheFor && wall >= 0 && wall < cacheFor
	modified, err := s.items.Modified(key + itemSuffix)
	if fresh && err == nil && modified.Equal(c.modified) {
		// An old version may have signed in again.
		if _, err := s.items.Modified(key); errors.Is(err, mygo.ErrSecretNotFound) {
			return c.value, true
		}
	}
	s.forget(key)
	return "", false
}

func (s *itemStore) remember(key, value string, modified, read time.Time) {
	s.forget(key)
	c := &cachedItem{value: value, modified: modified, read: read}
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
