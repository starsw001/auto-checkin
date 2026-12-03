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

// Qoder Web（qoder.cn）账户积分查询。
//
// 与桌面端 openapi.qoder.com.cn 的 dt- token 不同，web 用量页用的是
// qoder.cn 同源 cookie session + CSRF。桌面 token 无法直接调 web 接口，
// 所以由 Electron 内嵌登录页让用户自己输入手机号+验证码，登录成功后
// 把 cookie 与 csrf 存到本文件，这里读取后调用：
//
//	GET /api/v2/me/usages/big_model_credits  -> quota_summary（剩余/总额）
//	GET /api/v1/me/userplan                  -> 套餐名
//
// 响应 quota_summary 字段：used_value / limit_value / remaining_value /
// usage_percentage / unit。截图"个人资源包 12/500（已使用3%）剩余488"
// 即 used=12、limit=500、remaining=488。

const (
	qoderWebCookieFile = "qoder_web_session.json"
	qoderWebUserFile   = "qoder_web_user.json"
)

// QoderWebSession 是 Electron 登录后保存的 web 会话。
// Cookie 是拼好的完整请求头（兼容旧格式）；CookiesByDomain 按域分别保存，
// 便于对 qoder.cn / qoder.com.cn 分别发起请求（cookie 是域绑定的）。
type QoderWebSession struct {
	Cookie          string            `json:"cookie,omitempty"`
	CSRF            string            `json:"csrf,omitempty"`
	CookiesByDomain map[string]string `json:"cookiesByDomain,omitempty"`
}

// QoderWebCredits 是 web 接口解析出的积分快照。
type QoderWebCredits struct {
	Total     string  `json:"total"` // 剩余积分（账户可用余额）
	Limit     string  `json:"limit"` // 总额度
	Used      string  `json:"used"`  // 已用
	Plan      string  `json:"plan"`  // 套餐名
	UserID    string  `json:"userId,omitempty"`
	Remaining float64 `json:"remaining"`
}

// QoderWebUser 是 Qoder 网页端 /api/v1/me 返回的账户信息，登录后落盘缓存，
// 供应用状态面板在离线时也能展示账号名与头像。
type QoderWebUser struct {
	ID       string `json:"id,omitempty"`
	Username string `json:"username,omitempty"`
	Name     string `json:"name,omitempty"`
	Email    string `json:"email,omitempty"`
	Avatar   string `json:"avatar,omitempty"`
}

// qoderWebSessionPath 返回会话文件绝对路径。
func qoderWebSessionPath() string {
	return datadir.Path(qoderWebCookieFile)
}

// SaveQoderWebSession 保存 Electron 登录得到的 cookie 会话。
func SaveQoderWebSession(sess QoderWebSession) error {
	if strings.TrimSpace(sess.Cookie) == "" {
		return errors.New("cookie 为空")
	}
	data, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(qoderWebSessionPath(), data, 0600)
}

// LoadQoderWebSession 读取已保存的 web 会话。
func LoadQoderWebSession() (QoderWebSession, error) {
	var sess QoderWebSession
	data, err := os.ReadFile(qoderWebSessionPath())
	if err != nil {
		return sess, err
	}
	if err := json.Unmarshal(data, &sess); err != nil {
		return sess, err
	}
	if strings.TrimSpace(sess.Cookie) == "" {
		return sess, errors.New("未保存 Qoder Web 登录态")
	}
	return sess, nil
}

// HasQoderWebSession 判断是否已保存 web 登录态。
func HasQoderWebSession() bool {
	_, err := LoadQoderWebSession()
	return err == nil
}

// qoderWebUserPath 返回账户信息缓存路径。
func qoderWebUserPath() string { return datadir.Path(qoderWebUserFile) }

// SaveQoderWebUser 缓存网页登录账户信息。
func SaveQoderWebUser(u QoderWebUser) error {
	if u.ID == "" && u.Name == "" && u.Username == "" {
		return errors.New("账户信息为空")
	}
	data, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(qoderWebUserPath(), data, 0600)
}

// LoadQoderWebUser 读取已缓存的网页登录账户信息。
func LoadQoderWebUser() (QoderWebUser, error) {
	var u QoderWebUser
	data, err := os.ReadFile(qoderWebUserPath())
	if err != nil {
		return u, err
	}
	if err := json.Unmarshal(data, &u); err != nil {
		return u, err
	}
	if u.ID == "" && u.Name == "" && u.Username == "" {
		return u, errors.New("未保存 Qoder 账户信息")
	}
	return u, nil
}

// qoderWebHeaders 构造 web 接口请求头（同源 cookie + CSRF）。
// host 决定用哪个域的 cookie；没有分域数据时退回通用 Cookie 头。
func qoderWebHeaders(sess QoderWebSession, host string) map[string]string {
	cookie := sess.Cookie
	if len(sess.CookiesByDomain) > 0 {
		if c := sess.CookiesByDomain[host]; c != "" {
			cookie = c
		} else {
			// 拼所有域，服务端只认自己域的 cookie，多带无妨。
			var all []string
			for _, c := range sess.CookiesByDomain {
				if c != "" {
					all = append(all, c)
				}
			}
			if len(all) > 0 {
				cookie = strings.Join(all, "; ")
			}
		}
	}
	return map[string]string{
		"Accept":           "application/json",
		"Content-Type":     "application/json",
		"Cookie":           cookie,
		"X-CSRF-TOKEN":     sess.CSRF,
		"x-requested-with": "XMLHttpRequest",
		"User-Agent":       "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/120.0 Safari/537.36",
		"Origin":           "https://" + host,
		"Referer":          "https://" + host + "/account/usage",
	}
}

// QueryQoderWebCredits 用已保存的 web 会话查询账户积分。
// 登录态可能落在 qoder.cn 或 qoder.com.cn，逐个域尝试，取成功的那个。
func QueryQoderWebCredits(ctx context.Context) (QoderWebCredits, error) {
	sess, err := LoadQoderWebSession()
	if err != nil {
		return QoderWebCredits{}, err
	}

	var lastErr error
	for _, host := range []string{"qoder.cn", "qoder.com.cn"} {
		out, e := queryQoderCreditsFromHost(ctx, sess, host)
		if e == nil {
			return out, nil
		}
		lastErr = e
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("未知错误")
	}
	return QoderWebCredits{}, lastErr
}

// queryQoderCreditsFromHost 从指定域查询积分。
func queryQoderCreditsFromHost(ctx context.Context, sess QoderWebSession, host string) (QoderWebCredits, error) {
	var out QoderWebCredits
	headers := qoderWebHeaders(sess, host)
	base := "https://" + host

	// 1) 个人积分额度（quota_summary）
	_, body, err := DoRequest(ctx, "GET", base+"/api/v2/me/usages/big_model_credits", headers, nil, 2)
	if err != nil {
		return out, fmt.Errorf("查询积分失败: %w", err)
	}
	var usage map[string]any
	if err := json.Unmarshal(body, &usage); err != nil {
		return out, fmt.Errorf("解析积分响应失败: %w", err)
	}
	if code, _ := usage["errorCode"].(string); code != "" {
		return out, fmt.Errorf("web 登录态失效（%s），请重新登录: %s", code, strOf(usage["errorMessage"]))
	}
	// 2026-12 起站点把 quota_summary 移进了 total_quota / plan_quota 等子对象；
	// 旧版本直接挂在根上，两种结构都要兼容。
	out.UserID = strOf(usage["user_id"])
	summary := qoderQuotaSummary(usage)
	if m, ok := summary.(map[string]any); ok {
		out.Remaining = numOf(m["remaining_value"])
		out.Total = creditStr(m["remaining_value"])
		out.Limit = creditStr(m["limit_value"])
		out.Used = creditStr(m["used_value"])
	} else {
		// 兼容旧结构：data 直接是 quota 对象。
		if r := Dig(usage, "remaining_value"); r != nil {
			out.Remaining = numOf(r)
			out.Total = creditStr(r)
			out.Limit = creditStr(Dig(usage, "limit_value"))
			out.Used = creditStr(Dig(usage, "used_value"))
		}
	}
	if out.Total == "" {
		return out, fmt.Errorf("积分响应无 quota_summary（可能登录态失效或字段变化）")
	}

	// 2) 套餐名（失败不影响积分主值）。
	_, pbody, perr := DoRequest(ctx, "GET", base+"/api/v1/me/userplan", headers, nil, 2)
	if perr == nil {
		var plan map[string]any
		if json.Unmarshal(pbody, &plan) == nil {
			for _, k := range []string{"display_name", "displayName", "plan_name", "plan_tier_name", "name", "tier"} {
				if v := strOf(Dig(plan, k)); v != "" {
					out.Plan = qoderPlanLabel(v)
					break
				}
			}
		}
	}

	return out, nil
}

// qoderPlanLabel 把站点返回的套餐枚举转成界面可读文案，未知枚举保持原值。
func qoderPlanLabel(v string) string {
	switch strings.ToUpper(strings.TrimSpace(v)) {
	case "PLAN_TIER_FREE":
		return "免费版"
	case "PLAN_TIER_PRO":
		return "专业版"
	case "PLAN_TIER_TEAM":
		return "团队版"
	}
	return v
}

// qoderQuotaSummary 兼容新旧两种积分响应：
// 新结构把额度放在 total_quota / plan_quota 等子对象的 quota_summary 里。
func qoderQuotaSummary(root map[string]any) any {
	for _, key := range []string{
		"total_quota", "plan_quota", "resource_package_quota", "dedicated_resource_package_quota",
	} {
		if s := Dig(Dig(root, key), "quota_summary"); s != nil {
			return s
		}
	}
	return Dig(root, "quota_summary")
}

// QueryQoderWebUser 读取 Qoder 网页端账户信息，用于状态面板的账号/头像展示。
func QueryQoderWebUser(ctx context.Context) (QoderWebUser, error) {
	sess, err := LoadQoderWebSession()
	if err != nil {
		return QoderWebUser{}, err
	}
	var lastErr error
	for _, host := range []string{"qoder.cn", "qoder.com.cn"} {
		_, body, e := DoRequest(ctx, "GET", "https://"+host+"/api/v1/me", qoderWebHeaders(sess, host), nil, 2)
		if e != nil {
			lastErr = e
			continue
		}
		var resp map[string]any
		if err := json.Unmarshal(body, &resp); err != nil {
			lastErr = fmt.Errorf("解析账户信息失败: %w", err)
			continue
		}
		if code := strOf(Dig(resp, "errorCode")); code != "" {
			lastErr = fmt.Errorf("web 登录态失效（%s）", code)
			continue
		}
		u := QoderWebUser{
			ID:       strOf(resp["id"]),
			Username: strOf(resp["username"]),
			Name:     strOf(resp["name"]),
			Email:    strOf(resp["email"]),
			Avatar:   strOf(resp["avatar"]),
		}
		if u.ID == "" && u.Name == "" && u.Username == "" {
			lastErr = fmt.Errorf("账户响应为空")
			continue
		}
		// 站点可能给一个 404 的默认头像地址，缓存前先验证，避免界面显示无效头像。
		if u.Avatar != "" {
			ar, _, aerr := DoRequest(ctx, "HEAD", u.Avatar, qoderWebHeaders(sess, host), nil, 2)
			if aerr != nil || ar == nil || ar.StatusCode >= 400 {
				u.Avatar = ""
			}
		}
		return u, nil
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("未知错误")
	}
	return QoderWebUser{}, lastErr
}

// numOf 把 JSON 数值转成 float64。
func numOf(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		var f float64
		_, _ = fmt.Sscanf(strings.TrimSpace(x), "%f", &f)
		return f
	}
	return 0
}

// creditStr 把积分值转成展示字符串（整数不带小数点）。
func creditStr(v any) string {
	if v == nil {
		return ""
	}
	f := numOf(v)
	if f == float64(int64(f)) {
		return fmt.Sprintf("%d", int64(f))
	}
	return strings.TrimRight(fmt.Sprintf("%.2f", f), "0")
}

// strOf 把值安全转成字符串。
func strOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
