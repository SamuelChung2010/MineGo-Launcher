package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/updater"
)

// mygo.Use panics at launch when a text does not fit its arguments.
func TestUpdaterOptions(t *testing.T) {
	opts := updaterOptions()
	if err := updater.New(opts).Setup(); err != nil {
		t.Fatal(err)
	}
	ready := fmt.Sprintf(opts.Strings[opts.Language].ReadyMessage, "MineGo Launcher", "9.9.9")
	if !strings.HasPrefix(ready, "MineGo Launcher 9.9.9 已安装") {
		t.Errorf("ready message = %q", ready)
	}
	if d := opts.ErrorDetail(errors.New("mygo: checking for updates: dial tcp")); strings.Contains(d, "mygo") || !strings.Contains(d, "发布页") {
		t.Errorf("error detail = %q", d)
	}
}

func TestRolledBackMessageNamesTheVersion(t *testing.T) {
	if d := rolledBackMessage("9.9.9").Detail; !strings.Contains(d, "9.9.9") {
		t.Errorf("detail = %q", d)
	}
}
