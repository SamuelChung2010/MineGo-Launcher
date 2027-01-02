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
	// pendingSuffix names the record of an unfinished takeover.
	pendingSuffix = "/v2/pending"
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
// to an old version and signed in there. While the old format has an index, it
// counts. A takeover writes the value to a pending item, removes the index,
// writes the record, and then removes the chunks and the pending item. An old
// version removes the chunks before the index, so a pending item alone counts
// only if they are there: otherwise the old version removed the secret.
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
	g, err := s.old.current(key) // no prompt when there is none
	if err != nil {
		return "", err
	}
	if g.count > 0 {
		value, err := s.old.read(g)
		if err != nil {
			return "", err
		}
		_ = s.takeOver(key, g, value) // tried again next time
		return value, nil
	}
	value, final, err := s.record(key)
	if err != nil {
		return "", err
	}
	if !final {
		_ = s.write(key, value, "")
		return value, nil
	}
	// Changed in the same second as it was read, it would look unchanged.
	if s.finish(key) == nil && modErr == nil && start.Sub(modified) >= timeSlack {
		s.remember(key, value, modified, start)
	}
	return value, nil
}

// record reads what counts when the old format has no index: the record, or
// else the pending item of a takeover that got as far as removing the index.
func (s *itemStore) record(key string) (value string, final bool, err error) {
	_, value, err = s.item(key + itemSuffix)
	if !errors.Is(err, account.ErrNotFound) {
		return value, true, err
	}
	old, value, err := s.item(key + pendingSuffix)
	if err != nil {
		return "", false, err
	}
	switch _, err := s.items.Modified(chunks(key, old).prefix + "0"); {
	case errors.Is(err, mygo.ErrSecretNotFound):
		return "", false, account.ErrNotFound
	case err != nil:
		return "", false, err
	}
	return value, false, nil
}

func (s *itemStore) item(name string) (old, value string, err error) {
	raw, err := s.items.Get(name)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return "", "", account.ErrNotFound
	}
	if err != nil {
		return "", "", err
	}
	defer clear(raw)
	old, value, ok := decodeItem(raw)
	if !ok {
		return "", "", account.ErrCredentials
	}
	return old, value, nil
}

// takeOver stores value in place of generation g. Until it succeeds g counts.
func (s *itemStore) takeOver(key string, g generation, value string) error {
	old := strings.TrimPrefix(g.prefix, key+"/") + strconv.Itoa(g.count)
	if err := s.add(key+pendingSuffix, old, value); err != nil {
		return err
	}
	if gotOld, got, err := s.item(key + pendingSuffix); err != nil {
		return err
	} else if gotOld != old || got != value {
		return account.ErrCredentials
	}
	// An earlier record would count over the pending item.
	if err := s.items.Delete(key + itemSuffix); err != nil {
		return err
	}
	if err := s.old.backend.Delete(key); err != nil {
		return err
	}
	// The pending item counts now. Get does the rest if this fails.
	_ = s.write(key, value, "")
	return nil
}

// write stores the record when the old format has no index. If that fails it
// puts last back, if given.
func (s *itemStore) write(key, value, last string) error {
	if err := s.add(key+itemSuffix, "", value); err != nil {
		if last != "" {
			_ = s.add(key+itemSuffix, "", last)
		}
		return err
	}
	_ = s.finish(key) // tried again by Get
	return nil
}

// add makes the item anew. It never changes one in place: an item that another
// program made first could let others read it, and would go on doing so.
func (s *itemStore) add(name, old, value string) error {
	if err := s.items.Delete(name); err != nil {
		return err
	}
	raw := encodeItem(old, value)
	defer clear(raw)
	return s.items.Add(name, raw)
}

// finish removes what a takeover left. The pending item goes last: it tells
// which chunks there are.
func (s *itemStore) finish(key string) error {
	if _, err := s.items.Modified(key + pendingSuffix); errors.Is(err, mygo.ErrSecretNotFound) {
		return nil
	}
	old, _, err := s.item(key + pendingSuffix)
	if err == nil {
		if err := s.old.clear(chunks(key, old)); err != nil {
			return err
		}
	} else if !errors.Is(err, account.ErrNotFound) && !errors.Is(err, account.ErrCredentials) {
		return err
	}
	return s.items.Delete(key + pendingSuffix)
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
	if last, ok := s.cached(key); ok { // and there is no old format
		s.forget(key)
		return s.write(key, value, last)
	}
	g, err := s.old.current(key)
	if err != nil {
		return err
	}
	if g.count > 0 {
		return s.takeOver(key, g, value)
	}
	last, final, err := s.record(key)
	if err != nil && !errors.Is(err, account.ErrNotFound) && !errors.Is(err, account.ErrCredentials) {
		return err
	}
	if !final {
		last = "" // it stays in the pending item
	}
	return s.write(key, value, last)
}

// Delete removes the record first if it does not count. Were it interrupted in
// the other order, an earlier login would come back. It reads no secret, unless
// a takeover has not finished: that may ask for the password, and a refusal
// must not keep a login that has to go.
func (s *itemStore) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.forget(key)
	unlock, err := s.lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.finish(key); err != nil {
		return err
	}
	for _, suffix := range []string{pendingSuffix, itemSuffix} {
		if err := s.items.Delete(key + suffix); err != nil {
			return err
		}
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

// chunks returns the generation that a pending item names.
func chunks(key, old string) generation {
	nonce, num, _ := strings.Cut(old, "/")
	n, _ := strconv.Atoi(num)
	return generation{key + "/" + nonce + "/", min(max(n, 0), 64)}
}

// An item is "2:<old generation>:<SHA-256 of the value>:<value>". Only a
// pending one names a generation, as "<nonce>/<count>".
func encodeItem(old, value string) []byte {
	sum := sha256.Sum256([]byte(value))
	return []byte("2:" + old + ":" + hex.EncodeToString(sum[:]) + ":" + value)
}

func decodeItem(raw []byte) (old, value string, ok bool) {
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
