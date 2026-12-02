//go:build windows

// Package ui implements the main application window: a product list on the
// left and the account information of the selected product on the right, plus
// the action buttons (check in now, refresh, open log).
//
// The window is freely resizable: every child control is repositioned when the
// user drags the window border (WM_SIZE).
package ui

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Item is one product shown in the left-hand list.
type Item struct {
	Name   string
	Detail string
	// ActionLabel, when set, shows an extra button next to the detail
	// (e.g. "扫码登录" for 智谱清言).
	ActionLabel string
}

// Actions are the callbacks invoked when the user clicks a button.
type Actions struct {
	OnCheckin func(product string)
	OnLogin   func(product string)
	OnRefresh func(product string)
	OnOpenLog func()
	// OnSelect is called when the user picks another product in the list; it
	// may return a refreshed detail text for that product.
	OnSelect func(product string) string
}

const (
	idCheckin = 1001
	idLogin   = 1002
	idRefresh = 1003
	idLog     = 1004
	idSelect  = 1100 // + index
)

// Window geometry (in client-area pixels).
const (
	margin    = 12
	listW     = 170
	listItemH = 40
	btnH      = 32
	maxItems  = 8
	// Minimum usable client area (the window grows back when dragged smaller).
	minClientW = 560
	minClientH = 360
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procRegisterClassEx    = user32.NewProc("RegisterClassExW")
	procCreateWindowEx     = user32.NewProc("CreateWindowExW")
	procDefWindowProc      = user32.NewProc("DefWindowProcW")
	procShowWindow         = user32.NewProc("ShowWindow")
	procUpdateWindow       = user32.NewProc("UpdateWindow")
	procGetMessage         = user32.NewProc("GetMessageW")
	procTranslateMessage   = user32.NewProc("TranslateMessage")
	procDispatchMessage    = user32.NewProc("DispatchMessageW")
	procPostQuitMessage    = user32.NewProc("PostQuitMessage")
	procSetWindowText      = user32.NewProc("SetWindowTextW")
	procSetForeground      = user32.NewProc("SetForegroundWindow")
	procGetStockObject     = gdi32.NewProc("GetStockObject")
	procGetModuleHandle    = kernel32.NewProc("GetModuleHandleW")
	procMessageBox         = user32.NewProc("MessageBoxW")
	procGetSystemMetrics   = user32.NewProc("GetSystemMetrics")
	procGetClientRect      = user32.NewProc("GetClientRect")
	procMoveWindow         = user32.NewProc("MoveWindow")
	procSetWindowPos       = user32.NewProc("SetWindowPos")
	procEnumChild          = user32.NewProc("EnumChildWindows")
	procGetWindowRect      = user32.NewProc("GetWindowRect")
	procGetDlgCtrlID       = user32.NewProc("GetDlgCtrlID")
	procGetWindowText      = user32.NewProc("GetWindowTextW")
	procGetWindowClassName = user32.NewProc("GetClassNameW")
	procGetWindowLong      = user32.NewProc("GetWindowLongW")
	procSendMessage        = user32.NewProc("SendMessageW")
	procPostMessage        = user32.NewProc("PostMessageW")
	procSetCursorPos       = user32.NewProc("SetCursorPos")
	procMouseEvent         = user32.NewProc("mouse_event")
	procSetForegroundWin   = user32.NewProc("SetForegroundWindow")
)

// wndClassEx mirrors the Win32 WNDCLASSEXW structure.
type wndClassEx struct {
	Size, Style                        uint32
	WndProc                            uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background windows.Handle
	MenuName, ClassName                *uint16
	IconSm                             windows.Handle
}

// register 向 Windows 注册窗口类，失败时返回错误。
func (w *wndClassEx) register() error {
	w.Size = uint32(unsafe.Sizeof(*w))
	if r, _, err := procRegisterClassEx.Call(uintptr(unsafe.Pointer(w))); r == 0 {
		return err
	}
	return nil
}

// message is the Win32 MSG structure.
type message struct {
	HWnd    windows.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type point struct{ X, Y int32 }

// rect is the Win32 RECT structure.
type rect struct{ Left, Top, Right, Bottom int32 }

var (
	mu       sync.Mutex
	instance *Window
	actions  Actions
)

// Window is the main application window.
type Window struct {
	hwnd       windows.Handle
	detail     windows.Handle
	listBtns   []windows.Handle
	items      []Item
	selected   int
	actionBtn  windows.Handle
	checkinBtn windows.Handle
	refreshBtn windows.Handle
	logBtn     windows.Handle
	ready      chan struct{}
}

// Show creates (or focuses) the main window with the given product list.
func Show(items []Item, act Actions) {
	mu.Lock()
	actions = act
	existing := instance
	mu.Unlock()

	if existing != nil {
		existing.setItems(items)
		existing.focus()
		return
	}
	w := &Window{ready: make(chan struct{}), items: items}
	mu.Lock()
	instance = w
	mu.Unlock()
	go w.run()
	<-w.ready
	w.setItems(items)
	w.focus()
}

// Update replaces the product list (details of the selected product included).
func Update(items []Item) {
	mu.Lock()
	w := instance
	mu.Unlock()
	if w != nil {
		w.setItems(items)
	}
}

// Selected returns the product currently shown in the right-hand panel.
func Selected() string {
	mu.Lock()
	defer mu.Unlock()
	if instance == nil {
		return ""
	}
	return instance.currentName()
}

// setItems updates the left list and the right detail panel.
func (w *Window) setItems(items []Item) {
	mu.Lock()
	w.items = items
	if w.selected >= len(items) {
		w.selected = 0
	}
	mu.Unlock()

	w.syncList()
	w.refreshDetail()
}

// syncList keeps the left-hand buttons in sync with the item list.
func (w *Window) syncList() {
	mu.Lock()
	items := append([]Item(nil), w.items...)
	selected := w.selected
	mu.Unlock()

	for i, btn := range w.listBtns {
		if i >= len(items) {
			procShowWindow.Call(uintptr(btn), 0) // hide
			continue
		}
		procShowWindow.Call(uintptr(btn), 5) // show
		marker := "   "
		if i == selected {
			marker = "▶ "
		}
		setText(btn, marker+items[i].Name)
	}
}

// refreshDetail writes the detail text of the selected product.
func (w *Window) refreshDetail() {
	mu.Lock()
	if w.selected >= len(w.items) {
		mu.Unlock()
		return
	}
	item := w.items[w.selected]
	mu.Unlock()

	setText(w.detail, item.Detail)

	// Show the per-product action button only when the product defines one.
	if w.actionBtn != 0 {
		if item.ActionLabel != "" {
			setText(w.actionBtn, item.ActionLabel)
			procShowWindow.Call(uintptr(w.actionBtn), 5)
		} else {
			procShowWindow.Call(uintptr(w.actionBtn), 0)
		}
	}
}

// setText 设置 Win32 窗口文本，自动把换行转换为 CRLF。
func setText(hwnd windows.Handle, s string) {
	if hwnd == 0 {
		return
	}
	buf, _ := windows.UTF16FromString(strings.ReplaceAll(s, "\n", "\r\n"))
	if len(buf) == 0 {
		return
	}
	procSetWindowText.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])))
}

// focus brings the window to the foreground.
func (w *Window) focus() {
	if w.hwnd == 0 {
		return
	}
	procShowWindow.Call(uintptr(w.hwnd), 5) // SW_SHOW
	procSetForeground.Call(uintptr(w.hwnd))
}

// clientSize returns the size of the window's client area.
func (w *Window) clientSize() (int, int) {
	var rc rect
	if r, _, _ := procGetClientRect.Call(uintptr(w.hwnd), uintptr(unsafe.Pointer(&rc))); r == 0 {
		return 0, 0
	}
	return int(rc.Right - rc.Left), int(rc.Bottom - rc.Top)
}

// handleResize re-lays out the window after a resize. If the window was
// dragged below the usable minimum it is grown back, which keeps the layout
// readable while still allowing free resizing in both directions.
func (w *Window) handleResize() {
	cw, ch := w.clientSize()
	if cw > 0 && (cw < minClientW || ch < minClientH) {
		procSetWindowPos.Call(uintptr(w.hwnd), 0, 0, 0,
			uintptr(minClientW+16), uintptr(minClientH+39),
			0x0002|0x0004|0x0010) // SWP_NOMOVE|SWP_NOZORDER|SWP_NOACTIVATE
		return
	}
	w.layout()
}

// layout recomputes the geometry of every child control. It is called on
// creation and whenever the window is resized, so the window can be freely
// stretched in both directions.
func (w *Window) layout() {
	cw, ch := w.clientSize()
	if cw <= 0 || ch <= 0 {
		return
	}
	// Bottom action row: 42px for the buttons + 12px margin.
	btnY := ch - btnH - margin
	if btnY < margin+40 {
		btnY = margin + 40
	}

	// Left column: fixed width, one button per product.
	for i, btn := range w.listBtns {
		y := margin + i*listItemH
		procMoveWindow.Call(uintptr(btn), margin, uintptr(y), uintptr(listW), uintptr(listItemH-4), 1)
	}

	// Right panel: fills the remaining width and height.
	px := margin*2 + listW
	panelW := cw - px - margin
	panelH := btnY - margin - 4
	if panelW < 80 {
		panelW = 80
	}
	if panelH < 60 {
		panelH = 60
	}
	procMoveWindow.Call(uintptr(w.detail), uintptr(px), uintptr(margin), uintptr(panelW), uintptr(panelH), 1)

	// Bottom buttons: the two left ones hug the panel, the two right ones
	// hug the window's right edge.
	procMoveWindow.Call(uintptr(w.checkinBtn), uintptr(px), uintptr(btnY), 104, uintptr(btnH), 1)
	procMoveWindow.Call(uintptr(w.actionBtn), uintptr(px+112), uintptr(btnY), 132, uintptr(btnH), 1)
	procMoveWindow.Call(uintptr(w.refreshBtn), uintptr(cw-margin-112-108), uintptr(btnY), 108, uintptr(btnH), 1)
	procMoveWindow.Call(uintptr(w.logBtn), uintptr(cw-margin-104), uintptr(btnY), 104, uintptr(btnH), 1)
}

// run 在锁定 OS 线程的上下文里创建窗口并进入消息循环。
func (w *Window) run() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInstance, _, _ := procGetModuleHandle.Call(0)
	className, _ := windows.UTF16PtrFromString("AICheckinMainWindow")

	wcex := &wndClassEx{
		Style:      0x0002 | 0x0001, // CS_HREDRAW | CS_VREDRAW
		WndProc:    windows.NewCallback(wndProc),
		Instance:   windows.Handle(hInstance),
		Background: windows.Handle(6), // COLOR_WINDOW + 1
		ClassName:  className,
	}
	if err := wcex.register(); err != nil {
		close(w.ready)
		return
	}

	screenW, _, _ := procGetSystemMetrics.Call(0)
	screenH, _, _ := procGetSystemMetrics.Call(1)
	const winW, winH = 760, 540
	x := int((int(screenW) - winW) / 2)
	y := int((int(screenH) - winH) / 3)

	title, _ := windows.UTF16PtrFromString("AI 签到")
	hwnd, _, _ := procCreateWindowEx.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		// WS_OVERLAPPEDWINDOW: resizable frame with min/max buttons.
		0x00CF0000,
		uintptr(x), uintptr(y), uintptr(winW), uintptr(winH),
		0, 0, hInstance, 0,
	)
	w.hwnd = windows.Handle(hwnd)
	if hwnd == 0 {
		close(w.ready)
		return
	}

	buttonClass, _ := windows.UTF16PtrFromString("BUTTON")
	staticClass, _ := windows.UTF16PtrFromString("STATIC")

	// ---- right panel: account information ---------------------------------
	detail, _, _ := procCreateWindowEx.Call(
		0,
		uintptr(unsafe.Pointer(staticClass)),
		uintptr(unsafe.Pointer(title)),
		0x50000000|0x00800000|0x00C00000, // WS_CHILD|WS_VISIBLE|WS_BORDER
		0, 0, 100, 100,
		hwnd, 0, hInstance, 0,
	)
	w.detail = windows.Handle(detail)

	// ---- buttons (BUTTON class - unlike STATIC they really send WM_COMMAND)
	mkButton := func(id uintptr, label string) windows.Handle {
		t, _ := windows.UTF16PtrFromString(label)
		h, _, _ := procCreateWindowEx.Call(
			0,
			uintptr(unsafe.Pointer(buttonClass)),
			uintptr(unsafe.Pointer(t)),
			// WS_CHILD|WS_VISIBLE|WS_TABSTOP|BS_PUSHBUTTON|BS_NOTIFY.
			//
			// Two details matter for the click to reach us:
			//   * BS_NOTIFY - otherwise the button never sends BN_CLICKED;
			//   * plain BS_PUSHBUTTON - BS_DEFPUSHBUTTON (the dialog default
			//     button) swallows the click outside of a dialog.
			0x50000000|0x00800000|0x00000020,
			0, 0, 100, uintptr(btnH),
			hwnd, id, hInstance, 0,
		)
		return windows.Handle(h)
	}

	w.checkinBtn = mkButton(idCheckin, "立即签到")
	w.actionBtn = mkButton(idLogin, "扫码登录")
	w.refreshBtn = mkButton(idRefresh, "刷新账号")
	w.logBtn = mkButton(idLog, "打开日志")

	// ---- left panel: product list -----------------------------------------
	for i := 0; i < maxItems; i++ {
		t, _ := windows.UTF16PtrFromString("")
		h, _, _ := procCreateWindowEx.Call(
			0,
			uintptr(unsafe.Pointer(buttonClass)),
			uintptr(unsafe.Pointer(t)),
			// WS_CHILD|WS_VISIBLE|WS_TABSTOP|BS_PUSHBUTTON|BS_NOTIFY.
			//
			// Two details matter for the click to reach us:
			//   * BS_NOTIFY - otherwise the button never sends BN_CLICKED;
			//   * plain BS_PUSHBUTTON - BS_DEFPUSHBUTTON (the dialog default
			//     button) swallows the click outside of a dialog.
			0x50000000|0x00800000|0x00000020,
			0, 0, uintptr(listW), uintptr(listItemH-4),
			hwnd, uintptr(idSelect+i), hInstance, 0,
		)
		w.listBtns = append(w.listBtns, windows.Handle(h))
		procShowWindow.Call(uintptr(h), 0) // hidden until we know the items
	}

	// Apply the default UI font (cosmetic; ignored if unavailable).
	if stock, _, _ := procGetStockObject.Call(17); stock != 0 { // DEFAULT_GUI_FONT
		procSendMessage.Call(uintptr(detail), 0x0030 /*WM_SETFONT*/, stock, 1)
	}

	procShowWindow.Call(hwnd, 5) // SW_SHOW
	procUpdateWindow.Call(hwnd)
	w.layout()
	close(w.ready)

	var msg message
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessage.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

// wndProc handles the window messages.
func wndProc(hwnd windows.Handle, msg uint32, wParam, lParam uintptr) uintptr {
	const (
		wmCommand   = 0x0111
		wmClose     = 0x0010
		wmDestroy   = 0x0002
		wmSize      = 0x0005
		wmGetMinMax = 0x0024
	)
	switch msg {
	case wmSize:
		mu.Lock()
		w := instance
		mu.Unlock()
		if w != nil {
			w.handleResize()
		}
		return 0
	case wmCommand:
		id := wParam & 0xFFFF
		mu.Lock()
		act := actions
		w := instance
		mu.Unlock()
		if w == nil {
			return 0
		}
		if id >= idSelect && id < idSelect+maxItems {
			idx := int(id - idSelect)
			mu.Lock()
			if idx < len(w.items) {
				w.selected = idx
			}
			mu.Unlock()
			w.syncList()
			w.refreshDetail()
			// Let the app refresh the detail for the newly selected product.
			if act.OnSelect != nil {
				if detail := act.OnSelect(w.currentName()); detail != "" {
					mu.Lock()
					if w.selected < len(w.items) {
						w.items[w.selected].Detail = detail
					}
					mu.Unlock()
					w.refreshDetail()
				}
			}
			return 0
		}
		switch id {
		case idCheckin:
			if act.OnCheckin != nil {
				go act.OnCheckin(w.currentName())
			}
		case idLogin:
			if act.OnLogin != nil {
				go act.OnLogin(w.currentName())
			}
		case idRefresh:
			if act.OnRefresh != nil {
				go act.OnRefresh(w.currentName())
			}
		case idLog:
			if act.OnOpenLog != nil {
				go act.OnOpenLog()
			}
		}
		return 0
	case wmClose:
		// Hide to the tray instead of exiting: the app keeps running in the
		// notification area and the user can bring the window back.
		procShowWindow.Call(uintptr(hwnd), 0) // SW_HIDE
		return 0
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	default:
		r, _, _ := procDefWindowProc.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
		return r
	}
}

// currentName returns the selected product name.
func (w *Window) currentName() string {
	mu.Lock()
	defer mu.Unlock()
	if w.selected >= len(w.items) {
		return ""
	}
	return w.items[w.selected].Name
}

// MessageBox shows a simple informational / error dialog.
func MessageBox(title, text string, isError ...bool) {
	t, _ := windows.UTF16PtrFromString(title)
	m, _ := windows.UTF16PtrFromString(text)
	flags := uintptr(0x00040000) // MB_TOPMOST
	if len(isError) > 0 && isError[0] {
		flags |= 0x10 // MB_ICONERROR
	} else {
		flags |= 0x40 // MB_ICONINFORMATION
	}
	procMessageBox.Call(0, uintptr(unsafe.Pointer(m)), uintptr(unsafe.Pointer(t)), flags)
}

// Errorf is a small helper for reporting errors to the user.
func Errorf(format string, a ...any) {
	MessageBox("AI 签到", fmt.Sprintf(format, a...), true)
}
