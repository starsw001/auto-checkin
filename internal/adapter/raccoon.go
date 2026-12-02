package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"strings"
	"time"
)

// 商汤小浣熊 RaccoonWork 每日额度签到（Web 登录，手机号/微信扫码）。
//
// 凭据：通用 web 会话里的 xhx_token / raccoon_token cookie。
// 接口（https://www.xiaohuanxiong.com）：
//   GET  /api/web/points/v1/balance               -> available_points
//   GET  /api/web/points/v2/bills?...             -> 流水（type=daily_grant 判断今日已发）
//   POST /api/web/auth/v1/devices_current_heartbeat -> 登录心跳，触发当日额度
// 幂等：当日流水已有 daily_grant 则不重复发心跳（或发了也幂等）。

const (
	raccoonSite        = "raccoon"
	RaccoonProductName = "商汤小浣熊"
	raccoonBase        = "https://www.xiaohuanxiong.com"
)

// RaccoonAdapter 实现小浣熊签到。
type RaccoonAdapter struct{ name string }

// NewRaccoonAdapter 创建小浣熊签到适配器。
func NewRaccoonAdapter() *RaccoonAdapter { return &RaccoonAdapter{name: RaccoonProductName} }

// Name 返回产品展示名。
func (r *RaccoonAdapter) Name() string { return r.name }

// Kind 返回凭据类型（Web Cookie）。
func (r *RaccoonAdapter) Kind() CredKind { return CredCookie }

// Domain 返回登录域。
func (r *RaccoonAdapter) Domain() string { return "xiaohuanxiong.com" }

// raccoonHeaders 构造请求头。
//
// **认证靠 Authorization: Bearer <xhx_token>，不是 Cookie**（2026-11-24 实测）：
//   - 仅带 Cookie          → 401 {"code":200001,"message":"authorization_empty_error"}
//   - Authorization: Bearer → 200
//   - 不带 Bearer 直接放 token → 401 authorization_invalid_error
//
// xhx_token 是登录后写入 .xiaohuanxiong.com 的 JWT（约 432 字符）。
func raccoonHeaders(cookie string) map[string]string {
	h := map[string]string{
		"Cookie": cookie, "Accept": "application/json",
		"Referer":    raccoonBase + "/",
		"User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
	}
	if tok := cookieValue(cookie, "xhx_token"); tok != "" {
		h["Authorization"] = "Bearer " + tok
	}
	return h
}

// cookieValue 从 "a=1; b=2" 形式的 cookie 串里取出某个 cookie 的值。
func cookieValue(cookie, name string) string {
	for _, part := range strings.Split(cookie, ";") {
		part = strings.TrimSpace(part)
		if k, v, ok := strings.Cut(part, "="); ok && k == name {
			return v
		}
	}
	return ""
}

// WebSessionSite 返回该适配器对应的 web 登录站点标识。
func (r *RaccoonAdapter) WebSessionSite() string { return raccoonSite }

// ValidateSession 校验 web 会话是否真的登录成功。
//
// 必要性：小浣熊登录页一加载就会写入 INGRESSCOOKIE / registration_source /
// website-language / FZ_STROAGE / _c_WBKFRo 这些跟踪 cookie，但**没有任何
// 认证 token**。只按「有没有 cookie」判断会把「用户还没输手机号」当成登录完成，
// 界面显示已登录、签到还假报成功。
//
// 判定依据：/api/web/auth/v1/user_info 必须返回 200 且业务码正常。
// 未登录时该接口返回 HTTP 401 + {"code":200001,"message":"authorization_empty_error"}。
func (r *RaccoonAdapter) ValidateSession(ctx context.Context, cookie string) error {
	if strings.TrimSpace(cookie) == "" {
		return errors.New("会话为空")
	}
	status, body, err := DoRequest(ctx, "GET", raccoonBase+"/api/web/auth/v1/user_info", raccoonHeaders(cookie), nil, 1)
	if err != nil {
		return fmt.Errorf("校验登录态失败: %w", err)
	}
	code := 0
	if status != nil {
		code = status.StatusCode
	}
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	if code == 401 {
		msg := firstNonEmpty(getStr(m, "message"), "authorization empty")
		return fmt.Errorf("尚未登录（%s）", msg)
	}
	if code != 200 {
		return fmt.Errorf("校验登录态失败：HTTP %d", code)
	}
	// 业务码：0/200 视为成功，其余（如 200001）都算未登录。
	if biz := getInt(m, "code"); biz != 0 && biz != 200 {
		return fmt.Errorf("尚未登录（code=%d %s）", biz, getStr(m, "message"))
	}
	// 有 data 且能取出身份，才算真的登录了。
	if u := raccoonData(m); len(u) == 0 {
		return errors.New("尚未登录（user_info 无数据）")
	}
	return nil
}

// ResolveCred 从通用 web 会话读取小浣熊 cookie，并真正校验登录态。
func (r *RaccoonAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	sess, err := LoadWebSession(raccoonSite)
	if err != nil {
		return Auth{}, nil
	}
	cookie := sess.CookieForHost("xiaohuanxiong.com")
	if strings.TrimSpace(cookie) == "" {
		cookie = sess.Cookie
	}
	if strings.TrimSpace(cookie) == "" {
		return Auth{}, errNeedRaccoonLogin()
	}

	// 一次请求同时完成「验证登录态」和「取昵称」。
	// 不能只看 cookie 是否非空：未登录时也会有跟踪 cookie。
	status, body, err := DoRequest(ctx, "GET", raccoonBase+"/api/web/auth/v1/user_info", raccoonHeaders(cookie), nil, 1)
	if err != nil {
		return Auth{}, fmt.Errorf("校验小浣熊登录态失败: %w", err)
	}
	if status != nil && status.StatusCode == 401 {
		return Auth{}, errNeedRaccoonLogin()
	}
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	if code := getInt(m, "code"); code != 0 && code != 200 {
		return Auth{}, errNeedRaccoonLogin()
	}
	u := raccoonData(m)
	if len(u) == 0 {
		return Auth{}, errNeedRaccoonLogin()
	}

	acct := AccountInfo{LoggedIn: true, Name: "小浣熊用户", Note: "小浣熊 Web 登录"}
	applyRaccoonUserinfo(&acct, u)
	return Auth{
		Cookies: []Cookie{{Name: "Cookie", Value: cookie, Domain: "xiaohuanxiong.com", Path: "/"}},
		Token:   cookie,
		Extra:   map[string]string{"raccoon_cookie": cookie},
		Account: acct,
	}, nil
}

// errNeedRaccoonLogin 返回「需要重新登录」的提示。
//
// 不用通用 errNeedClient：那个文案写的是「请先打开客户端」，而小浣熊是
// 纯 web 登录，指引会误导用户。
func errNeedRaccoonLogin() error {
	return errors.New("未检测到 商汤小浣熊 登录态，请点「登录领积分」用手机号+验证码登录")
}

// raccoonData 兼容 {data:{...}} 包装与顶层两种返回。
func raccoonData(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	if d := asMap(m["data"]); d != nil {
		return d
	}
	return m
}

// applyRaccoonUserinfo 用 user_info 填充账号昵称/头像/UID。
//
// 实测返回（2026-11-24）：
//
//	{"code":0,"data":{"nation_code":"86","phone":"130****7660","name":"RaccoonElla",
//	 "id":"8119118","uuid":"u-...","email":"","email_verified":false,
//	 "password_status":"unset", ...}}
//
// 昵称在 name，UID 在 id（字符串）。
func applyRaccoonUserinfo(a *AccountInfo, u map[string]any) {
	if a == nil || u == nil {
		return
	}
	if n := firstNonEmpty(getStr(u, "name"), getStr(u, "nickname"), getStr(u, "user_name")); n != "" {
		a.Name = n
	}
	a.Avatar = firstNonEmpty(getStr(u, "avatar"), getStr(u, "avatar_url"), getStr(u, "head_url"))
	if id := firstNonEmpty(getStr(u, "id"), getStr(u, "uid"), getStr(u, "user_id")); id != "" {
		a.UID = id
	}
	phone := firstNonEmpty(getStr(u, "phone"), getStr(u, "mobile"))
	if phone != "" {
		if nc := getStr(u, "nation_code"); nc != "" && !strings.HasPrefix(phone, "+") {
			phone = "+" + nc + " " + phone
		}
		a.Phone = phone
	}
	a.Email = getStr(u, "email")
}

// raccoonBalance 从余额响应里取可用积分。
//
// 字段名尚未用真实登录态确认，先按候选名兜住；登录后实测再收敛。
func raccoonBalance(d map[string]any) (int, bool) {
	if d == nil {
		return 0, false
	}
	for _, k := range []string{
		"available_points", "availablePoints", "balance", "points",
		"total_points", "remain_points", "remain",
	} {
		if v, ok := d[k]; ok {
			if n := int(numOrZero(v)); n > 0 {
				return n, true
			}
		}
	}
	return 0, false
}

// raccoonBills 从流水里统计今日「每日额度发放」。
//
// 返回 (今日是否已发放, 今日发放总额)。
//
// 实测结构（2026-11-24）：
//
//	{"code":0,"data":{"items":[
//	  {"event_name":"每日积分发放","biz_type":"daily_grant","points":300,
//	   "created_at":"2026-11-24T01:20:09+08:00",
//	   "grant_at":"2026-11-24T00:00:00+08:00",
//	   "expire_at":"2026-11-30T23:59:59+08:00"}, ...]}}
//
// 注意列表字段是 **data.items**（早期代码假设的 data.records 永远取不到，
// 导致「今日是否已发放」恒为 false）。
func raccoonBills(data map[string]any, today string) (bool, int) {
	if data == nil {
		return false, 0
	}
	list := asArray(data["items"])
	if len(list) == 0 {
		list = asArray(data["records"]) // 兼容旧结构
	}
	granted := false
	sum := 0
	for _, raw := range list {
		b := asMap(raw)
		if b == nil {
			continue
		}
		// 发放日优先用 grant_at（每日 00:00），回退 created_at。
		when := firstNonEmpty(
			getStr(b, "grant_at"), getStr(b, "created_at"),
			getStr(b, "createdAt"), getStr(b, "create_time"),
		)
		if !strings.HasPrefix(when, today) {
			continue
		}
		kind := strings.ToLower(firstNonEmpty(getStr(b, "biz_type"), getStr(b, "bizType"), getStr(b, "type")))
		if !strings.Contains(kind, "daily") && !strings.Contains(kind, "checkin") && !strings.Contains(kind, "sign") {
			continue
		}
		granted = true
		if amt := int(numOrZero(firstNonNull(b, "points", "amount", "change", "value"))); amt > 0 {
			sum += amt
		}
	}
	return granted, sum
}

// raccoonEarliestExpiry 从流水的 expire_at 里找出最早一笔尚未过期的积分。
//
// 实测（2026-11-25）每日积分条目形如：
//
//	{"biz_type":"daily_grant","points":300,
//	 "grant_at":"2026-11-24T00:00:00+08:00",
//	 "expire_at":"2026-11-30T23:59:59+08:00"}
//
// 登录会把当日积分的有效期从当天 24:00 延长到 7 天，所以不能按规则猜，
// 必须以接口返回的 expire_at 为准。
func raccoonEarliestExpiry(data map[string]any, now time.Time) string {
	if data == nil {
		return ""
	}
	list := asArray(data["items"])
	if len(list) == 0 {
		list = asArray(data["records"])
	}
	earliest := ""
	var earliestTime time.Time
	for _, raw := range list {
		b := asMap(raw)
		if b == nil {
			continue
		}
		if points := int(numOrZero(firstNonNull(b, "points", "amount", "change", "value"))); points <= 0 {
			continue // 消耗记录没有到期时间，也不是「可用积分」
		}
		s := getStr(b, "expire_at")
		if s == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, s)
		if err != nil || !t.After(now) {
			continue
		}
		t = t.Local()
		if earliest == "" || t.Before(earliestTime) {
			earliest = t.Format("2006-01-02 15:04")
			earliestTime = t
		}
	}
	return earliest
}

// firstNonNull 返回第一个存在的键值（用于字段名兼容）。
func firstNonNull(m map[string]any, keys ...string) any {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			return v
		}
	}
	return nil
}

// raccoonTodayGrant 查一次今日发放情况与最早到期时间。
// 失败时返回 (false, 0, "")，不当作错误。
func (r *RaccoonAdapter) raccoonTodayGrant(ctx context.Context, h map[string]string) (bool, int, string) {
	_, body, err := DoRequest(ctx, "GET",
		raccoonBase+"/api/web/points/v2/bills?paging.limit=20&type=all", h, nil, 1)
	if err != nil {
		return false, 0, ""
	}
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return false, 0, ""
	}
	data := raccoonData(m)
	granted, todayPoints := raccoonBills(data, time.Now().Format("2006-01-02"))
	return granted, todayPoints, raccoonEarliestExpiry(data, time.Now())
}

// raccoonWithClientHeaders 在基础请求头上补官方 web 端的 client headers。
//
// setting_info 等接口缺这些头会返回：
//
//	400 {"code":100002,"details":"param client headers required invalid"}
//
// 官方 bundle（raccoon-lab/office）实测（2026-11-26 逆向）：
//
//	X-Client-Platform: web
//	X-Client-Version:  浏览器版本，必须非空（UA 里 Chrome/x.y.z.w 即 x.y.z.w）
//	X-Client-Device-ID: 稳定设备 id，非空即可（官方取 localStorage.WEB_STABLE_IDENTIFY）
func raccoonWithClientHeaders(h map[string]string) map[string]string {
	out := make(map[string]string, len(h)+4)
	for k, v := range h {
		out[k] = v
	}
	out["X-Client-Platform"] = "web"
	out["X-Client-Version"] = "131.0.0.0"
	out["X-Client-Device-ID"] = "checkin-desktop-stable-id"
	out["Origin"] = raccoonBase
	return out
}

// raccoonClaimPending 调用 GET /api/web/office/v3/setting_info 领取今日待发积分。
//
// **这是小浣熊真正的「签到领取」动作**（2026-11-26 逆向 + 实测确认）：
//   - 服务端每天生成一笔「待领取」积分，放在 setting_info 的
//     data.point_grant_popups[]（source=daily, points, expire_at）。
//   - 客户端请求该接口时，服务端把这笔积分真正入账（生成 daily_grant 流水），
//     并清空 point_grant_popups、增加余额。
//   - 之前只查 balance/bills、从不调 setting_info，积分就一直停在「待领取」不入账。
//
// 返回本次领取到的分数（即调用前 point_grant_popups 的积分之和）；
// 请求失败或解析失败返回 0，不当错误（领取失败由后续复查流水兜底）。
func (r *RaccoonAdapter) raccoonClaimPending(ctx context.Context, h map[string]string) int {
	h2 := raccoonWithClientHeaders(h)
	_, body, err := DoRequest(ctx, "GET",
		raccoonBase+"/api/web/office/v3/setting_info", h2, nil, 1)
	if err != nil {
		return 0
	}
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return 0
	}
	if code := getInt(m, "code"); code != 0 && code != 200 {
		return 0
	}
	return raccoonPendingFromBody(m)
}

// raccoonPendingFromBody 从 setting_info 响应里解析待领取积分之和（纯函数，便于测试）。
func raccoonPendingFromBody(m map[string]any) int {
	d := raccoonData(m)
	sum := 0
	for _, raw := range asArray(d["point_grant_popups"]) {
		b := asMap(raw)
		if b == nil {
			continue
		}
		sum += int(numOrZero(firstNonNull(b, "points", "amount", "value")))
	}
	return sum
}

// Checkin 领取小浣熊每日积分。
//
// 真实机制（2026-11-26 逆向 + 实测确认，见 raccoonClaimPending 注释）：
//   - 服务端每天生成一笔「待领取」积分（setting_info 的 point_grant_popups）。
//   - 调用 setting_info 即完成领取入账；只查 balance/bills 看不到「待领取」的积分。
//   - 所以流程是：查流水 → 今日未入账则调 setting_info 领取 → 复查流水确认。
//
// 幂等：当日流水已有 daily_grant 则直接 already，不重复领取。
// 不谎报成功：领取后必须复查流水确实到账，才返回 success。
func (r *RaccoonAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	cookie := auth.Extra["raccoon_cookie"]
	if strings.TrimSpace(cookie) == "" {
		return Result{Product: r.name, Status: StatusSkipped, Message: "未找到小浣熊登录态"}, nil
	}
	h := raccoonHeaders(cookie)

	// 1) 查余额，同时验证登录态。
	st, balBody, err := DoRequest(ctx, "GET", raccoonBase+"/api/web/points/v1/balance", h, nil, 1)
	if err != nil {
		return Result{Product: r.name, Status: StatusError, Message: "查询余额失败: " + err.Error()}, nil
	}
	if st != nil && st.StatusCode == 401 {
		return Result{Product: r.name, Status: StatusError, NeedsAttention: true,
			Message: "登录态已失效，请点「登录领积分」用手机号+验证码重新登录"}, nil
	}
	var bal map[string]any
	if err := json.Unmarshal(balBody, &bal); err != nil {
		return Result{Product: r.name, Status: StatusError, Message: "解析余额响应失败"}, nil
	}
	if code := getInt(bal, "code"); code != 0 && code != 200 {
		return Result{Product: r.name, Status: StatusError, NeedsAttention: true,
			Message: fmt.Sprintf("查询余额失败（code=%d %s）", code, getStr(bal, "message"))}, nil
	}
	points, hasPoints := raccoonBalance(raccoonData(bal))

	// 2) 今日是否已入账（幂等判断）。
	granted, todayPoints, expireAt := r.raccoonTodayGrant(ctx, h)
	if granted {
		if expireAt != "" {
			SaveCreditExpiry(r.name, expireAt, "每日赠送积分（登录后可延长至 7 天，接口精确到期）")
		}
		msg := "今日额度已到账"
		if todayPoints > 0 {
			msg = fmt.Sprintf("今日额度已到账 +%d", todayPoints)
		}
		if hasPoints {
			msg += fmt.Sprintf("；余额 %d", points)
			saveSimpleCredit(r.name, fmt.Sprintf("%d", points), fmt.Sprintf("%d", todayPoints), "")
		}
		return Result{Product: r.name, Status: StatusAlready, Points: todayPoints, Message: msg}, nil
	}

	// 3) 今日未入账：调用 setting_info 领取待发放积分（这是真正的签到动作）。
	claimed := r.raccoonClaimPending(ctx, h)
	if claimed <= 0 {
		// 没有待领取积分：可能是服务端尚未生成，或已过领取窗口。如实说明。
		msg := "今日暂无待领取积分（小浣熊每日发放，请稍后再试或打开网页确认）"
		if hasPoints {
			msg += fmt.Sprintf("；当前余额 %d", points)
			saveSimpleCredit(r.name, fmt.Sprintf("%d", points), "", "")
		}
		return Result{Product: r.name, Status: StatusSkipped, Message: msg}, nil
	}

	// 4) 复查流水：只有确实到账才报成功，绝不谎报。
	grantedAfter, pointsAfter, expireAfter := r.raccoonTodayGrant(ctx, h)
	if !grantedAfter {
		msg := fmt.Sprintf("已发起领取 +%d，但流水暂未更新，请稍后打开网页确认", claimed)
		if hasPoints {
			msg += fmt.Sprintf("；当前余额 %d", points)
		}
		return Result{Product: r.name, Status: StatusSkipped, Message: msg}, nil
	}
	if expireAfter != "" {
		SaveCreditExpiry(r.name, expireAfter, "每日赠送积分（登录后可延长至 7 天，接口精确到期）")
	}
	// 领取后余额以复查为准：优先用流水里的今日发放额，其次用领取额。
	gain := pointsAfter
	if gain <= 0 {
		gain = claimed
	}
	msg := fmt.Sprintf("签到成功 +%d（每日积分已领取）", gain)
	newBalance := points + gain
	if hasPoints && newBalance <= 0 {
		newBalance = points
	}
	if newBalance > 0 {
		msg += fmt.Sprintf("；余额 %d", newBalance)
		saveSimpleCredit(r.name, fmt.Sprintf("%d", newBalance), fmt.Sprintf("%d", gain), "")
	}
	return Result{Product: r.name, Status: StatusSuccess, Points: gain, Message: msg}, nil
}

var (
	_ CredentialResolver = (*RaccoonAdapter)(nil)
	_ Adapter            = (*RaccoonAdapter)(nil)
)
