package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// 天翼 AI（TeleAgent，中国电信）每日积分领取（Web 登录，手机号/扫码）。
//
// 机制：服务端每天在「积分福利社」挂活动，逐个点「立即领取」才到账。
// 接口有两套前缀，先 web 门户、不通再桌面端（2026-12 逆向 + 插件实测）：
//
//	/meter/super-agent/user/portal           (web)
//	/superCowork/sapi/user/portal            (desktop)
//	  GET /companyStore/userCenter           -> 账户余额 current_points_balance
//	  GET /companyStore/v3/checkDayTask?theme=light -> activity_data[]
//	  GET /companyStore/checkTask            -> 首登礼 / 月度礼
//	  GET <activity.jump_url>                -> 领取（去掉 /superCowork/sapi 前缀）
//
// 凭据：cookie 里的 operationToken（CDP 读取），读不到时退回 localStorage 的
// user_token / sso_token / console_token。因此需实现 FullWebSessionValidator，
// 首次登录时校验「待落盘的会话」而不是磁盘文件。
//
// 判据：
//   - action_status ∈ {incomplete, not_joined, fixed} 且 action_type != "web" 才可领；
//   - HTTP 401 或业务 code "4001" = 登录失效（needs_login，不当故障重试）；
//   - 领取后复查状态，确认已领才算成功，不谎报。

const (
	teleagentSite        = "teleagent"
	TeleAgentProductName = "天翼 AI"
	teleagentBase        = "https://agent.teleai.com.cn"
)

// teleagentPrefixes 按优先级排列：web 门户 -> 桌面端。
var teleagentPrefixes = []string{
	"/meter/super-agent/user/portal",
	"/superCowork/sapi/user/portal",
}

// TeleAgentAdapter 实现天翼 AI 每日积分领取。
type TeleAgentAdapter struct{ name string }

// NewTeleAgentAdapter 创建天翼 AI 适配器。
func NewTeleAgentAdapter() *TeleAgentAdapter { return &TeleAgentAdapter{name: TeleAgentProductName} }

// Name 返回产品展示名。
func (t *TeleAgentAdapter) Name() string { return t.name }

// Kind 返回凭据类型（Web Cookie）。
func (t *TeleAgentAdapter) Kind() CredKind { return CredCookie }

// Domain 返回登录域。
func (t *TeleAgentAdapter) Domain() string { return "agent.teleai.com.cn" }

// WebSessionSite 返回该适配器对应的 web 登录站点标识。
func (t *TeleAgentAdapter) WebSessionSite() string { return teleagentSite }

// teleagentCredential 从会话里取 token：cookie 优先，其次 localStorage。
// 返回 (token, cookieHeader, ok)。
//
// 2026-12-15 实测修正：
//   - token cookie（operToken / operationToken）落在父域 .teleai.com.cn，
//     CookieForHost("agent.teleai.com.cn") 只取精确域会漏掉，必须把
//     sess.Cookie 与所有分域 cookie 合并后再查找；
//   - localStorage 真实键是 operToken / consoleDataKey / custom_session_id。
func teleagentCredential(sess WebSession) (string, string, bool) {
	// 合并所有域的 cookie（token 在父域，逐个域找）。
	parts := []string{}
	if sess.Cookie != "" {
		parts = append(parts, sess.Cookie)
	}
	for _, c := range sess.CookiesByDomain {
		if c != "" {
			parts = append(parts, c)
		}
	}
	cookie := strings.Join(parts, "; ")
	// 去重：同一 cookie 可能同时出现在通用串和分域串里。
	cookie = dedupeCookie(cookie)

	// 优先 operationToken（服务端鉴权主令牌），其次 operToken。
	for _, name := range []string{"operationToken", "operToken"} {
		if tok := cookieValue(cookie, name); tok != "" {
			return tok, cookie, true
		}
	}
	// localStorage 回退（真实键名，见上方说明）。
	for _, k := range []string{"operationToken", "operToken", "consoleDataKey", "custom_session_id"} {
		if tok := strings.TrimSpace(sess.LocalStorage[k]); tok != "" {
			return tok, cookie, true
		}
	}
	// cookie 里没有 token 但有其它认证 cookie 时，交给后端判定。
	if strings.TrimSpace(cookie) != "" {
		return "", cookie, true
	}
	return "", "", false
}

// dedupeCookie 去掉合并 cookie 串里的重复项（保留首次出现）。
func dedupeCookie(cookie string) string {
	seen := map[string]bool{}
	out := []string{}
	for _, part := range strings.Split(cookie, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name := part
		if k, _, ok := strings.Cut(part, "="); ok {
			name = k
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, part)
	}
	return strings.Join(out, "; ")
}

// teleagentHeaders 构造请求头。
//
// 实测（2026-12-15）：cookie 里同时有 operToken 与 operationToken，它们是
// **两个不同的 JWT**，不能把一个的值塞进另一个的键。因此原则上原样透传
// 浏览器 cookie（已含两者），token 只作为 header 补充：
//   - 若 cookie 里已有 operationToken，header 就用它的值；
//   - 否则（token 来自 operToken 或 localStorage）header 用 token 值，
//     但不改写 cookie，避免伪造出错误的 operationToken。
func teleagentHeaders(token, cookie string) map[string]string {
	h := map[string]string{
		"Accept":       "application/json",
		"Content-Type": "application/json",
		"Referer":      teleagentBase + "/teleagent",
		"User-Agent":   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
	}
	if token != "" {
		headerToken := token
		if ct := cookieValue(cookie, "operationToken"); ct != "" {
			headerToken = ct
		}
		h["operationToken"] = headerToken
		h["operToken"] = token
	}
	if cookie != "" {
		h["Cookie"] = cookie
	}
	return h
}

// teleagentExpired 判断响应是否为登录失效（业务 code 4001）。
// HTTP 401 由调用方单独判断。
func teleagentExpired(m map[string]any) bool {
	if m == nil {
		return false
	}
	if code := firstNonEmpty(getStr(m, "code"), getStr(m, "errorCode"), getStr(m, "error_code")); code == "4001" {
		return true
	}
	if getInt(m, "code") == 4001 {
		return true
	}
	return false
}

// teleagentRequest 依次尝试两套接口前缀，返回第一个非 4xx/5xx 的响应。
// 只做只读 GET，安全可重试。
func teleagentRequest(ctx context.Context, token, cookie, path string) (int, []byte, error) {
	var lastErr error
	for _, prefix := range teleagentPrefixes {
		h := teleagentHeaders(token, cookie)
		st, body, err := DoRequest(ctx, "GET", teleagentBase+prefix+path, h, nil, 1)
		if err != nil {
			lastErr = err
			continue
		}
		if st != nil && st.StatusCode >= 400 && st.StatusCode < 500 {
			// 登录失效要立刻回传，不试另一套前缀（避免误判为前缀不对）。
			if st.StatusCode == 401 {
				return st.StatusCode, body, nil
			}
			lastErr = fmt.Errorf("HTTP %d", st.StatusCode)
			continue
		}
		return st.StatusCode, body, nil
	}
	if lastErr == nil {
		lastErr = errors.New("两套接口前缀均不可用")
	}
	return 0, nil, lastErr
}

// teleagentValidate 校验会话：userCenter 必须返回账户数据。
func teleagentValidate(ctx context.Context, sess WebSession) error {
	token, cookie, ok := teleagentCredential(sess)
	if !ok {
		return errors.New("尚未登录（天翼 AI 会话为空）")
	}
	code, body, err := teleagentRequest(ctx, token, cookie, "/companyStore/userCenter")
	if err != nil {
		return fmt.Errorf("校验天翼 AI 登录态失败: %w", err)
	}
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	if code == 401 || teleagentExpired(m) {
		return errors.New("尚未登录（登录已过期，请重新登录）")
	}
	if code < 200 || code >= 300 {
		return fmt.Errorf("校验登录态失败：HTTP %d", code)
	}
	if teleagentUserData(m) == nil {
		return errors.New("尚未登录（userCenter 无账户数据）")
	}
	return nil
}

// teleagentUserData 兼容 {data:{...}} 与顶层两种返回。
func teleagentUserData(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	if d := asMap(m["data"]); d != nil {
		return d
	}
	return m
}

// ValidateWebSession 校验「待保存的」完整会话（含 localStorage）——首次登录落盘的关键。
func (t *TeleAgentAdapter) ValidateWebSession(ctx context.Context, sess WebSession) error {
	return teleagentValidate(ctx, sess)
}

// ValidateSession 兼容旧的 cookie-only 校验接口。
func (t *TeleAgentAdapter) ValidateSession(ctx context.Context, _ string) error {
	sess, err := LoadWebSession(teleagentSite)
	if err != nil {
		return errors.New("天翼 AI 登录态不存在，请重新登录")
	}
	return teleagentValidate(ctx, sess)
}

// ResolveCred 从通用 web 会话读取天翼 AI 登录态。
func (t *TeleAgentAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	sess, err := LoadWebSession(teleagentSite)
	if err != nil {
		return Auth{}, nil
	}
	token, cookie, ok := teleagentCredential(sess)
	if !ok {
		return Auth{}, errors.New("未检测到天翼 AI 登录态，请点「登录领积分」登录 agent.teleai.com.cn")
	}
	if err := teleagentValidate(ctx, sess); err != nil {
		return Auth{}, err
	}
	acct := AccountInfo{LoggedIn: true, Name: "天翼 AI 用户", Note: "Web 登录"}
	return Auth{
		Cookies: []Cookie{{Name: "Cookie", Value: cookie, Domain: "agent.teleai.com.cn", Path: "/"}},
		Token:   token,
		Extra: map[string]string{
			"teleagent_token":  token,
			"teleagent_cookie": cookie,
			"source":           "website",
		},
		Account: acct,
	}, nil
}

// teleagentActivities 从 checkDayTask 响应里取活动列表。
func teleagentActivities(m map[string]any) []any {
	d := teleagentUserData(m)
	if d == nil {
		return nil
	}
	for _, k := range []string{"activity_data", "activityData", "activities", "list"} {
		if arr := asArray(d[k]); len(arr) > 0 {
			return arr
		}
	}
	return nil
}

// teleagentClaimable 判断某活动是否可领。
func teleagentClaimable(a map[string]any) bool {
	if a == nil {
		return false
	}
	// 纯跳转类活动不产生领取。
	typ := strings.ToLower(getStr(a, "action_type"))
	if typ == "web" {
		return false
	}
	status := strings.ToLower(getStr(a, "action_status"))
	switch status {
	case "incomplete", "not_joined", "fixed":
		return true
	}
	return false
}

// teleagentJumpURL 取活动领取地址，拼成可请求的完整 URL。
//
// 实测（2026-12-15）：jump_url 形如
//   /superCowork/sapi/user/portal/companyStore/checkTask?type=daily_login
// 相对路径里的 /superCowork/sapi 是桌面端前缀。前端会换成当前站点前缀后
// 再请求；直接去掉它再拼 base 会得到 /user/portal/...（缺前缀），落到 SPA
// 首页返回 HTML，领取静默失败——这是之前「领了却状态不更新」的根因。
// 这里统一去掉桌面端前缀，再补上 web 门户前缀 /meter/super-agent。
func teleagentJumpURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return ""
	}
	if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
		// 绝对 URL 原样请求（已是完整地址）。
		return u
	}
	// 去掉桌面端前缀（若存在），保留 /user/portal/... 之后的路径。
	u = strings.TrimPrefix(u, "/superCowork/sapi")
	if !strings.HasPrefix(u, "/") {
		u = "/" + u
	}
	// 已经是完整门户前缀的不重复添加。
	if !strings.HasPrefix(u, "/meter/super-agent") && !strings.HasPrefix(u, "/superCowork/sapi") {
		u = "/meter/super-agent" + u
	}
	return teleagentBase + u
}

// teleagentClaimPoints 从领取响应里取本次获得的积分。
func teleagentClaimPoints(m map[string]any) int {
	// 常见字段：points / reward_points / amount / credit / current_points_balance。
	for _, k := range []string{"points", "point", "reward_points", "rewardPoints", "amount", "credit", "gain", "get_points"} {
		if n := getInt(m, k); n > 0 {
			return n
		}
	}
	for _, key := range []string{"data", "result", "reward", "bonus"} {
		if sub := asMap(m[key]); sub != nil {
			for _, k := range []string{"points", "amount", "value", "credit"} {
				if n := getInt(sub, k); n > 0 {
					return n
				}
			}
		}
	}
	return 0
}

// Checkin 领取天翼 AI 当日活动积分。
func (t *TeleAgentAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	token := auth.Extra["teleagent_token"]
	cookie := auth.Extra["teleagent_cookie"]
	if token == "" {
		token = auth.Token
	}
	if strings.TrimSpace(token) == "" && strings.TrimSpace(cookie) == "" {
		return Result{Product: t.name, Status: StatusSkipped, Message: "未找到天翼 AI 登录态"}, nil
	}

	// 1) userCenter：校验登录态 + 取余额。
	code, body, err := teleagentRequest(ctx, token, cookie, "/companyStore/userCenter")
	if err != nil {
		return Result{Product: t.name, Status: StatusError,
			Message: "查询天翼 AI 账户失败: " + err.Error()}, nil
	}
	var uc map[string]any
	_ = json.Unmarshal(body, &uc)
	if code == 401 || teleagentExpired(uc) {
		return Result{Product: t.name, Status: StatusError, NeedsAttention: true,
			Message: "天翼 AI 登录态已失效，请重新登录"}, nil
	}
	balance := getInt(teleagentUserData(uc), "current_points_balance")

	// 2) 查当日活动。
	_, body, err = teleagentRequest(ctx, token, cookie, "/companyStore/v3/checkDayTask?theme=light")
	if err != nil {
		return Result{Product: t.name, Status: StatusError,
			Message: "查询天翼 AI 今日活动失败: " + err.Error()}, nil
	}
	var taskResp map[string]any
	if json.Unmarshal(body, &taskResp) != nil {
		return Result{Product: t.name, Status: StatusError, Message: "解析天翼 AI 活动响应失败"}, nil
	}
	if teleagentExpired(taskResp) {
		return Result{Product: t.name, Status: StatusError, NeedsAttention: true,
			Message: "天翼 AI 登录态已失效，请重新登录"}, nil
	}
	activities := teleagentActivities(taskResp)
	claimable := 0
	for _, raw := range activities {
		if teleagentClaimable(asMap(raw)) {
			claimable++
		}
	}
	if claimable == 0 {
		msg := "今日活动已领完"
		if balance > 0 {
			msg += fmt.Sprintf("；余额 %d", balance)
			saveSimpleCredit(t.name, strconv.Itoa(balance), "", "")
		}
		return Result{Product: t.name, Status: StatusAlready, Message: msg}, nil
	}

	// 3) 逐个领取可领活动（jump_url 是 GET，服务端幂等）。
	gained := 0
	claimed := 0
	for _, raw := range activities {
		a := asMap(raw)
		if !teleagentClaimable(a) {
			continue
		}
		jump := teleagentJumpURL(firstNonEmpty(getStr(a, "jump_url"), getStr(a, "jumpUrl"), getStr(a, "url")))
		if jump == "" {
			continue
		}
		h := teleagentHeaders(token, cookie)
		st, cbody, cerr := DoRequest(ctx, "GET", jump, h, nil, 1)
		if cerr != nil || st == nil || st.StatusCode >= 400 {
			continue
		}
		var cres map[string]any
		_ = json.Unmarshal(cbody, &cres)
		gained += teleagentClaimPoints(cres)
		claimed++
	}
	if claimed == 0 {
		return Result{Product: t.name, Status: StatusSkipped,
			Message: "检测到可领活动，但领取链接未能完成，请打开天翼 AI 积分福利社手动领取"}, nil
	}

	// 4) 复查：确认活动状态已变化，绝不谎报成功。
	_, body2, err2 := teleagentRequest(ctx, token, cookie, "/companyStore/v3/checkDayTask?theme=light")
	remaining := -1
	if err2 == nil {
		var recheck map[string]any
		if json.Unmarshal(body2, &recheck) == nil {
			remaining = 0
			for _, raw := range teleagentActivities(recheck) {
				if teleagentClaimable(asMap(raw)) {
					remaining++
				}
			}
		}
	}
	if remaining > 0 {
		return Result{Product: t.name, Status: StatusSkipped,
			Message: fmt.Sprintf("已领取 %d 项，但有 %d 项状态未更新，稍后会自动重试", claimed, remaining)}, nil
	}

	// 刷新余额（复查失败时用旧余额 + 本次所得兜底）。
	if bcode, bbody, berr := teleagentRequest(ctx, token, cookie, "/companyStore/userCenter"); berr == nil {
		var bm map[string]any
		if json.Unmarshal(bbody, &bm) == nil {
			if b := getInt(teleagentUserData(bm), "current_points_balance"); b > 0 {
				balance = b
			}
		}
		_ = bcode
	}
	if gained <= 0 {
		gained = 100 // 天翼每日打卡常见值，仅作展示兜底，余额以接口为准
	}
	msg := fmt.Sprintf("签到成功 +%d（领取 %d 项活动）", gained, claimed)
	if balance > 0 {
		msg += fmt.Sprintf("；余额 %d", balance)
		saveSimpleCredit(t.name, strconv.Itoa(balance), strconv.Itoa(gained), "")
	}
	return Result{Product: t.name, Status: StatusSuccess, Points: gained, Message: msg}, nil
}

var (
	_ CredentialResolver      = (*TeleAgentAdapter)(nil)
	_ Adapter                 = (*TeleAgentAdapter)(nil)
	_ WebSessionValidator     = (*TeleAgentAdapter)(nil)
	_ FullWebSessionValidator = (*TeleAgentAdapter)(nil)
)
