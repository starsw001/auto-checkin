//go:build windows

package main

import (
	"os"
	"syscall"
)

var (
	kernel32            = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleWnd   = kernel32.NewProc("GetConsoleWindow")
	procAttachConsole   = kernel32.NewProc("AttachConsole")
	procSetConsoleOutCP = kernel32.NewProc("SetConsoleOutputCP")
	procSetConsoleCP    = kernel32.NewProc("SetConsoleCP")
	attachParentProcess = uint32(0xFFFFFFFF) // (DWORD)-1
	utf8CodePage        = uint32(65001)
)

// setupConsole prepares the console for UTF-8 output.
//
// A binary built with -H windowsgui has no console of its own, so running
// "checkin.exe doctor" from a terminal would show nothing. In that case we
// attach to the parent console and reopen CONOUT$.
func setupConsole(attach bool) {
	// If we already own a console there is nothing to attach.
	hasConsole := false
	if h, _, _ := procGetConsoleWnd.Call(); h != 0 {
		hasConsole = true
	}
	if !hasConsole {
		if !attach {
			return
		}
		if r, _, _ := procAttachConsole.Call(uintptr(attachParentProcess)); r == 0 {
			return
		}
		if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
			os.Stdout = f
		}
		if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
			os.Stderr = f
		}
	}
	// Use UTF-8 for both input and output so Chinese text is not mangled by
	// the legacy system code page (936 on Chinese Windows). This must happen
	// AFTER attaching, otherwise there is no console to configure.
	procSetConsoleCP.Call(uintptr(utf8CodePage))
	procSetConsoleOutCP.Call(uintptr(utf8CodePage))
}
