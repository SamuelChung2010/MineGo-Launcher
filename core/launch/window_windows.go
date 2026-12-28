package launch

import (
	"context"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

var (
	windowAPI     = syscall.NewLazyDLL("user32.dll")
	setThreadDPI  = windowAPI.NewProc("SetThreadDpiAwarenessContext")
	findWindow    = windowAPI.NewProc("FindWindowExW")
	windowPID     = windowAPI.NewProc("GetWindowThreadProcessId")
	windowVisible = windowAPI.NewProc("IsWindowVisible")
	windowStyle   = windowAPI.NewProc("GetWindowLongW")
	windowOwner   = windowAPI.NewProc("GetWindow")
	windowTitle   = windowAPI.NewProc("GetWindowTextW")
	windowBounds  = windowAPI.NewProc("GetWindowRect")
	pointMonitor  = windowAPI.NewProc("MonitorFromPoint")
	windowMonitor = windowAPI.NewProc("MonitorFromWindow")
	monitorInfo   = windowAPI.NewProc("GetMonitorInfoW")
	setWindowPos  = windowAPI.NewProc("SetWindowPos")
	inJob         = kernel32.NewProc("IsProcessInJob")
)

type windowRect struct{ left, top, right, bottom int32 }
type monitorData struct {
	size         uint32
	screen, work windowRect
	flags        uint32
}

func platformWindowWatch() windowWatch { return watchGameWindow }

func watchGameWindow(ctx context.Context, tree *processTree) error {
	// Oracle's java8path forwards to a second javaw.exe. The private Job
	// contains both, but never a game started by a different launch.
	return waitForWindow(ctx, func() (bool, error) {
		for _, class := range []string{"LWJGL", "GLFW30", "SDL_app"} {
			name, err := syscall.UTF16PtrFromString(class)
			if err != nil {
				return false, err
			}
			var hwnd uintptr
			for ctx.Err() == nil {
				hwnd, _, _ = findWindow.Call(0, hwnd, uintptr(unsafe.Pointer(name)), 0)
				if hwnd == 0 {
					break
				}
				if matchesGameWindow(hwnd, tree.job) {
					return centerWindow(ctx, hwnd, tree.job, class)
				}
			}
		}
		return false, nil
	})
}

func belongsToGame(hwnd uintptr, job syscall.Handle) bool {
	var pid uint32
	windowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if pid == 0 {
		return false
	}
	proc, err := syscall.OpenProcess(0x1000, false, pid) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(proc)
	var member int32
	ok, _, _ := inJob.Call(uintptr(proc), uintptr(job), uintptr(unsafe.Pointer(&member)))
	return ok != 0 && member != 0
}

func matchesGameWindow(hwnd uintptr, job syscall.Handle) bool {
	visible, _, _ := windowVisible.Call(hwnd)
	if !belongsToGame(hwnd, job) {
		return false
	}
	owner, _, _ := windowOwner.Call(hwnd, 4)         // GW_OWNER
	ex, _, _ := windowStyle.Call(hwnd, ^uintptr(19)) // GWL_EXSTYLE
	// Ignore Java splash screens, GLFW helper windows and early loader progress.
	var title [256]uint16
	windowTitle.Call(hwnd, uintptr(unsafe.Pointer(&title[0])), uintptr(len(title)))
	return isGameWindow(visible != 0, owner != 0, ex&0x80 != 0, syscall.UTF16ToString(title[:]))
}

func centerWindow(ctx context.Context, hwnd uintptr, job syscall.Handle, class string) (bool, error) {
	if err := setThreadDPI.Find(); err != nil {
		return false, fmt.Errorf("DPI context: %w", err)
	}
	// Keep all geometry in physical pixels. Never leak a changed DPI mode
	// to another goroutine on this thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	previous, _, err := setThreadDPI.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2
	if previous == 0 {
		return false, fmt.Errorf("set DPI context: %w", err)
	}
	defer setThreadDPI.Call(previous)
	const (
		caption   = 0x00c00000
		maximized = 0x01000000
		minimized = 0x20000000
	)
	style, _, _ := windowStyle.Call(hwnd, ^uintptr(15)) // GWL_STYLE

	var rect windowRect
	if ok, _, err := windowBounds.Call(hwnd, uintptr(unsafe.Pointer(&rect))); ok == 0 {
		return false, fmt.Errorf("window bounds: %w", err)
	}
	var m uintptr
	if class == "LWJGL" {
		// LWJGL 2 uses the primary mode even when DPI scaling puts the window on another display.
		m, _, _ = pointMonitor.Call(0, 1) // POINT{0,0}, MONITOR_DEFAULTTOPRIMARY
	} else {
		m, _, _ = windowMonitor.Call(hwnd, 2) // MONITOR_DEFAULTTONEAREST
	}
	var info monitorData
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, err := monitorInfo.Call(m, uintptr(unsafe.Pointer(&info))); ok == 0 {
		return false, fmt.Errorf("monitor bounds: %w", err)
	}
	s, w := info.screen, info.work
	if skipCentering(style&caption == caption, style&maximized != 0, style&minimized != 0, rect == s) {
		return true, nil
	}
	x, y := centeredOrigin(w.left, w.top, w.right, w.bottom, rect.right-rect.left, rect.bottom-rect.top)
	if x == rect.left && y == rect.top {
		return true, nil
	}
	if ctx.Err() != nil || !belongsToGame(hwnd, job) {
		return false, ctx.Err()
	}
	// NOSIZE | NOZORDER | NOACTIVATE | ASYNCWINDOWPOS: don't block on
	// a game thread busy loading assets.
	if ok, _, err := setWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), 0, 0, 0x4015); ok == 0 {
		return false, fmt.Errorf("set window position: %w", err)
	}
	return true, nil
}
