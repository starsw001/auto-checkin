package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// AStudioWebSite 是桌面端 WEB_SITES 中 AStudio 网页登录的站点标识。
const AStudioWebSite = "astudio"

// AStudioWebAdapter 让 AStudio 同时支持两种登录态：
//  1. 软件内网页登录（优先）——保存 agent.xfyun.cn 的 ssoSessionId + account_id Cookie；
//  2. 桌面客户端本地会话文件（兼容回退）。
//
// 逆向依据（2026-11-28，studio-portal/index-*.js）：
//   - 网页端把 SSO 跳转 URL 上的 ssoSessionId / account_id 写入 document.cookie（长期有效）；
//   - axios 拦截器据此拼出 `Authorization: <cookie>`，并带 `clientType: 23`、`X-Client-Type: web`；
//   - 业务接口与桌面端**同一套**（/xingchen-studio/...），仅请求头身份不同。
//
// 实测（本机真实 SSO 会话）：
//   - Cookie: `ssoSessionId=...; account_id=...` → points/balance 200；
//   - 仅 ssoSessionId 即可通过；仅 account_id 不行；
//   - client-popups/pending 在 clientType=23 下同样可用，因此签到逻辑可与桌面端共用。
type AStudioWebAdapter struct {
	*AStudioAdapter
}

// NewAStudioWebAdapter 包装已有 AStudio 适配器，追加网页会话支持。
func NewAStudioWebAdapter(a *AStudioAdapter) *AStudioWebAdapter {
	return &AStudioWebAdapter{AStudioAdapter: a}
}

// astudioWebHeaders 用网页会话 Cookie 构造请求头。
func astudioWebHeaders(cookie string) map[string]string {
	return map[string]string{
		"Accept":           "application/json",
		"Content-Type":     "application/json",
		"Cookie":           cookie,
		"clientType":       "23",
		"X-Client-Type":    "web",
		"Lang-Code":        "zh",
		"User-Agent":       "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " + "(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
		"X-Requested-With": "XMLHttpRequest",
	}
}

// astudioHeadersForAuth 按登录来源选择请求头：网页用 web 身份头，桌面端保持原实现。
func astudioHeadersForAuth(auth Auth) map[string]string {
	if auth.Extra["source"] == "website" {
		cookie := auth.Extra["astudio_cookie"]
		if cookie == "" {
			// 兼容只有 sso/account 两个字段的历史会话。
			cookie = fmt.Sprintf("ssoSessionId=%s; sso_sessionid=%s; account_id=%s",
				auth.Extra["astudio_sso"], auth.Extra["astudio_sso"], auth.Extra["astudio_account"])
		}
		return astudioWebHeaders(cookie)
	}
	return astudioHeaders(auth)
}

// cookieField 从 Cookie 串里取指定字段的值（找不到返回空串）。
func cookieField(cookie, name string) string {
	for _, part := range strings.Split(cookie, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if ok && strings.TrimSpace(k) == name {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// astudioWebSessionCred 从网页会话里取出 ssoSessionId 与 account_id。
func astudioWebSessionCred(sess WebSession) (sso, account string) {
	sso = cookieField(sess.Cookie, "ssoSessionId")
	if sso == "" {
		sso = cookieField(sess.Cookie, "sso_sessionid")
	}
	account = cookieField(sess.Cookie, "account_id")
	if account == "" {
		account = cookieField(sess.Cookie, "accountId")
	}
	return sso, account
}

// astudioWebUserInfo 是 userInfo 接口里本工具需要的字段。
type astudioWebUser struct {
	UID    string
	Login  string
	Mobile string
	Name   string
}

// fetchAStudioWebUser 读取网页端用户信息（失败不影响签到，按可选处理）。
func fetchAStudioWebUser(ctx context.Context, cookie string) (astudioWebUser, error) {
	var out astudioWebUser
	m, err := astudioRequest(ctx, "userInfo", "GET", "", astudioWebHeaders(cookie))
	if err != nil {
		return out, err
	}
	if !astudioRespOK(m) {
		return out, fmt.Errorf("userInfo 失败 code=%d", getInt(m, "code"))
	}
	info := asMap(asMap(m["data"])["userInfo"])
	if info == nil {
		return out, fmt.Errorf("userInfo 缺少数据")
	}
	out.UID = getStr(info, "uid")
	out.Login = getStr(info, "login")
	out.Mobile = getStr(info, "mobile")
	out.Name = getStr(info, "nickname")
	return out, nil
}

// astudioWebBalanceOK 校验网页会话：能读到余额即视为有效登录态。
func astudioWebBalanceOK(ctx context.Context, cookie string) error {
	m, err := astudioRequest(ctx, "points/balance", "GET", "", astudioWebHeaders(cookie))
	if err != nil {
		return err
	}
	if !astudioRespOK(m) {
		code := getInt(m, "code")
		desc := getStr(m, "desc")
		if code == 80000 || strings.Contains(desc, "登录") {
			return fmt.Errorf("星辰网页登录态已失效（%s），请重新登录", firstNonEmpty(desc, fmt.Sprintf("code=%d", code)))
		}
		return fmt.Errorf("星辰会话校验失败（code=%d %s）", code, desc)
	}
	return nil
}

// ResolveCred 优先读网页会话；没有网页会话时返回 ErrNoCredential，
// 由 MultiProvider 回退到桌面客户端会话文件。
func (a *AStudioWebAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	if sess, err := LoadWebSession(AStudioWebSite); err == nil && strings.TrimSpace(sess.Cookie) != "" {
		sso, account := astudioWebSessionCred(sess)
		if sso != "" && astudioWebBalanceOK(ctx, sess.Cookie) == nil {
			user, uerr := fetchAStudioWebUser(ctx, sess.Cookie)
			if uerr != nil {
				user = astudioWebUser{UID: account}
			}
			uid := firstNonEmpty(user.UID, account)
			// 昵称优先；接口的 login 常是完整手机号，不适合直接当展示名，
			// 手机号放到 Phone 字段由界面打码显示。
			name := firstNonEmpty(user.Name)
			if name == "" && uid != "" {
				name = "讯飞用户 " + uid
			}
			return Auth{
				Token: sso,
				Extra: map[string]string{
					"source":          "website",
					"astudio_sso":     sso,
					"astudio_account": uid,
					"astudio_cookie":  sess.Cookie,
				},
				Account: AccountInfo{
					LoggedIn: true,
					Name:     name,
					UID:      uid,
					Phone:    user.Mobile,
					Note:     "讯飞星辰 AStudio 网页端",
				},
			}, nil
		}
	}
	// 网页会话不存在或失效：显式回退桌面客户端会话文件。
	//
	// 不能只返回 ErrNoCredential 交给 MultiProvider——它的 CredDesktopToken 分支会调
	// ResolveDesktop(name)，而那里并没有登记 "讯飞星辰 AStudio"，会报
	// 「未知桌面端产品: 讯飞星辰 AStudio」（2026-11-28 实测）。原实现就在本包内，
	// 直接调用即可。
	if auth, derr := a.AStudioAdapter.ResolveCred(ctx); derr == nil && auth.Account.LoggedIn {
		return auth, nil
	}
	return Auth{}, fmt.Errorf("%w：未找到可用的星辰网页登录态，桌面端会话也不可用", ErrNoCredential)
}

// WebSessionSite 让登录窗口保存前与每小时巡检都能校验这份 Cookie。
func (a *AStudioWebAdapter) WebSessionSite() string { return AStudioWebSite }

// ValidateSession 校验网页 Cookie 是否仍有效（巡检用）。
func (a *AStudioWebAdapter) ValidateSession(ctx context.Context, cookie string) error {
	if strings.TrimSpace(cookie) == "" {
		return fmt.Errorf("星辰网页登录态为空，请重新登录")
	}
	return astudioWebBalanceOK(ctx, cookie)
}

// ValidateWebSession 校验「待保存的」完整会话（首次网页登录落盘的关键）。
func (a *AStudioWebAdapter) ValidateWebSession(ctx context.Context, sess WebSession) error {
	sso, _ := astudioWebSessionCred(sess)
	if sso == "" {
		return fmt.Errorf("星辰网页登录态缺少 ssoSessionId，请重新登录")
	}
	return astudioWebBalanceOK(ctx, sess.Cookie)
}

// Checkin 按登录来源分流：网页登录用 web 身份头，桌面端保持原实现。
func (a *AStudioWebAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	if auth.Extra["source"] != "website" {
		return a.AStudioAdapter.Checkin(ctx, auth)
	}
	if auth.Token == "" {
		return Result{Product: a.name, Status: StatusSkipped, Message: "未找到星辰网页登录态"}, nil
	}
	h := astudioHeadersForAuth(auth)
	pending, err := astudioRequest(ctx, "client-popups/pending", "GET", "", h)
	if err != nil {
		return Result{Product: a.name, Status: StatusError, Message: err.Error()}, nil
	}
	if !astudioRespOK(pending) {
		return Result{Product: a.name, Status: StatusError,
			Message: fmt.Sprintf("查询签到状态失败 code=%d", getInt(pending, "code"))}, nil
	}
	popups := asArray(pending["data"])
	total := astudioWebBalanceTotal(ctx, h)
	if len(popups) == 0 {
		saveSimpleCredit(a.name, total, "", "体验版")
		if total != "" {
			return Result{Product: a.name, Status: StatusAlready,
				Message: fmt.Sprintf("今日已领取登录积分；余额 %s", total)}, nil
		}
		return Result{Product: a.name, Status: StatusAlready, Message: "今日已领取登录积分"}, nil
	}
	done := 0
	for _, raw := range popups {
		item := asMap(raw)
		if item == nil {
			continue
		}
		pid := getInt(item, "popupId")
		key := getStr(item, "instanceKey")
		if pid == 0 || key == "" {
			continue
		}
		body, _ := json.Marshal(map[string]any{"popupId": pid, "instanceKey": key})
		if _, err := astudioRequest(ctx, "client-popups/complete", "POST", string(body), h); err == nil {
			done++
		}
	}
	total = astudioWebBalanceTotal(ctx, h)
	saveSimpleCredit(a.name, total, "", "体验版")
	if done > 0 {
		return Result{Product: a.name, Status: StatusSuccess,
			Message: fmt.Sprintf("已领取每日登录积分；余额 %s", total)}, nil
	}
	return Result{Product: a.name, Status: StatusAlready, Message: "无可领取弹窗（今日积分可能已到账）"}, nil
}

// astudioWebBalanceTotal 读取余额字符串（失败返回空串，不影响主流程）。
func astudioWebBalanceTotal(ctx context.Context, h map[string]string) string {
	bal, err := astudioRequest(ctx, "points/balance", "GET", "", h)
	if err != nil || !astudioRespOK(bal) {
		return ""
	}
	d := asMap(bal["data"])
	return creditStr(numVal(firstNonEmpty2(d["totalBalance"], d["activityBalance"])))
}

var (
	_ CredentialResolver      = (*AStudioWebAdapter)(nil)
	_ WebSessionValidator     = (*AStudioWebAdapter)(nil)
	_ FullWebSessionValidator = (*AStudioWebAdapter)(nil)
	_ Adapter                 = (*AStudioWebAdapter)(nil)
)
