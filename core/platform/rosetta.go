package platform

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"time"
)

// RosettaMissing reports whether this Mac certainly cannot run Intel
// programs, because Rosetta 2 is not installed. When in doubt it reports
// false: starting the program then shows what is wrong. Call it only on an
// Apple silicon Mac; it runs a command that exists nowhere else.
func RosettaMissing(ctx context.Context) bool {
	return rosettaMissing(ctx, "/Library/Apple/usr/libexec/oah/libRosettaRuntime", "/usr/bin/arch", "-x86_64", "/usr/bin/true")
}

// rosettaMissing looks for the runtime's file first. Where a macOS release
// keeps it elsewhere, running an Intel program decides.
func rosettaMissing(ctx context.Context, runtime, name string, args ...string) bool {
	if _, err := os.Stat(runtime); err == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	// Only EBADARCH means that; a sandbox, say, refuses for other reasons.
	return err != nil && bytes.Contains(out, []byte("Bad CPU type"))
}
