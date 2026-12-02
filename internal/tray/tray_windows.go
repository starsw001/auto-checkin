//go:build windows

package tray

import (
	"syscall"
	"unsafe"
)

// showMessageBox displays a modal dialog (always-on-top) with the given text.
func showMessageBox(title, text string) {
	user32 := syscall.NewLazyDLL("user32.dll")
	proc := user32.NewProc("MessageBoxW")
	titlePtr, _ := syscall.UTF16PtrFromString(title)
	textPtr, _ := syscall.UTF16PtrFromString(text)
	// MB_OK (0) | MB_TOPMOST (0x00040000)
	_, _, _ = proc.Call(0, uintptr(unsafe.Pointer(textPtr)), uintptr(unsafe.Pointer(titlePtr)), 0x00040000)
}

// notifyIconData matches the Windows NOTIFYICONDATAW (Vista+) layout.
type notifyIconData struct {
	cbSize            uint32
	hWnd              syscall.Handle
	uID               uint32
	uFlags            uint32
	uCallbackMessage  uint32
	hIcon             syscall.Handle
	szTip             [128]uint16
	dwState           uint32
	dwStateMask       uint32
	szInfo            [256]uint16
	uTimeoutOrVersion uint32
	szInfoTitle       [64]uint16
	dwInfoFlags       uint32
	guidItem          [16]byte
	hBalloonIcon      syscall.Handle
}

var (
	user32DLL           = syscall.NewLazyDLL("user32.dll")
	shell32DLL          = syscall.NewLazyDLL("shell32.dll")
	findWindowProc      = user32DLL.NewProc("FindWindowW")
	shellNotifyIconProc = shell32DLL.NewProc("Shell_NotifyIconW")
)

// notifyBalloon shows a native balloon tip by reusing the systray icon's window
// (class "SystrayClass"), so no second tray icon is created. The systray library
// (v1.2.2) does not expose a balloon API, so we call Shell_NotifyIconW directly.
func notifyBalloon(title, body string) {
	hwnd, _, _ := findWindowProc.Call(0, uintptr(unsafe.Pointer(classNamePtr())))
	if hwnd == 0 {
		// Fall back to a modal box if the tray window isn't available yet.
		showMessageBox(title, body)
		return
	}
	nid := notifyIconData{
		cbSize:            uint32(unsafe.Sizeof(notifyIconData{})),
		hWnd:              syscall.Handle(hwnd),
		uID:               100,  // same ID systray registered its icon with
		uFlags:            0x10, // NIF_INFO
		uTimeoutOrVersion: 10000,
		dwInfoFlags:       0x1, // NIIF_INFO
	}
	copy(nid.szInfoTitle[:], mustUTF16(clip(title, 63)))
	copy(nid.szInfo[:], mustUTF16(clip(body, 255)))
	_, _, _ = shellNotifyIconProc.Call(0x1 /*NIM_MODIFY*/, uintptr(unsafe.Pointer(&nid)))
}

// classNamePtr 返回托盘窗口类名 SystrayClass 的 UTF-16 指针。
func classNamePtr() *uint16 {
	p, _ := syscall.UTF16PtrFromString("SystrayClass")
	return p
}

// mustUTF16 把字符串转换为以 NUL 结尾的 UTF-16 切片。
func mustUTF16(s string) []uint16 {
	p, _ := syscall.UTF16FromString(s)
	return p
}
