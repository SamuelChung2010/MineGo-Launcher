//go:build !windows

package launch

func platformWindowWatch() windowWatch { return nil }
