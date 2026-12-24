//go:build e2e

package main

import (
	"context"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"

	"github.com/egoist/mygo"
)

// An e2e build reads updates from the directory MINEGO_UPDATE_DIR names, as
// `mygo build` wrote it, instead of from GitHub: a real machine can then run
// a whole update without publishing a release (ADR 0013). Signatures are
// checked as always.
func init() {
	if dir := os.Getenv("MINEGO_UPDATE_DIR"); dir != "" {
		mygo.Updater.SetSource(updateDir(dir))
	}
}

type updateDir string

func (d updateDir) Manifest(context.Context, bool) (io.ReadCloser, error) {
	return os.Open(filepath.Join(string(d), "update-"+runtime.GOOS+"-"+runtime.GOARCH+".json"))
}

func (d updateDir) Open(_ context.Context, url string) (io.ReadCloser, error) {
	return os.Open(filepath.Join(string(d), path.Base(url)))
}
