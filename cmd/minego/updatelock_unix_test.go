//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"

	"github.com/SamuelChung2010/MineGo/internal/gui"
)

// PR #122 review: on macOS a helper process puts the new version in place
// after MineGo has exited. A MineGo started in between, from the old
// version, must not install until the helper is done, nor after.
func TestStagedInstallationIsLockedUntilInPlace(t *testing.T) {
	in := newTestInstall(t)
	first := in.start(t)
	first.staged = true
	if err := os.WriteFile(in.exe+".next", []byte("new version"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Like MyGo's helper, but it waits for its input, not for a process.
	helper := exec.Command("/bin/sh", "-c", `read _; mv "$1.next" "$1"`, "helper", in.exe)
	exited, err := helper.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := first.install(context.Background(), func(context.Context) error { return helper.Start() }); err != nil {
		t.Fatal(err)
	}
	if err := first.held.Close(); err != nil { // the first MineGo exits
		t.Fatal(err)
	}
	first.held = nil

	never := func(context.Context) error {
		t.Error("the second MineGo installed too")
		return nil
	}
	second := in.start(t)
	second.staged = true
	if err := second.install(context.Background(), never); !errors.Is(err, gui.ErrUpdateBusy) {
		t.Errorf("install before the helper is done = %v, want busy", err)
	}
	if _, err := exited.Write([]byte("\n")); err != nil {
		t.Fatal(err)
	}
	if err := helper.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := second.install(context.Background(), never); !errors.Is(err, gui.ErrUpdateReplaced) {
		t.Errorf("install after the helper is done = %v, want replaced", err)
	}

	// The new version is free to update.
	if err := in.start(t).install(context.Background(), in.replace); err != nil {
		t.Errorf("install from the new version = %v", err)
	}
}

// A failed installation on macOS leaves the lock to nobody.
func TestFailedStagedInstallationUnlocks(t *testing.T) {
	in := newTestInstall(t)
	u := in.start(t)
	u.staged = true
	broken := errors.New("not signed")
	if err := u.install(context.Background(), func(context.Context) error { return broken }); !errors.Is(err, broken) {
		t.Fatalf("install = %v", err)
	}
	lock, err := tryLock(u.lockPath)
	if err != nil || lock == nil {
		t.Fatalf("lock after a failure = %v, %v", lock, err)
	}
	_ = lock.Close()
}
