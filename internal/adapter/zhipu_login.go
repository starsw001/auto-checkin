package adapter

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"auto-checkin/internal/cdp"
	"auto-checkin/internal/datadir"
)

// ZhipuLoginURL is the ChatGLM page opened for the QR-code login flow.
const ZhipuLoginURL = "https://chatglm.cn/main/alltoolsdetail?lang=zh"

// zhipuCookieName is the session cookie ChatGLM sets after a successful login.
const zhipuCookieName = "chatglm_token"

// zhipuTokenPaths lists the locations the ChatGLM token may live in, most
// preferred first.
func zhipuTokenPaths() []string {
	return []string{
		datadir.Path("chatglm_token.txt"),
		datadir.Path("token", "chatglm_token.txt"),
		filepath.Join(".token", "chatglm_token.txt"),
		"chatglm_token.txt",
	}
}

// SaveZhipuToken persists the ChatGLM bearer token for later daily use.
func SaveZhipuToken(token string) error {
	token = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(token), "Bearer "))
	if token == "" {
		return fmt.Errorf("空令牌")
	}
	path := zhipuTokenPaths()[0]
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(token), 0600)
}

// LoginZhipuSmart performs the 智谱清言 login flow with the best available
// method:
//
//  1. the desktop client's session (read locally, no network, no browser) -
//     the client is closed and relaunched because it keeps its cookie store
//     locked;
//  2. otherwise the web QR-code login: the browser is opened at the ChatGLM
//     login page and the session is picked up once the user scans the code.
//
// It returns the source that succeeded ("desktop" / "web") and the account
// information when it could be fetched.
func LoginZhipuSmart(ctx context.Context) (string, *MemberInfo, error) {
	if token, acct, err := ZhipuDesktopSessionInfo(true); err == nil && token != "" {
		info := &MemberInfo{
			Nickname: acct.Name,
			UID:      acct.UID,
			Phone:    acct.Phone,
			Email:    acct.Email,
			Avatar:   acct.Avatar,
		}
		if cached := CachedZhipuProfile(); cached != nil {
			if info.Nickname == "" {
				info.Nickname = cached.Nickname
			}
			if info.Balance == "" {
				info.Balance = cached.Balance
			}
		}
		return "desktop", info, nil
	}
	_, info, err := LoginZhipu(ctx)
	if err != nil {
		return "", nil, err
	}
	return "web", info, nil
}

// LoginZhipu opens the ChatGLM page in a dedicated browser instance and waits
// for the user to scan the QR code with WeChat. Once the browser has set the
// session cookie, the token is read through the DevTools Protocol (the browser
// itself decrypts it), stored on disk, and the account profile is fetched
// once so the user information can be displayed.
//
// This never requires the user to open developer tools or copy anything by
// hand, and it never needs administrator rights.
func LoginZhipu(ctx context.Context) (string, *MemberInfo, error) {
	profile := datadir.BrowserProfile()
	inst, err := cdp.Launch(profile, ZhipuLoginURL)
	if err != nil {
		return "", nil, fmt.Errorf("无法启动浏览器: %w", err)
	}
	defer inst.Close()

	if err := inst.WaitReady(60 * time.Second); err != nil {
		return "", nil, fmt.Errorf("浏览器调试端口未就绪: %w", err)
	}
	cookie, err := inst.WaitForCookie("chatglm.cn", zhipuCookieName, 5*time.Minute)
	if err != nil {
		return "", nil, fmt.Errorf("扫码登录未完成（未获取到 %s）: %w", zhipuCookieName, err)
	}
	if err := SaveZhipuToken(cookie.Value); err != nil {
		return "", nil, fmt.Errorf("保存令牌失败: %w", err)
	}
	// Keep the refresh token as well so the session can be renewed daily
	// without another login.
	refresh := ""
	if all, err := inst.Cookies(); err == nil {
		if c, ok := cdp.FindCookie(all, "chatglm.cn", "chatglm_refresh_token"); ok {
			refresh = c.Value
		}
	}
	_ = SaveZhipuSession(cookie.Value, refresh)
	// 登录成功后拉取一次用户信息（仅此一次请求，之后读本地缓存）。
	info, err := RefreshZhipuProfile(trimBearer(cookie.Value))
	if err != nil {
		// 用户信息拉取失败不影响登录本身，账号仍可显示 JWT 里的信息。
		return trimBearer(cookie.Value), nil, nil
	}
	return trimBearer(cookie.Value), info, nil
}
