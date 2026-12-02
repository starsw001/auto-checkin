// Package datadir resolves the per-user data directory used to store the
// configuration, the log file and the dedicated browser profile used for the
// QR-code login flow.
//
// A GUI application started by double-clicking has an unpredictable working
// directory (often C:\Windows\System32), so every mutable file must live in a
// stable, per-user location instead of the current directory.
package datadir

import (
	"os"
	"path/filepath"
	"runtime"
)

// Dir returns the data directory for this tool, creating it if needed.
func Dir() string {
	if env := os.Getenv("CHECKIN_DATA_DIR"); env != "" {
		_ = os.MkdirAll(env, 0755)
		return env
	}
	var dir string
	switch runtime.GOOS {
	case "windows":
		if base := os.Getenv("LOCALAPPDATA"); base != "" {
			dir = filepath.Join(base, "AICheckin")
		}
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, "Library", "Application Support", "AICheckin")
		}
	default:
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, ".local", "share", "aicheckin")
		}
	}
	if dir == "" {
		dir = "."
	}
	_ = os.MkdirAll(dir, 0755)
	return dir
}

// Path joins the given elements onto the data directory.
func Path(elem ...string) string {
	return filepath.Join(append([]string{Dir()}, elem...)...)
}

// BrowserProfile returns the dedicated Chromium profile directory used for the
// QR-code login flow. It must NOT be the user's normal Chrome profile:
// Chrome 136+ refuses to enable remote debugging on the default profile, and
// the browser holds its cookie database with an exclusive lock anyway.
func BrowserProfile() string {
	return Path("chrome-profile")
}
