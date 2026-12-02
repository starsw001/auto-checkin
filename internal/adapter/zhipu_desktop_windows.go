//go:build windows

package adapter

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"auto-checkin/internal/crypto"
	"auto-checkin/internal/jwt"
)

// zhipuDesktopRoots returns the candidate Electron user-data directories of
// the 智谱清言 desktop client.
//
// The desktop client stores its session in a Chromium profile whose cookies
// are encrypted with the ordinary DPAPI-wrapped AES key (unlike Chrome 127+
// which uses app-bound encryption), so the session can be read locally -
// exactly like the WorkBuddy and Qoder desktop clients.
func zhipuDesktopRoots() []string {
	var roots []string
	seen := map[string]bool{}
	add := func(dir string) {
		if dir == "" || seen[dir] {
			return
		}
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			seen[dir] = true
			roots = append(roots, dir)
		}
	}
	patterns := []string{
		"com.zhipuai.*",
		"*zhipuai*",
		"*qingyan*",
		"*chatglm*",
		"*Zhipu*",
	}
	for _, base := range []string{os.Getenv("APPDATA"), os.Getenv("LOCALAPPDATA")} {
		if base == "" {
			continue
		}
		for _, pattern := range patterns {
			matches, _ := filepath.Glob(filepath.Join(base, pattern))
			for _, m := range matches {
				add(m)
				add(filepath.Join(m, "User Data"))
			}
		}
	}
	// Also accept an explicit override.
	if env := os.Getenv("ZHIPU_APP_DIR"); env != "" {
		add(env)
		add(filepath.Join(env, "User Data"))
	}
	return roots
}

// zhipuDesktopSession holds the session cookies read from the desktop client.
type zhipuDesktopSession struct {
	Token        string
	RefreshToken string
	UserID       string
	Expires      string
	Root         string
}

// resolveZhipuDesktopToken reads the ChatGLM session from the desktop client's
// cookie store. It performs no network access.
//
// The client keeps its cookie database locked while running, so the caller can
// ask for the client to be closed first (and relaunched afterwards).
func resolveZhipuDesktopToken() (zhipuDesktopSession, error) {
	return readZhipuDesktopSession(false)
}

// readZhipuDesktopSession reads the session, optionally closing the running
// client first to release its lock on the cookie database.
func readZhipuDesktopSession(closeClient bool) (zhipuDesktopSession, error) {
	roots := zhipuDesktopRoots()
	if len(roots) == 0 {
		return zhipuDesktopSession{}, fmt.Errorf("未找到智谱清言桌面端登录态（请先安装并登录智谱清言桌面端）")
	}
	var lastErr error
	closedClient := false
	for attempt := 0; attempt < 2; attempt++ {
		for _, root := range roots {
			for _, profile := range []string{"", "Default"} {
				cookies, err := crypto.ProfileCookies(root, profile, "chatglm.cn")
				if err != nil {
					lastErr = err
					continue
				}
				token := cookies["chatglm_token"]
				if token == "" {
					continue
				}
				sess := zhipuDesktopSession{
					Token:        token,
					RefreshToken: cookies["chatglm_refresh_token"],
					UserID:       cookies["chatglm_user_id"],
					Expires:      cookies["chatglm_token_expires"],
					Root:         root,
				}
				// 为读取而退出过客户端的话，读完把它启动回来（用户不该被踢出客户端）。
				if closedClient {
					_ = OpenZhipuDesktop()
				}
				return sess, nil
			}
		}
		// The client holds its cookie store exclusively while running.
		if attempt == 0 && closeClient && ZhipuDesktopRunning() {
			if _, err := CloseZhipuDesktop(); err != nil {
				return zhipuDesktopSession{}, err
			}
			closedClient = true
			waitZhipuDesktopExit(10 * time.Second)
			time.Sleep(800 * time.Millisecond)
			continue
		}
		break
	}
	if closedClient {
		_ = OpenZhipuDesktop()
	}
	if lastErr != nil {
		if ZhipuDesktopRunning() {
			return zhipuDesktopSession{}, fmt.Errorf("智谱桌面端正在运行并锁定登录态：%w", lastErr)
		}
		return zhipuDesktopSession{}, fmt.Errorf("读取智谱桌面端登录态失败: %w", lastErr)
	}
	return zhipuDesktopSession{}, fmt.Errorf("智谱桌面端已安装但未登录（未找到 chatglm_token）")
}

// ZhipuDesktopSessionInfo returns the desktop client session token and the
// account information behind it. When closeClient is true the running client
// is closed (and relaunched afterwards) so its cookie store can be read.
func ZhipuDesktopSessionInfo(closeClient bool) (string, AccountInfo, error) {
	sess, err := readZhipuDesktopSession(closeClient)
	if err != nil {
		return "", AccountInfo{}, err
	}
	token := trimBearer(sess.Token)
	return token, zhipuDesktopAccount(sess), nil
}

// zhipuDesktopAccount builds the display info from a desktop session.
func zhipuDesktopAccount(sess zhipuDesktopSession) AccountInfo {
	acct := AccountInfo{LoggedIn: true, UID: sess.UserID}
	if claims, err := jwt.Decode(sess.Token); err == nil {
		// The ChatGLM access token carries the nickname in "sub" and the
		// account id in "uid".
		acct.Name = jwt.String(claims, "nickname", "name", "username", "sub")
		acct.Phone = jwt.String(claims, "phone", "phone_number", "mobile")
		acct.Email = jwt.String(claims, "email")
		if uid := jwt.String(claims, "uid", "user_id"); uid != "" {
			acct.UID = uid
		}
		if dev := jwt.String(claims, "device_id"); dev != "" {
			acct.Note = "设备 " + dev
		}
		if exp, ok := jwt.Int64(claims, "exp"); ok {
			acct.ExpireAt = time.Unix(exp, 0)
		}
	}
	if acct.Name == "" {
		acct.Name = acct.UID
	}
	if acct.Note == "" {
		acct.Note = "智谱桌面端登录态"
	}
	return acct
}

// trimBearer removes a leading "Bearer " prefix.
func trimBearer(s string) string {
	return strings.TrimPrefix(strings.TrimSpace(s), "Bearer ")
}
