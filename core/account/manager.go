package account

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ErrCredentials means the system credential store could not be accessed.
var ErrCredentials = errors.New("无法访问系统凭据库，请解锁凭据库或重新登录")

// Manager serializes changes across public metadata and the protected
// session. Never trust a verified flag or expiry edited in accounts.json.
type Manager struct {
	mu         sync.Mutex
	store      Store
	secrets    SecretStore
	auth       authClient
	refreshing map[string]chan struct{} // protected by mu, one renewal per profile
}

// NewManager binds this launcher instance to its own authentication client.
func NewManager(store Store, secrets SecretStore, client *http.Client, clientID string, now func() time.Time) *Manager {
	return &Manager{store: store, secrets: secrets, auth: authClient{client, clientID, now, waitForPoll}}
}

type session struct {
	Profile         Account
	Refresh, Access string
}

func (m *Manager) key(id string) string { return m.auth.clientID + "/" + id }

// An editable metadata ID must never address a different credential or chunk.
func validProfileKey(a Account) bool {
	u := a.UUID
	if a.Kind != Microsoft || a.ID != "msa:"+u || len(u) != 36 || u[8] != '-' || u[13] != '-' || u[18] != '-' || u[23] != '-' {
		return false
	}
	raw, err := hex.DecodeString(strings.ReplaceAll(u, "-", ""))
	return err == nil && len(raw) == 16
}

func (m *Manager) read(a Account) (session, error) {
	var s session
	if m.secrets == nil || m.auth.clientID == "" || !validProfileKey(a) {
		return s, ErrCredentials
	}
	raw, err := m.secrets.Get(m.key(a.ID))
	if err != nil || json.Unmarshal([]byte(raw), &s) != nil ||
		s.Profile.ID != a.ID || s.Profile.UUID != a.UUID || s.Profile.Kind != Microsoft ||
		!s.Profile.Verified || s.Refresh == "" || s.Access == "" {
		return session{}, ErrCredentials
	}
	// Both are saved together, so another time means that this session is not
	// the last one: on macOS an old version may have replaced and then revoked
	// it (ADR 0015). Leave it alone: another process may be between the two.
	if public, own := a.ExpiresAt, s.Profile.ExpiresAt; !public.IsZero() && !own.IsZero() && !public.Equal(own) {
		return session{}, ErrCredentials
	}
	return s, nil
}

// List returns profiles without credentials. Missing secrets never unlock
// offline play. Keep stale metadata visible so the user can remove it.
func (m *Manager) List(ctx context.Context) ([]Account, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := m.store.List(ctx)
	if err != nil {
		return nil, err
	}
	for i, a := range list {
		list[i].Verified = false
		list[i].AccessToken = ""
		if a.Kind == Offline {
			if m.bound(a) {
				if profile, ok := m.owner(list, a.Owner); ok {
					list[i].Verified = true
					list[i].OwnerName = profile.Name
				}
			}
			continue
		}
		if s, err := m.read(a); err == nil {
			list[i] = s.Profile
		}
	}
	return list, ctx.Err()
}

// Login presents the user code once, then polls until approval or cancellation.
func (m *Manager) Login(ctx context.Context, show func(DeviceCode)) error {
	_, err := m.LoginID(ctx, show)
	return err
}

// LoginID returns only the public account ID after the session is saved.
func (m *Manager) LoginID(ctx context.Context, show func(DeviceCode)) (string, error) {
	if show == nil {
		return "", errors.New("缺少设备代码显示回调")
	}
	ms, err := m.auth.device(ctx, show)
	if err != nil {
		return "", err
	}
	player, err := m.auth.exchange(ctx, ms)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.save(ctx, player, ms.Refresh); err != nil {
		return "", err
	}
	delete(m.refreshing, player.ID)
	return player.ID, nil
}

func (m *Manager) save(ctx context.Context, player Account, refresh string) error {
	if m.secrets == nil {
		return ErrCredentials
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s := session{Profile: player, Refresh: refresh, Access: player.AccessToken}
	s.Profile.AccessToken = ""
	raw, err := json.Marshal(s)
	if err != nil {
		return ErrCredentials
	}
	key := m.key(player.ID)
	if m.secrets.Set(key, string(raw)) != nil {
		return ErrCredentials
	}
	if err := m.store.Save(ctx, s.Profile); err != nil {
		if m.secrets.Delete(key) != nil {
			return errors.Join(err, ErrCredentials)
		}
		return err
	}
	return nil
}

// Remove revokes local use before deleting the public metadata.
func (m *Manager) Remove(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := m.store.List(ctx)
	if err != nil {
		return err
	}
	for _, a := range list {
		if a.ID != id || a.Kind != Microsoft {
			continue
		}
		if validProfileKey(a) && (m.secrets == nil || m.secrets.Delete(m.key(id)) != nil) {
			return ErrCredentials
		}
		delete(m.refreshing, id)
		return m.store.Delete(ctx, id)
	}
	return ErrNotFound
}

// sessionLocked requires both public membership and a protected session.
func (m *Manager) sessionLocked(ctx context.Context, id string) (session, error) {
	list, err := m.store.List(ctx)
	if err != nil {
		return session{}, err
	}
	for _, a := range list {
		if a.ID == id && a.Kind == Microsoft {
			return m.read(a)
		}
	}
	return session{}, fmt.Errorf("未找到所选微软账户，请重新登录：%w", ErrNotFound)
}

func (m *Manager) microsoft(ctx context.Context, id string) (Account, error) {
	for {
		m.mu.Lock()
		s, err := m.sessionLocked(ctx, id)
		if err != nil {
			m.mu.Unlock()
			return Account{}, err
		}
		if s.Profile.ExpiresAt.After(m.auth.now().Add(time.Minute)) {
			m.mu.Unlock()
			s.Profile.AccessToken = s.Access
			return s.Profile, nil
		}
		if done := m.refreshing[id]; done != nil {
			m.mu.Unlock()
			select {
			case <-done:
				continue // Recheck membership and use the renewed session.
			case <-ctx.Done():
				return Account{}, ctx.Err()
			}
		}
		if m.refreshing == nil {
			m.refreshing = make(map[string]chan struct{})
		}
		done := make(chan struct{})
		m.refreshing[id] = done
		m.mu.Unlock()
		return m.renew(ctx, s, done)
	}
}

func (m *Manager) renew(ctx context.Context, s session, done chan struct{}) (Account, error) {
	id := s.Profile.ID
	ms, err := m.auth.refresh(ctx, s.Refresh)
	var player Account
	if err == nil {
		player, err = m.auth.exchange(ctx, ms)
		if err == nil && player.ID != id {
			err = ErrInvalidRefresh
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	defer close(done)
	// Sign-out or a fresh login invalidates even a late revocation response.
	if m.refreshing[id] != done {
		return Account{}, ErrInvalidRefresh
	}
	delete(m.refreshing, id)
	current, readErr := m.sessionLocked(ctx, id)
	if readErr != nil {
		return Account{}, readErr
	}
	if current != s {
		return Account{}, ErrInvalidRefresh
	}
	if err != nil {
		if errors.Is(err, ErrNotOwned) || errors.Is(err, ErrNoProfile) || errors.Is(err, ErrInvalidRefresh) {
			if m.secrets.Delete(m.key(id)) != nil {
				return Account{}, errors.Join(err, ErrCredentials)
			}
		}
		return Account{}, err
	}
	if err := m.save(ctx, player, ms.Refresh); err != nil {
		return Account{}, err
	}
	return player, nil
}
