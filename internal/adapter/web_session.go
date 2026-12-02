package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"auto-checkin/internal/datadir"
)

// ErrNoCredential 表示某个凭据来源没有登录态。MultiProvider 收到它时会继续
// 尝试下一种来源（例如 WorkBuddy：网页会话没有时再读桌面客户端）。
var ErrNoCredential = errors.New("未找到可用登录态")

// WebSessionValidator 是适配器的可选能力：校验一份 web 会话是否真的登录成功。
//
// 为什么需要它：多数站点的登录页一加载就会写入一堆跟踪 cookie（负载均衡、
// 语言偏好、风控指纹等），但完全没有认证 token。只按「有没有 cookie」判断，
// 会把「用户还没输入手机号」当成登录完成——界面显示「已登录」，签到还会
// 因为 401 响应不是网络错误而假报成功。
//
// 实现了本接口的适配器，在保存会话前会先真正验证一次；验证不通过就不保存，
// 登录窗口继续等待。
type WebSessionValidator interface {
	// WebSessionSite 返回该适配器对应的 web 登录站点标识（与 WEB_SITES 的 key 一致）。
	WebSessionSite() string
	ValidateSession(ctx context.Context, cookie string) error
}

// FindSessionValidator 按站点标识找到支持会话校验的适配器。
func FindSessionValidator(site string) WebSessionValidator {
	if strings.TrimSpace(site) == "" {
		return nil
	}
	for _, a := range All() {
		v, ok := a.(WebSessionValidator)
		if !ok {
			continue
		}
		if v.WebSessionSite() == site {
			return v
		}
	}
	return nil
}

// FullWebSessionValidator 直接校验「待保存的会话对象」，而不是从磁盘读。
//
// 为什么需要它：MiniMax Code 的登录态在 localStorage 而非 cookie。落盘前的
// 校验如果沿用 WebSessionValidator（只接收 cookie 字符串、内部从磁盘再读一次），
// 首次登录时磁盘还没有会话文件，校验必然失败，doWebSessionSave 就永远返回
// needLogin、会话永远保存不下来——界面会一直显示「需要登录」。
//
// 实现了本接口的适配器，保存前会用它校验内存中待落盘的会话；每小时巡检仍可
// 复用它校验磁盘读出的会话，行为保持一致。
type FullWebSessionValidator interface {
	WebSessionSite() string
	ValidateWebSession(ctx context.Context, sess WebSession) error
}

// FindFullSessionValidator 按站点标识找到支持完整会话校验的适配器。
func FindFullSessionValidator(site string) FullWebSessionValidator {
	if strings.TrimSpace(site) == "" {
		return nil
	}
	for _, a := range All() {
		v, ok := a.(FullWebSessionValidator)
		if !ok {
			continue
		}
		if v.WebSessionSite() == site {
			return v
		}
	}
	return nil
}

// WebSession 是通用 web 登录会话：保存某个站点内嵌登录后的 cookie。
// 供所有「手机号+验证码登录」的 web 平台共用，避免每个站点写一套存取。
type WebSession struct {
	Site            string            `json:"site"`
	Cookie          string            `json:"cookie,omitempty"`
	CookiesByDomain map[string]string `json:"cookiesByDomain,omitempty"`
	UA              string            `json:"ua,omitempty"`
	// LocalStorage 保存那些登录态不在 Cookie 而在 localStorage 的站点（如 MiniMax Code：
	// _token + user_detail_agent）。键为 localStorage 的 key，值为其字符串内容。
	LocalStorage map[string]string `json:"localStorage,omitempty"`
}

// webSessionPath 返回某站点的会话文件路径。
func webSessionPath(site string) string {
	safe := strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_").Replace(site)
	return datadir.Path("web_" + safe + ".json")
}

// SaveWebSession 保存内嵌登录得到的会话（cookie 或 localStorage）。
func SaveWebSession(s WebSession) error {
	if strings.TrimSpace(s.Cookie) == "" && len(s.LocalStorage) == 0 {
		return errors.New("cookie 和 localStorage 均为空")
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(webSessionPath(s.Site), data, 0600)
}

// LoadWebSession 读取某站点的 web 会话。
func LoadWebSession(site string) (WebSession, error) {
	var s WebSession
	data, err := os.ReadFile(webSessionPath(site))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return s, err
	}
	if strings.TrimSpace(s.Cookie) == "" && len(s.LocalStorage) == 0 {
		return s, fmt.Errorf("站点 %s 未保存登录态", site)
	}
	return s, nil
}

// HasWebSession 判断某站点是否已保存登录态。
func HasWebSession(site string) bool {
	_, err := LoadWebSession(site)
	return err == nil
}

// CookieForHost 返回发往 host 时应使用的 Cookie 头。
// 优先取该域的精确 cookie；否则把所有域的 cookie 拼起来（各站服务端只认自己域的）。
func (s WebSession) CookieForHost(host string) string {
	if len(s.CookiesByDomain) > 0 {
		if c := s.CookiesByDomain[host]; c != "" {
			return c
		}
		parts := make([]string, 0, len(s.CookiesByDomain))
		for _, c := range s.CookiesByDomain {
			if c != "" {
				parts = append(parts, c)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "; ")
		}
	}
	return s.Cookie
}

// SessionHealth 是一个 web 站点的会话健康状态，供界面在会话失效时提醒重登。
type SessionHealth struct {
	Site    string `json:"site"`    // 站点标识（与 WEB_SITES key 一致）
	Product string `json:"product"` // 展示名（如「华为码道」）
	State   string `json:"state"`   // valid / expired / absent / unknown
	Message string `json:"message"` // 面向用户的简短说明
}

// CheckAllWebSessions 巡检所有支持会话校验的 web 站点。
//
// 为什么不只靠「cookie 文件存在」判断：华为等站点的登录态会在数小时内过期，
// 但 cookie 文件仍在。巡检时用站点的 ValidateSession 真正请求一次服务端，
// 才能在下次定时签到之前发现失效并提醒用户重新登录。
func CheckAllWebSessions(ctx context.Context) []SessionHealth {
	out := make([]SessionHealth, 0)
	for _, a := range All() {
		v, ok := a.(WebSessionValidator)
		if !ok {
			continue
		}
		site := v.WebSessionSite()
		row := SessionHealth{Site: site, Product: a.Name(), State: "absent"}
		sess, err := LoadWebSession(site)
		if err != nil {
			row.Message = "未登录（无会话）"
			out = append(out, row)
			continue
		}
		// 优先用完整会话校验（MiniMax 登录态在 localStorage，不在 cookie）；
		// 其余站点沿用 cookie 校验，ValidateSession 内部会挑自己需要的域/cftk。
		var verr error
		if fv := FindFullSessionValidator(site); fv != nil {
			verr = fv.ValidateWebSession(ctx, sess)
		} else {
			verr = v.ValidateSession(ctx, sess.Cookie)
		}
		switch {
		case verr == nil:
			row.State = "valid"
			row.Message = "登录态正常"
		case strings.Contains(verr.Error(), "尚未登录") || strings.Contains(verr.Error(), "会话无效") ||
			strings.Contains(verr.Error(), "登录态"):
			row.State = "expired"
			row.Message = "登录已过期，请重新登录"
		default:
			// 网络错误等无法确认，不报过期（避免误报）。
			row.State = "unknown"
			row.Message = "会话检查失败：" + verr.Error()
		}
		out = append(out, row)
	}
	return out
}
