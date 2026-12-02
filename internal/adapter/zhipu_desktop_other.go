//go:build !windows

package adapter

import (
	"fmt"
	"strings"
)

// zhipuDesktopSession holds the session cookies read from the desktop client.
type zhipuDesktopSession struct {
	Token        string
	RefreshToken string
	UserID       string
	Expires      string
	Root         string
}

// resolveZhipuDesktopToken is only implemented on Windows (the desktop client
// stores its session in a Windows-specific cookie store).
func resolveZhipuDesktopToken() (zhipuDesktopSession, error) {
	return zhipuDesktopSession{}, fmt.Errorf("智谱桌面端登录态仅支持 Windows")
}

// zhipuDesktopAccount builds the display info from a desktop session.
func zhipuDesktopAccount(sess zhipuDesktopSession) AccountInfo {
	return AccountInfo{LoggedIn: true, UID: sess.UserID}
}

// ZhipuDesktopSessionInfo is only implemented on Windows.
func ZhipuDesktopSessionInfo(closeClient bool) (string, AccountInfo, error) {
	return "", AccountInfo{}, fmt.Errorf("智谱桌面端登录态仅支持 Windows")
}

// ZhipuDesktopRunning is only implemented on Windows.
func ZhipuDesktopRunning() bool { return false }

// CloseZhipuDesktop is only implemented on Windows.
func CloseZhipuDesktop() (int, error) { return 0, fmt.Errorf("仅支持 Windows") }

// OpenZhipuDesktop is only implemented on Windows.
func OpenZhipuDesktop() error { return fmt.Errorf("仅支持 Windows") }

// trimBearer removes a leading "Bearer " prefix.
func trimBearer(s string) string {
	return strings.TrimPrefix(strings.TrimSpace(s), "Bearer ")
}

// readZhipuDesktopSession 在非 Windows 平台不可用：智谱桌面端的会话保存在
// Windows 的 cookie 库里，macOS 上请使用扫码登录或手动配置令牌。
func readZhipuDesktopSession(closeClient bool) (zhipuDesktopSession, error) {
	return zhipuDesktopSession{}, fmt.Errorf("智谱桌面端会话读取仅支持 Windows；请改用扫码登录")
}
