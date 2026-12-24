//go:build unix

package main

import (
	"errors"
	"os"
	"syscall"
)

// tryLock locks the file at path for this process until the file is closed.
// It returns nil when another process holds the lock.
func tryLock(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err == nil {
		return f, nil
	}
	_ = f.Close()
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil, nil
	}
	return nil, err
}

// shareLock has the processes that this one starts keep the lock f too,
// until unshare: the lock is then free once f is closed and they have
// ended. A game started meanwhile keeps it as well, which only puts off the
// next update.
func shareLock(f *os.File) (unshare func(), err error) {
	// Unlike f, a duplicate is not closed on exec, and has the same lock.
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		return nil, err
	}
	return func() { _ = syscall.Close(fd) }, nil
}
