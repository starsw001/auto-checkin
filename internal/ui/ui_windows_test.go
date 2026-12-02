//go:build windows

package ui

import (
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// childWindow returns the child control of the main window with the given
// control id (0 matches the detail panel, which is created without an id).
func childWindow(t *testing.T, id int) (windows.Handle, string, string) {
	t.Helper()
	mu.Lock()
	w := instance
	mu.Unlock()
	if w == nil || w.hwnd == 0 {
		t.Fatal("窗口未创建")
	}
	var found windows.Handle
	var foundClass, foundText string
	cb := windows.NewCallback(func(h uintptr, l uintptr) uintptr {
		// The control id lives in GWL_ID (GetDlgCtrlID only works for
		// dialog children).
		gwlIDraw, _, _ := procGetWindowLong.Call(h, uintptr(0xFFFFFFF4)) // GWL_ID = -12
		cid := int(int32(gwlIDraw))
		cls := windowClass(h)
		txt := windowText(h)
		if cid == id || (id == 0 && cls == "Static") {
			found = windows.Handle(h)
			foundClass = cls
			foundText = txt
		}
		return 1
	})
	procEnumChild.Call(uintptr(w.hwnd), cb, 0)
	if found == 0 {
		t.Fatalf("未找到 id=%d 的子控件", id)
	}
	return found, foundClass, foundText
}

// windowText 读取 Win32 窗口标题文本供测试断言。
func windowText(h uintptr) string {
	buf := make([]uint16, 4096)
	n, _, _ := procGetWindowText.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// windowClass 读取 Win32 窗口类名供测试断言。
func windowClass(h uintptr) string {
	buf := make([]uint16, 256)
	n, _, _ := procGetWindowClassName.Call(h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if n == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// TestLeftButtonsSwitchPanel verifies that the product buttons on the left
// are real buttons (BUTTON class) and that clicking them switches the detail
// panel on the right.
func TestLeftButtonsSwitchPanel(t *testing.T) {
	items := []Item{
		{Name: "产品A", Detail: "详情-A"},
		{Name: "产品B", Detail: "详情-B"},
		{Name: "产品C", Detail: "详情-C"},
	}
	selCh := make(chan string, 8)
	Show(items, Actions{
		OnSelect: func(p string) string {
			selCh <- p
			return "已切换到 " + p
		},
	})

	// The three product buttons must exist and be real BUTTON controls.
	for i := range items {
		h, cls, txt := childWindow(t, idSelect+i)
		if cls != "Button" {
			t.Fatalf("左侧第 %d 项控件类型是 %q，应为 Button（STATIC 不会派发点击）", i, cls)
		}
		if !strings.Contains(txt, items[i].Name) {
			t.Fatalf("左侧第 %d 项文本 = %q，应包含 %q", i, txt, items[i].Name)
		}
		_ = h
	}

	// The detail panel must show the first product.
	_, _, detail := childWindow(t, 0)
	if !strings.Contains(detail, "详情-A") {
		t.Fatalf("初始详情面板 = %q，应包含 详情-A", detail)
	}

	// Click the second product button.
	h, _, _ := childWindow(t, idSelect+1)
	// The button style must carry BS_NOTIFY and must NOT be a default
	// push button: BS_DEFPUSHBUTTON swallows clicks outside of a dialog.
	styleRaw, _, _ := procGetWindowLong.Call(uintptr(h), uintptr(0xFFFFFFF0)) // GWL_STYLE
	style := uint32(styleRaw)
	const (
		bsNotify         = 0x00000020
		bsDefaultPushBtn = 0x00000001
	)
	if style&bsNotify == 0 {
		t.Fatalf("按钮样式 %#x 缺少 BS_NOTIFY，点击不会派发 BN_CLICKED", style)
	}
	if style&bsDefaultPushBtn != 0 {
		t.Fatalf("按钮样式 %#x 含 BS_DEFPUSHBUTTON，非对话框窗口里会吞掉点击", style)
	}

	// BM_CLICK is what a real mouse click ends up doing.
	procSendMessage.Call(uintptr(h), 0x00F5 /*BM_CLICK*/, 0, 0)

	select {
	case got := <-selCh:
		if got != "产品B" {
			t.Fatalf("点击后 OnSelect 收到 %q，应为 产品B", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("点击左侧按钮后 OnSelect 没有被调用")
	}
	_, _, detail = childWindow(t, 0)
	if !strings.Contains(detail, "已切换到 产品B") {
		t.Fatalf("点击后详情面板 = %q，应包含 已切换到 产品B", detail)
	}
}

// TestWindowIsResizable verifies that the window can be resized freely and
// that the child controls follow the new size.
func TestWindowIsResizable(t *testing.T) {
	Show([]Item{{Name: "产品A", Detail: "详情-A"}}, Actions{})

	mu.Lock()
	w := instance
	mu.Unlock()
	if w == nil || w.hwnd == 0 {
		t.Fatal("窗口未创建")
	}

	// The window style must contain WS_THICKFRAME so the user can drag it.
	style, _, _ := procGetWindowLong.Call(uintptr(w.hwnd), uintptr(0xFFFFFFF0) /*GWL_STYLE*/)
	const wsThickFrame = 0x00040000
	if style&wsThickFrame == 0 {
		t.Fatalf("窗口样式 %#x 不含 WS_THICKFRAME，无法自由缩放", style)
	}

	// Resize and check that the detail panel followed.
	before := childRect(t, 0)
	procSetWindowPos.Call(uintptr(w.hwnd), 0, 0, 0, 980, 700, 0x0004 /*SWP_NOZORDER*/)
	after := childRect(t, 0)
	if after.width <= before.width || after.height <= before.height {
		t.Fatalf("缩放后详情面板未跟随：before=%+v after=%+v", before, after)
	}
	t.Logf("详情面板随窗口缩放：%dx%d -> %dx%d", before.width, before.height, after.width, after.height)
}

type winRect struct{ width, height int }

// childRect 读取子窗口的屏幕矩形供布局测试断言。
func childRect(t *testing.T, id int) winRect {
	t.Helper()
	h, _, _ := childWindow(t, id)
	var r rect
	procGetWindowRect.Call(uintptr(h), uintptr(unsafe.Pointer(&r)))
	return winRect{width: int(r.Right - r.Left), height: int(r.Bottom - r.Top)}
}
