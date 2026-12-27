package launch

import (
	"context"
	"time"
)

type windowWatch func(context.Context, *processTree) error

// centeredOrigin uses the outer window size, including the title bar.
// Anchor oversized axes at the work area's leading edge.
func centeredOrigin(left, top, right, bottom, width, height int32) (int32, int32) {
	return left + max(0, (right-left-width)/2), top + max(0, (bottom-top-height)/2)
}

// A completed attempt includes skipping a maximized or fullscreen window.
func waitForWindow(ctx context.Context, attempt func() (bool, error)) error {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if done, err := attempt(); done || err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func (r *runner) startWindowWatch(tree *processTree, warn func(error)) func() {
	if r.watchWindow == nil {
		return func() {}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := r.watchWindow(ctx, tree); err != nil && err != context.Canceled {
			warn(err)
		}
	}()
	// Join before closing the Job handle or publishing game.exited.
	return func() { cancel(); <-done }
}
