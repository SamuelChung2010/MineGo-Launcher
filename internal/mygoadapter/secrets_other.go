//go:build !darwin

package mygoadapter

import (
	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/egoist/mygo"
)

// Secrets is the system's credential store.
func Secrets() account.SecretStore {
	return secretStore{mygo.Secrets.Service(secretService)}
}
