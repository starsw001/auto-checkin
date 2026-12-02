package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// TraeWebSite 是桌面端 WEB_SITES 中 Trae CN 网页登录的站点标识。
const TraeWebSite = "trae"

// TraeWebAPIBase 是 Trae CN 网页端使用的 API 网关。
//
// 网页端（www.trae.cn/agent）与桌面端共用同一网关，但鉴权路径不同：
// 网页端先用站点 Cookie 换 Cloud-IDE-JWT，再用该 JWT 调业务接口，
// 且不需要桌面端的 x-device-id。
const TraeWebAPIBase = "https://api.trae.cn"

// TraeWebAdapter 让 Trae CN 同时支持两种登录态：
//  1. 软件内网页登录（优先）——保存 www.trae.cn 站点 Cookie，运行时换成
//     Cloud-IDE-JWT 调签到/余额接口；
//  2. 桌面客户端本地令牌（兼容回退）——没有网页会话时由本适配器显式回退。
//
// 逆向依据（2026-11，网页端 main.js）：
//
//	POST /cloudide/api/v3/trae/CheckLogin        {GetAIPayHost:true,ReqSource:"Web"}
//	POST /cloudide/api/v3/common/GetUserToken    → Result.Token（CW 令牌）
//	POST /cloudide/api/v3/trae/GetUserInfo       {GetUIDFusionInfo:true}
//	POST /trae/api/v2/ug/checkin_credits/status  {req_source:3}
//	POST /trae/api/v2/ug/checkin_credits/claim   {req_source:3}
//	POST /trae/api/v2/pay/web_user_ent_usage     {require_usage:true}
//
// 请求头为 `authorization: Cloud-IDE-JWT <token>`（网页端用小写，HTTP 头不区分大小写）。
// 网页端不带 x-device-id，实测可正常签到，因此网页链路不需要设备号。
type TraeWebAdapter struct {
	*TraeAdapter

	mu        sync.Mutex
	jwt       string
	jwtExpiry time.Time
}

// NewTraeWebAdapter 包装已有 Trae 适配器，追加网页会话支持。
func NewTraeWebAdapter(t *TraeAdapter) *TraeWebAdapter {
	return &TraeWebAdapter{TraeAdapter: t}
}

// traeWebLogin 是 CheckLogin 的解析结果。
type traeWebLogin struct {
	IsLogin   bool
	UserID    string
	Region    string
	Host      string
	AIPayHost string
	WID       string
}

// traeWebUserInfo 是 GetUserInfo 里本工具需要的展示字段。
type traeWebUserInfo struct {
	UserID     string `json:"UserID"`
	ScreenName string `json:"ScreenName"`
	AvatarURL  string `json:"AvatarUrl"`
	Email      string `json:"NonPlainTextEmail"`
}

// traeWebPost 用站点 Cookie 调网页端接口，返回 HTTP 状态与响应体。
func traeWebPost(ctx context.Context, path, cookie string, payload any) (int, []byte, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	headers := map[string]string{
		"Accept":           "application/json",
		"Content-Type":     "application/json",
		"Cookie":           cookie,
		"User-Agent":       traeWebUserAgent,
		"X-Requested-With": "XMLHttpRequest",
	}
	resp, body, err := DoRequest(ctx, "POST", TraeWebAPIBase+path, headers, data, 3)
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, body, nil
}

// traeWebUserAgent 与网页端一致的浏览器标识，避免网关按 UA 拦截。
const traeWebUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// traeCheckLogin 用站点 Cookie 校验是否登录，并顺带取回用户 ID 与网关地址。
func traeCheckLogin(ctx context.Context, cookie string) (traeWebLogin, error) {
	var out traeWebLogin
	code, body, err := traeWebPost(ctx, "/cloudide/api/v3/trae/CheckLogin", cookie, map[string]any{
		"GetAIPayHost": true,
		"ReqSource":    "Web",
	})
	if err != nil {
		return out, fmt.Errorf("连接 Trae 官网失败：%w", err)
	}
	if code == 401 || code == 403 {
		return out, fmt.Errorf("Trae 网页登录态已失效（HTTP %d），请重新登录", code)
	}
	if code < 200 || code >= 300 {
		return out, fmt.Errorf("Trae 登录校验接口异常（HTTP %d）", code)
	}
	return parseTraeCheckLoginBody(body)
}

// parseTraeCheckLoginBody 解析 CheckLogin 响应体（独立出来便于单测）。
func parseTraeCheckLoginBody(body []byte) (traeWebLogin, error) {
	var out traeWebLogin
	var env struct {
		Result           traeWebLogin `json:"Result"`
		ResponseMetadata struct {
			WID string `json:"WID"`
		} `json:"ResponseMetadata"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return out, fmt.Errorf("解析 Trae 登录态失败：%w", err)
	}
	out = env.Result
	out.WID = env.ResponseMetadata.WID
	if !out.IsLogin {
		return out, fmt.Errorf("Trae 网页未登录，请重新登录")
	}
	return out, nil
}

// traeWebToken 用站点 Cookie 换取 Cloud-IDE-JWT。
func traeWebToken(ctx context.Context, cookie string) (string, time.Time, error) {
	code, body, err := traeWebPost(ctx, "/cloudide/api/v3/common/GetUserToken", cookie, map[string]any{})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("获取 Trae 令牌失败：%w", err)
	}
	if code == 401 || code == 403 {
		return "", time.Time{}, fmt.Errorf("Trae 网页登录态已失效（HTTP %d），请重新登录", code)
	}
	if code < 200 || code >= 300 {
		return "", time.Time{}, fmt.Errorf("Trae 令牌接口异常（HTTP %d）", code)
	}
	return parseTraeUserTokenBody(body)
}

// parseTraeUserTokenBody 解析 GetUserToken 响应体（独立出来便于单测）。
//
// 注意：ExpiredAt 在不同环境返回的类型不一致——网页端实测是 RFC3339 字符串
// （"2026-11-28T21:50:06.4757857+08:00"），部分环境是毫秒时间戳。按单一类型
// 解析会直接失败，导致登录窗口永远等不到「校验通过」。
func parseTraeUserTokenBody(body []byte) (string, time.Time, error) {
	var env struct {
		Result struct {
			Token     string `json:"Token"`
			ExpiredAt any    `json:"ExpiredAt"`
		} `json:"Result"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return "", time.Time{}, fmt.Errorf("解析 Trae 令牌失败：%w", err)
	}
	token := strings.TrimSpace(env.Result.Token)
	if token == "" {
		return "", time.Time{}, fmt.Errorf("Trae 网页登录态未返回令牌，请重新登录")
	}
	exp := time.Now().Add(30 * time.Minute)
	if t, ok := parseTraeExpiry(env.Result.ExpiredAt); ok {
		exp = t
	}
	return token, exp, nil
}

// parseTraeExpiry 兼容多种过期时间表示：RFC3339 字符串、秒/毫秒时间戳。
func parseTraeExpiry(v any) (time.Time, bool) {
	switch x := v.(type) {
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return time.Time{}, false
		}
		for _, layout := range []string{
			time.RFC3339Nano,
			time.RFC3339,
			"2006-01-02T15:04:05.9999999-07:00",
			"2006-01-02 15:04:05",
		} {
			if t, err := time.Parse(layout, s); err == nil {
				return t, true
			}
		}
		return time.Time{}, false
	case float64:
		return unixAutoScale(int64(x))
	case int64:
		return unixAutoScale(x)
	case int:
		return unixAutoScale(int64(x))
	}
	return time.Time{}, false
}

// unixAutoScale 区分秒与毫秒时间戳（毫秒约 1e12 量级）。
func unixAutoScale(v int64) (time.Time, bool) {
	if v <= 0 {
		return time.Time{}, false
	}
	if v > 1e12 {
		return time.UnixMilli(v), true
	}
	return time.Unix(v, 0), true
}

// traeWebBalance 用 Cloud-IDE-JWT 查询网页端账户余额。
func traeWebBalance(ctx context.Context, jwt string) (TraeBalance, error) {
	var out TraeBalance
	headers := map[string]string{
		"Accept":        "application/json",
		"Content-Type":  "application/json",
		"authorization": "Cloud-IDE-JWT " + strings.TrimSpace(jwt),
		"User-Agent":    traeWebUserAgent,
	}
	resp, body, err := DoRequest(ctx, "POST",
		TraeWebAPIBase+"/trae/api/v2/pay/web_user_ent_usage", headers,
		[]byte(`{"require_usage":true}`), 3)
	if err != nil {
		return out, err
	}
	if resp != nil && (resp.StatusCode == 401 || resp.StatusCode == 403) {
		return out, fmt.Errorf("Trae 登录态被拒绝（HTTP %d），请重新登录", resp.StatusCode)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return out, err
	}
	out.Total = numVal(Dig(m, "total_balance"))
	if out.Total == 0 {
		if list, ok := Dig(m, "balance_summary").([]any); ok {
			for _, it := range list {
				if p, ok := it.(map[string]any); ok {
					out.Total += numVal(p["total_balance"])
				}
			}
		}
	}
	if packs, ok := Dig(m, "user_entitlement_pack_list").([]any); ok {
		for _, it := range packs {
			if p, ok := it.(map[string]any); ok {
				if d, ok := p["display_desc"].(string); ok && d != "" {
					out.Plan = d
					break
				}
			}
		}
	}
	return out, nil
}

// traeWebCachedToken 返回可复用的 JWT；过期或为空时重新换取。
//
// 一次签到流程会多次解析凭据（签到、积分、明细），缓存可避免重复换取令牌。
func (t *TraeWebAdapter) traeWebCachedToken(ctx context.Context, cookie string) (string, error) {
	t.mu.Lock()
	if t.jwt != "" && time.Now().Before(t.jwtExpiry.Add(-2*time.Minute)) {
		token := t.jwt
		t.mu.Unlock()
		return token, nil
	}
	t.mu.Unlock()

	token, exp, err := traeWebToken(ctx, cookie)
	if err != nil {
		return "", err
	}
	t.mu.Lock()
	t.jwt = token
	t.jwtExpiry = exp
	t.mu.Unlock()
	return token, nil
}

// ErrTraeWebClaimNeedsDesktop 表示网页令牌无法完成领取，需要改用桌面端令牌。
//
// 实测（2026-12-02）：网页 Cloud-IDE-JWT 调 checkin_credits/claim 恒定返回
// code 9004「订单参数不正确」，而同一账号用桌面端令牌 + x-device-id 领取成功。
// 因此网页链路只用于状态/余额，领取失败时由引擎回退桌面端。
var ErrTraeWebClaimNeedsDesktop = errors.New("trae: 网页令牌无法领取积分")

// cacheJWT 让外部（Checkin）复用已换取的令牌。
func (t *TraeWebAdapter) cacheJWT(token string) {
	if token == "" {
		return
	}
	t.mu.Lock()
	t.jwt = token
	if t.jwtExpiry.IsZero() {
		t.jwtExpiry = time.Now().Add(30 * time.Minute)
	}
	t.mu.Unlock()
}

// ResolveCred 优先读网页会话；没有网页会话时显式回退桌面端令牌。
//
// 注意：包装器覆盖了 TraeAdapter.ResolveCred，必须在这里主动调用原实现，
// 否则会重演 MiniMax 的「未知桌面端产品」回退故障。
func (t *TraeWebAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	if sess, err := LoadWebSession(TraeWebSite); err == nil && strings.TrimSpace(sess.Cookie) != "" {
		login, lerr := traeCheckLogin(ctx, sess.Cookie)
		if lerr == nil {
			jwt, terr := t.traeWebCachedToken(ctx, sess.Cookie)
			if terr == nil && jwt != "" {
				name := ""
				avatar := ""
				if info, ierr := fetchTraeWebUserInfo(ctx, sess.Cookie); ierr == nil {
					name = strings.TrimSpace(info.ScreenName)
					avatar = info.AvatarURL
				}
				if name == "" {
					name = firstNonEmpty(login.WID, login.UserID)
				}
				if name == "" {
					name = "Trae 用户"
				}
				extra := map[string]string{
					"source":           "website",
					"trae_web_cookie":  sess.Cookie,
					"trae_web_user_id": login.UserID,
				}
				if login.AIPayHost != "" {
					extra["trae_web_pay_host"] = login.AIPayHost
				}
				return Auth{
					Token: jwt,
					Extra: extra,
					Account: AccountInfo{
						LoggedIn: true,
						Name:     name,
						UID:      login.UserID,
						Avatar:   avatar,
						Note:     "Trae CN 网页端",
					},
				}, nil
			}
		}
	}
	// 网页会话不存在或失效：返回 ErrNoCredential，交给 MultiProvider 按凭据类型
	// 回退到桌面端令牌（ResolveDesktop 认识 "Trae CN"）。这里不能直接调用
	// 桌面解析，因为 credential 包依赖 adapter，会构成循环导入。
	return Auth{}, fmt.Errorf("%w：未找到可用的 Trae 网页登录态", ErrNoCredential)
}

// fetchTraeWebUserInfo 取网页端用户展示信息（失败不影响签到，调用方按可选处理）。
func fetchTraeWebUserInfo(ctx context.Context, cookie string) (traeWebUserInfo, error) {
	var out traeWebUserInfo
	code, body, err := traeWebPost(ctx, "/cloudide/api/v3/trae/GetUserInfo", cookie,
		map[string]any{"GetUIDFusionInfo": true})
	if err != nil {
		return out, err
	}
	if code < 200 || code >= 300 {
		return out, fmt.Errorf("HTTP %d", code)
	}
	var env struct {
		Result traeWebUserInfo `json:"Result"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return out, err
	}
	return env.Result, nil
}

// WebSessionSite 让登录窗口保存会话前、以及每小时巡检时都能校验这份 Cookie。
func (t *TraeWebAdapter) WebSessionSite() string { return TraeWebSite }

// ValidateSession 用 CheckLogin 校验 Cookie 是否仍有效（巡检用）。
func (t *TraeWebAdapter) ValidateSession(ctx context.Context, cookie string) error {
	if strings.TrimSpace(cookie) == "" {
		return fmt.Errorf("Trae 网页登录态为空，请重新登录")
	}
	if _, err := traeCheckLogin(ctx, cookie); err != nil {
		return err
	}
	// 登录有效还不够：必须能换到令牌，否则签到仍会失败。
	_, _, err := traeWebToken(ctx, cookie)
	return err
}

// ValidateWebSession 校验「待保存的」完整会话（首次网页登录落盘的关键）。
func (t *TraeWebAdapter) ValidateWebSession(ctx context.Context, sess WebSession) error {
	return t.ValidateSession(ctx, sess.Cookie)
}

// Checkin 按登录来源分流：网页登录走 req_source=3、免设备号链路，桌面端保持原实现。
func (t *TraeWebAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	if auth.Extra["source"] != "website" {
		return t.TraeAdapter.Checkin(ctx, auth)
	}
	token := strings.TrimSpace(auth.Token)
	if token == "" {
		return Result{Product: t.name, Status: StatusSkipped, Message: "未找到网页登录态"}, nil
	}
	t.cacheJWT(token)
	headers := traeWebAuthHeaders(token)

	st, err := queryTraeWebCheckinStatus(ctx, headers)
	if err != nil {
		return Result{Product: t.name, Status: StatusError, Message: err.Error(), NeedsAttention: true}, err
	}
	if !st.Enable {
		return Result{Product: t.name, Status: StatusInactive, Message: "当前无签到活动"}, nil
	}
	if st.CheckedIn {
		return Result{Product: t.name, Status: StatusAlready, Message: "今日已签到"}, nil
	}

	resp, body, err := DoRequest(ctx, "POST",
		TraeWebAPIBase+"/trae/api/v2/ug/checkin_credits/claim", headers,
		[]byte(`{"req_source":3}`), 3)
	if err != nil {
		return Result{Product: t.name, Status: StatusError, Message: err.Error(), NeedsAttention: true}, err
	}
	if resp != nil && (resp.StatusCode == 401 || resp.StatusCode == 403) {
		msg := fmt.Sprintf("登录态被拒绝（HTTP %d），请重新登录 Trae CN", resp.StatusCode)
		return Result{Product: t.name, Status: StatusError, Message: msg, NeedsAttention: true}, nil
	}
	var claim map[string]any
	if err := json.Unmarshal(body, &claim); err != nil {
		return Result{Product: t.name, Status: StatusError, Message: "解析领取响应失败", NeedsAttention: true}, err
	}
	if code := int(numVal(Dig(claim, "code"))); code != 0 {
		msg := fmt.Sprintf("领取失败 code=%d: %s", code, claimMessage(claim))
		// 9004「订单参数不正确」：网页令牌缺少桌面端的设备绑定，服务端拒绝下单。
		// 返回哨兵错误，由引擎回退到桌面端令牌重试（实测桌面链路可成功）。
		if code == 9004 {
			return Result{Product: t.name, Status: StatusError, Message: msg, NeedsAttention: true},
				fmt.Errorf("%w: %s", ErrTraeWebClaimNeedsDesktop, msg)
		}
		return Result{Product: t.name, Status: StatusError, Message: msg, NeedsAttention: true}, nil
	}
	points := int(st.Credits)
	if points <= 0 {
		points = int(numVal(Dig(claim, "credits")))
	}
	return Result{Product: t.name, Status: StatusSuccess, Points: points,
		Message: fmt.Sprintf("签到成功，获得 %d 积分", points)}, nil
}

// traeWebAuthHeaders 构造网页链路的业务请求头（带 Cloud-IDE-JWT，不带设备号）。
func traeWebAuthHeaders(jwt string) map[string]string {
	return map[string]string{
		"Accept":        "application/json",
		"Content-Type":  "application/json",
		"authorization": "Cloud-IDE-JWT " + strings.TrimSpace(jwt),
		"User-Agent":    traeWebUserAgent,
	}
}

// queryTraeWebCheckinStatus 用网页登录态查询签到状态（req_source=3）。
func queryTraeWebCheckinStatus(ctx context.Context, headers map[string]string) (TraeCheckinStatus, error) {
	var out TraeCheckinStatus
	resp, body, err := DoRequest(ctx, "POST",
		TraeWebAPIBase+"/trae/api/v2/ug/checkin_credits/status", headers,
		[]byte(`{"req_source":3}`), 3)
	if err != nil {
		return out, err
	}
	if resp != nil && (resp.StatusCode == 401 || resp.StatusCode == 403) {
		return out, fmt.Errorf("登录态被拒绝（HTTP %d），请重新登录 Trae CN", resp.StatusCode)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return out, fmt.Errorf("解析签到状态失败: %w", err)
	}
	out.Code = int(numVal(Dig(m, "code")))
	out.Enable = boolVal(Dig(m, "enable"))
	out.CheckedIn = boolVal(Dig(m, "checked_in"))
	out.Credits = numVal(Dig(m, "credits"))
	out.Extra = numVal(Dig(m, "extra_credits"))
	out.Message, _ = Dig(m, "message").(string)
	if out.Code != 0 {
		return out, fmt.Errorf("签到状态异常 code=%d: %s", out.Code, out.Message)
	}
	return out, nil
}

// QueryTraeBalanceForAuth 按登录来源选择余额接口：网页用 web_user_ent_usage，
// 桌面端沿用 ide_user_ent_usage。供积分概览与积分明细共用，避免两处口径漂移。
func QueryTraeBalanceForAuth(ctx context.Context, auth Auth) (TraeBalance, error) {
	if auth.Extra["source"] == "website" {
		return traeWebBalance(ctx, auth.Token)
	}
	return QueryTraeBalance(ctx, auth.Token, auth.Extra["trae_device_id"])
}

var (
	_ CredentialResolver      = (*TraeWebAdapter)(nil)
	_ WebSessionValidator     = (*TraeWebAdapter)(nil)
	_ FullWebSessionValidator = (*TraeWebAdapter)(nil)
	_ Adapter                 = (*TraeWebAdapter)(nil)
)
