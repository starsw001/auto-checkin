package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"auto-checkin/internal/datadir"
)

// 秒悟 Meoo（meoo.com）Web 签到。
//
// 秒悟没有单独的「签到」按钮：每天首次登录会自动发放 2000 积分。这里把
// 「登录一次」当作签到动作，用 Electron 内嵌浏览器让用户自己完成阿里云
// SSO / 手机号登录，登录态（cookie）落到 meoo_web_session.json。之后 Go
// 核心用同一份 cookie 调用：
//
//	GET https://meoo.com/api/v1/user/me           -> 用户信息
//	GET https://meoo.com/api/mc/entitlement/init  -> 触发每日登录积分发放，并返回余额
//
// 接口来自前端 bootstrapApp.js：initEntitlement() 即 /api/mc/entitlement/init，
// 响应里的 dailyLoginGranted / dailyLoginGrantAmount 就是「今日签到」结果。
// 该接口幂等：当天已发放时 dailyLoginGranted=false，余额仍然可用。

// MeooProductName 是秒悟在产品列表里的展示名。
const MeooProductName = "秒悟 Meoo"

const (
	meooBaseURL     = "https://meoo.com"
	meooSessionFile = "meoo_web_session.json"
	meooUserFile    = "meoo_user.json"
	meooCreditFile  = "meoo_credits.json"
	meooBrowserUA   = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"
	meooDateLayout  = "2006-01-02"
)

// ErrMeooNeedLogin 表示 web 登录态缺失或已失效，需要用户重新登录。
var ErrMeooNeedLogin = errors.New("秒悟 Web 登录态失效，请重新登录")

// MeooWebSession 是 Electron 登录后保存的 meoo.com cookie 会话。
type MeooWebSession struct {
	Cookie          string            `json:"cookie"`
	CookiesByDomain map[string]string `json:"cookiesByDomain,omitempty"`
}

// MeooUser 是从 /api/v1/user/me 解析出的展示用用户信息。
type MeooUser struct {
	UserID   string `json:"user_id,omitempty"`
	OpenID   string `json:"open_id,omitempty"`
	Name     string `json:"name,omitempty"`
	Nickname string `json:"nickname,omitempty"`
	Avatar   string `json:"avatar,omitempty"`
	Email    string `json:"email,omitempty"`
	Phone    string `json:"phone,omitempty"`
	Edition  string `json:"edition,omitempty"`
	Plan     string `json:"plan,omitempty"`
	Note     string `json:"note,omitempty"`
}

// MeooGrant 是 /api/mc/entitlement/init 的签到结果。
type MeooGrant struct {
	Initialized bool   `json:"initialized"`
	Granted     bool   `json:"granted"`
	Amount      int    `json:"amount"`
	Balance     string `json:"balance"`
	Plan        string `json:"plan"`
	// SkipReason 是当天的跳过原因，如 ALREADY_GRANTED_TODAY。
	SkipReason string `json:"skip_reason,omitempty"`
	// DailyQuota 是每日登录积分额度，来自 entitlement/get 的 benefits。
	DailyQuota int `json:"daily_quota,omitempty"`
}

// CreditState 把接口结果转成可落盘的积分快照。当天已发放时也展示今日积分。
func (g MeooGrant) CreditState() MeooCreditState {
	st := MeooCreditState{
		Total: g.Balance,
		Plan:  g.Plan,
		Date:  time.Now().Format(meooDateLayout),
	}
	if g.Granted && g.Amount > 0 {
		st.Today = fmt.Sprintf("%d", g.Amount)
	} else if g.SkipReason == "ALREADY_GRANTED_TODAY" && g.DailyQuota > 0 {
		st.Today = fmt.Sprintf("%d", g.DailyQuota)
	}
	return st
}

// MeooCreditState 是秒悟积分的落盘快照，供界面在无网络时展示。
type MeooCreditState struct {
	Total string `json:"total,omitempty"`
	Today string `json:"today,omitempty"`
	Plan  string `json:"plan,omitempty"`
	Date  string `json:"date,omitempty"`
}

// meooSessionPath 返回秒悟 web 会话文件路径。
func meooSessionPath() string { return datadir.Path(meooSessionFile) }

// meooUserPath 返回秒悟用户信息缓存路径。
func meooUserPath() string { return datadir.Path(meooUserFile) }

// meooCreditPath 返回秒悟积分快照路径。
func meooCreditPath() string { return datadir.Path(meooCreditFile) }

// SaveMeooWebSession 保存 Electron 登录得到的 cookie 会话。
func SaveMeooWebSession(sess MeooWebSession) error {
	if strings.TrimSpace(sess.Cookie) == "" {
		return errors.New("cookie 为空")
	}
	data, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(meooSessionPath(), data, 0600)
}

// LoadMeooWebSession 读取已保存的秒悟 web 会话。
func LoadMeooWebSession() (MeooWebSession, error) {
	var sess MeooWebSession
	data, err := os.ReadFile(meooSessionPath())
	if err != nil {
		return sess, err
	}
	if err := json.Unmarshal(data, &sess); err != nil {
		return sess, err
	}
	if strings.TrimSpace(sess.Cookie) == "" {
		return sess, errors.New("未保存秒悟 Web 登录态")
	}
	return sess, nil
}

// HasMeooWebSession 判断是否已保存秒悟 web 登录态。
func HasMeooWebSession() bool {
	_, err := LoadMeooWebSession()
	return err == nil
}

// SaveMeooUser 保存用户信息缓存，供账号卡片离线展示。
func SaveMeooUser(u MeooUser) error {
	data, err := json.MarshalIndent(u, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(meooUserPath(), data, 0600)
}

// LoadMeooUser 读取用户信息缓存。
func LoadMeooUser() (MeooUser, error) {
	var u MeooUser
	data, err := os.ReadFile(meooUserPath())
	if err != nil {
		return u, err
	}
	if err := json.Unmarshal(data, &u); err != nil {
		return u, err
	}
	return u, nil
}

// SaveMeooCreditState 保存秒悟积分快照。
func SaveMeooCreditState(st MeooCreditState) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(meooCreditPath(), data, 0600)
}

// LoadMeooCreditState 读取秒悟积分快照。
func LoadMeooCreditState() (MeooCreditState, error) {
	var st MeooCreditState
	data, err := os.ReadFile(meooCreditPath())
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, err
	}
	return st, nil
}

// meooHeaders 构造秒悟 web 接口请求头（同源 cookie）。
func meooHeaders(cookie string) map[string]string {
	return map[string]string{
		"Accept":       "application/json",
		"Content-Type": "application/json",
		"Cookie":       cookie,
		"Origin":       meooBaseURL,
		"Referer":      meooBaseURL + "/",
		"User-Agent":   meooBrowserUA,
	}
}

// meooCookieOf 从 Auth 中取出秒悟 cookie 字符串。
func meooCookieOf(auth Auth) string {
	if c := auth.Extra["meoo_cookie"]; c != "" {
		return c
	}
	for _, c := range auth.Cookies {
		if c.Name == "Cookie" && c.Value != "" {
			return c.Value
		}
	}
	return auth.Token
}

// meooNeedLogin 判断响应是否表达「未登录 / 登录态失效」。
func meooNeedLogin(resp map[string]any) bool {
	if boolVal(Dig(resp, "need_login")) {
		return true
	}
	if code := strOf(Dig(resp, "errCode")); code == "NEED_LOGIN" {
		return true
	}
	if code := strOf(Dig(resp, "errorCode")); code == "NEED_LOGIN" {
		return true
	}
	if errObj, ok := Dig(resp, "error").(map[string]any); ok {
		if strOf(Dig(errObj, "code")) == "NEED_LOGIN" {
			return true
		}
	}
	return false
}

// digMeoo 按路径逐层读取嵌套 JSON 对象，任一层不是对象就返回 nil。
func digMeoo(v any, keys ...string) any {
	cur := v
	for _, k := range keys {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[k]
	}
	return cur
}

// QueryMeooUser 用 web cookie 查询秒悟用户信息，并保存到本地缓存。
func QueryMeooUser(ctx context.Context, cookie string) (MeooUser, error) {
	var u MeooUser
	if strings.TrimSpace(cookie) == "" {
		return u, ErrMeooNeedLogin
	}
	_, body, err := DoRequest(ctx, "GET", meooBaseURL+"/api/v1/user/me", meooHeaders(cookie), nil, 2)
	if err != nil {
		return u, fmt.Errorf("查询用户信息失败: %w", err)
	}
	var resp map[string]any
	if err := json.Unmarshal(body, &resp); err != nil {
		return u, fmt.Errorf("解析用户信息失败: %w", err)
	}
	if meooNeedLogin(resp) {
		return u, ErrMeooNeedLogin
	}
	data := Dig(resp, "data")
	if data == nil {
		// 未登录时接口返回 success:true + data:null + redirectUrl。
		if strOf(Dig(resp, "redirectUrl")) != "" {
			return u, ErrMeooNeedLogin
		}
		return u, fmt.Errorf("用户信息响应缺少 data")
	}
	u.UserID = firstNonEmpty(strOf(Dig(data, "user_id")), strOf(Dig(data, "uid")))
	u.OpenID = strOf(Dig(data, "open_id"))
	u.Name = firstNonEmpty(
		strOf(Dig(data, "nickname")), strOf(Dig(data, "name")),
		strOf(Dig(data, "user_name")), strOf(Dig(data, "username")),
	)
	u.Nickname = u.Name
	u.Avatar = firstNonEmpty(strOf(Dig(data, "avatar_url")), strOf(Dig(data, "avatarUrl")), strOf(Dig(data, "avatar")))
	u.Email = strOf(Dig(data, "email"))
	u.Phone = firstNonEmpty(strOf(Dig(data, "mobile")), strOf(Dig(data, "phone")))
	u.Edition = strOf(Dig(data, "edition"))
	u.Plan = u.Edition
	if u.Name == "" && u.UserID != "" {
		u.Name = "秒悟用户 " + u.UserID[:minInt(len(u.UserID), 8)]
	}
	u.Note = "秒悟 Web 登录"
	if err := SaveMeooUser(u); err != nil {
		return u, fmt.Errorf("保存用户信息失败: %w", err)
	}
	return u, nil
}

// QueryMeooEntitlementInfo 从 /api/mc/entitlement/get 读取账户真实积分余额与套餐名。
// init 接口从 2026-11 起不再返回余额，余额现位于 get 的
// data.userPointInfo.account.availableBalance；每日登录额度在 benefits 里。
func QueryMeooEntitlementInfo(ctx context.Context, cookie string) (balance, plan string, dailyQuota int, err error) {
	if strings.TrimSpace(cookie) == "" {
		return "", "", 0, ErrMeooNeedLogin
	}
	_, body, err := DoRequest(ctx, "GET", meooBaseURL+"/api/mc/entitlement/get", meooHeaders(cookie), nil, 2)
	if err != nil {
		return "", "", 0, fmt.Errorf("查询账户权益失败: %w", err)
	}
	var resp map[string]any
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", "", 0, fmt.Errorf("解析账户权益响应失败: %w", err)
	}
	if meooNeedLogin(resp) {
		return "", "", 0, ErrMeooNeedLogin
	}
	data := Dig(resp, "data")
	if data == nil {
		return "", "", 0, fmt.Errorf("账户权益响应缺少 data")
	}
	balance = creditStr(numVal(digMeoo(data, "userPointInfo", "account", "availableBalance")))
	plan = firstNonEmpty(strOf(Dig(data, "planName")), strOf(Dig(data, "planCode")))
	// benefits 中 typeCode=daily_login 的 quota 即每日登录赠送积分。
	if benefits, ok := data.(map[string]any)["benefits"].([]any); ok {
		for _, item := range benefits {
			if m, ok := item.(map[string]any); ok && strOf(m["typeCode"]) == "daily_login" {
				dailyQuota = int(numVal(m["quota"]))
				break
			}
		}
	}
	return balance, plan, dailyQuota, nil
}

// QueryMeooEntitlement 调用权益初始化接口：当天首次调用会发放每日登录积分。
func QueryMeooEntitlement(ctx context.Context, cookie string) (MeooGrant, error) {
	var g MeooGrant
	if strings.TrimSpace(cookie) == "" {
		return g, ErrMeooNeedLogin
	}
	_, body, err := DoRequest(ctx, "GET", meooBaseURL+"/api/mc/entitlement/init", meooHeaders(cookie), nil, 2)
	if err != nil {
		return g, fmt.Errorf("查询每日积分失败: %w", err)
	}
	var resp map[string]any
	if err := json.Unmarshal(body, &resp); err != nil {
		return g, fmt.Errorf("解析每日积分响应失败: %w", err)
	}
	if meooNeedLogin(resp) {
		return g, ErrMeooNeedLogin
	}
	if success, ok := resp["success"]; ok && !boolVal(success) {
		return g, fmt.Errorf("每日积分接口失败: %s", strOf(Dig(Dig(resp, "error"), "message")))
	}
	g.Initialized = boolVal(Dig(resp, "initialized"))
	g.Granted = boolVal(Dig(resp, "dailyLoginGranted"))
	g.Amount = int(numVal(Dig(resp, "dailyLoginGrantAmount")))
	g.SkipReason = strOf(Dig(resp, "dailyLoginSkipReason"))
	// 余额与套餐名改从 /entitlement/get 读取：init 自 2026-11 起不再返回 balance。
	// 即使该请求失败也不影响签到结果，只是界面积分暂时显示为上次快照。
	if balance, plan, quota, ierr := QueryMeooEntitlementInfo(ctx, cookie); ierr == nil {
		g.Balance = balance
		g.Plan = plan
		g.DailyQuota = quota
	}
	// init 的 dailyLoginGrantAmount 在「当天已发放」时为 null；补上额度供界面展示今日积分。
	// Granted 保持 false（本次未新发放），Checkin 会归一化为 already。
	if !g.Granted && g.SkipReason == "ALREADY_GRANTED_TODAY" && g.Amount <= 0 && g.DailyQuota > 0 {
		g.Amount = g.DailyQuota
	}
	return g, nil
}

// meooCreditFromGrant 把接口结果转成积分快照；保留为内部薄封装。
func meooCreditFromGrant(g MeooGrant) MeooCreditState { return g.CreditState() }

// saveMeooGrant 写入积分快照；失败只影响界面展示，不影响签到结果。
func saveMeooGrant(g MeooGrant) {
	_ = SaveMeooCreditState(meooCreditFromGrant(g))
}

// firstNonEmpty 返回第一个非空字符串。
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// minInt 返回两个整数中较小的一个。
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// MeooAdapter 实现秒悟的每日登录积分「签到」。
type MeooAdapter struct{ name string }

// NewMeooAdapter 创建秒悟签到适配器。
func NewMeooAdapter() *MeooAdapter { return &MeooAdapter{name: MeooProductName} }

// Name 返回产品展示名。
func (m *MeooAdapter) Name() string { return m.name }

// Kind 返回所需凭据类型（Web Cookie）。
func (m *MeooAdapter) Kind() CredKind { return CredCookie }

// Domain 返回 web 登录域 meoo.com。
func (m *MeooAdapter) Domain() string { return "meoo.com" }

// ResolveCred 从保存的 web 会话读取 cookie 与用户信息。
func (m *MeooAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	sess, err := LoadMeooWebSession()
	if err != nil {
		// 没有登录态是正常状态：让引擎记 skipped，而不是把它当成签到失败。
		return Auth{}, nil
	}
	u, _ := LoadMeooUser()
	acct := AccountInfo{
		LoggedIn: true,
		Name:     firstNonEmpty(u.Name, u.Nickname, u.UserID),
		UID:      firstNonEmpty(u.UserID, u.OpenID),
		Email:    u.Email,
		Phone:    u.Phone,
		Avatar:   u.Avatar,
		Note:     firstNonEmpty(u.Plan, u.Note, "秒悟 Web 登录"),
	}
	return Auth{
		Cookies: []Cookie{{Name: "Cookie", Value: sess.Cookie, Domain: "meoo.com", Path: "/"}},
		Token:   sess.Cookie,
		Extra:   map[string]string{"meoo_cookie": sess.Cookie},
		Account: acct,
	}, nil
}

// Checkin 触发秒悟每日登录积分发放，并把结果归一化为 Result。
func (m *MeooAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	cookie := meooCookieOf(auth)
	if cookie == "" {
		return Result{Product: m.name, Status: StatusSkipped, Message: "未找到秒悟 Web 登录态"}, nil
	}
	// 顺带刷新用户信息；失败不影响签到主流程。
	if _, err := QueryMeooUser(ctx, cookie); errors.Is(err, ErrMeooNeedLogin) {
		return Result{Product: m.name, Status: StatusError,
			Message: "秒悟 Web 登录态失效，请重新登录", NeedsAttention: true}, nil
	}
	grant, err := QueryMeooEntitlement(ctx, cookie)
	if err != nil {
		msg := err.Error()
		attention := errors.Is(err, ErrMeooNeedLogin)
		return Result{Product: m.name, Status: StatusError, Message: msg, NeedsAttention: attention}, nil
	}
	saveMeooGrant(grant)
	if grant.Granted && grant.Amount > 0 {
		return Result{Product: m.name, Status: StatusSuccess, Points: grant.Amount,
			Message: fmt.Sprintf("每日登录积分已到账 %d；余额 %s", grant.Amount, grant.Balance)}, nil
	}
	return Result{Product: m.name, Status: StatusAlready,
		Message: fmt.Sprintf("今日已领取每日登录积分；余额 %s", grant.Balance)}, nil
}
