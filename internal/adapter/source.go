package adapter

import "strings"

// 登录来源的展示文案。界面在「已登录」徽章旁标注它，
// 让用户知道登录态失效时该去哪个端重新登录。
const (
	LoginViaWeb     = "Web"
	LoginViaDesktop = "桌面端"
	LoginViaBrowser = "浏览器"
	LoginViaToken   = "令牌"
)

// LoginSource 推断某产品当前凭据来自哪个端。
//
// 优先用适配器自己声明的来源（Auth.Extra["source"]），因为同一个产品
// 可能有多条取凭据的路（例如智谱：桌面端 → 本地令牌文件 → 浏览器 cookie）。
// 没有声明时按凭据类型推断：
//
//	CredCookie      → Web（内嵌浏览器登录后保存的 cookie）
//	CredSignToken   → Web（令牌由网页登录产生）
//	CredDesktopToken → 桌面端（读客户端本地会话）
func LoginSource(a Adapter, auth Auth) string {
	if auth.Extra != nil {
		switch strings.ToLower(strings.TrimSpace(auth.Extra["source"])) {
		case "desktop", "session":
			return LoginViaDesktop
		case "browser", "web":
			return LoginViaBrowser
		case "website":
			return LoginViaWeb
		case "file", "token", "env":
			return LoginViaToken
		}
	}
	if a == nil {
		return ""
	}
	switch a.Kind() {
	case CredCookie:
		return LoginViaWeb
	case CredSignToken:
		return LoginViaWeb
	case CredDesktopToken:
		return LoginViaDesktop
	}
	return ""
}
