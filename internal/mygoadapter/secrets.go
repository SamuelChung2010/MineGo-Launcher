package mygoadapter

import (
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/egoist/mygo"
)

// secretService is the credential namespace that the GUI and CLI share.
const secretService = "io.github.samuelchung2010.minego"

type backend interface {
	Get(string) ([]byte, error)
	Set(string, []byte, ...mygo.SecretOptions) error
	Delete(string) error
}

// MyGo limits every entry to 2560 bytes, even outside Windows. Publish a
// generation only after all chunks are present. No file fallback.
// macOS used this format up to v0.5.0 (secrets_item.go).
type secretStore struct{ backend backend }
type generation struct {
	prefix string
	count  int
}

func (s secretStore) current(key string) (generation, error) {
	b, err := s.backend.Get(key)
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return generation{}, nil
	}
	if err != nil {
		return generation{}, err
	}
	nonce, num, ok := strings.Cut(string(b), ":")
	n, err := strconv.Atoi(num)
	if !ok || err != nil || n < 1 || n > 64 || len(nonce) < 26 || len(nonce) > 64 || !utf8.ValidString(nonce) {
		return generation{}, account.ErrCredentials
	}
	return generation{key + "/" + nonce + "/", n}, nil
}

func (s secretStore) Get(key string) (string, error) {
	g, err := s.current(key)
	if err != nil {
		return "", err
	}
	if g.count == 0 {
		return "", account.ErrNotFound
	}
	return s.read(g)
}

func (s secretStore) read(g generation) (string, error) {
	var value strings.Builder
	for i := range g.count {
		b, err := s.backend.Get(g.prefix + strconv.Itoa(i))
		if errors.Is(err, mygo.ErrSecretNotFound) {
			return "", account.ErrCredentials // A damaged binding is still reserved.
		}
		if err != nil {
			return "", err
		}
		value.Write(b)
	}
	return value.String(), nil
}

func (s secretStore) Set(key, value string) error {
	old, err := s.current(key)
	if err != nil {
		return err
	}
	const size = mygo.MaxSecretSize
	if len(value) == 0 || len(value) > 64*size {
		return account.ErrCredentials
	}
	nonce := rand.Text()
	g := generation{prefix: key + "/" + nonce + "/"}
	for len(value) > 0 {
		n := min(len(value), size)
		if err := s.backend.Set(g.prefix+strconv.Itoa(g.count), []byte(value[:n])); err != nil {
			return errors.Join(err, s.clear(g))
		}
		g.count++
		value = value[n:]
	}
	if err := s.backend.Set(key, fmt.Appendf(nil, "%s:%d", nonce, g.count)); err != nil {
		return errors.Join(err, s.clear(g))
	}
	return s.clear(old)
}

func (s secretStore) clear(g generation) error {
	var err error
	for i := range g.count {
		err = errors.Join(err, s.backend.Delete(g.prefix+strconv.Itoa(i)))
	}
	return err
}

func (s secretStore) Delete(key string) error {
	g, err := s.current(key)
	if err != nil {
		return err
	}
	if err := s.clear(g); err != nil {
		return err
	}
	return s.backend.Delete(key)
}
