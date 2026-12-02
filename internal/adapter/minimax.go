package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"auto-checkin/internal/crypto"
)

// MiniMax Code（原海螺/MiniMax Agent）每日签到适配器。
//
// 协议来自客户端前端逆向 + 开源实现实测（2026-11）：
//   GET  https://agent.minimaxi.com/minimax-cloud/api/v1/signin/status  查询签到面板
//   POST https://agent.minimaxi.com/minimax-cloud/api/v1/signin/claim   领取今日积分
// 请求需带 x-timestamp / x-signature / yy 三个签名头（算法见 minimaxSignHeaders），
// 以及 Authorization: Bearer <mmoat_ accessToken>。
//
// 凭据来源优先级：
//   1) ~/.minimax/auth/prod/cn/mcode-public/auth.json 的 records[].accessToken（mmoat_，客户端自刷新）
//   2) %APPDATA%/MiniMax/minimax-agent-cn-config.json 提供 user.realUserID
// 积分有效期 30 天；接口幂等（今日已签 status=3 或 code=10001/40001）。

const (
	minimaxHost       = "https://agent.minimax.cn"
	minimaxStatusPath = "/minimax-cloud/api/v1/signin/status"
	minimaxClaimPath  = "/minimax-cloud/api/v1/signin/claim"
	minimaxProduct    = "MiniMax Code"
)

// minimaxSignSecret 与前端签名盐（逆向所得，非用户凭据）。
const minimaxSignSecret = "I*7Cf%WZ#S&%1RlZJ&C2"

// MiniMaxAdapter 实现 MiniMax Code 签到。
type MiniMaxAdapter struct{ name string }

// NewMiniMaxAdapter 创建 MiniMax Code 签到适配器。
func NewMiniMaxAdapter() *MiniMaxAdapter { return &MiniMaxAdapter{name: minimaxProduct} }

// Name 返回产品展示名。
func (m *MiniMaxAdapter) Name() string { return m.name }

// Kind 返回凭据类型（桌面端令牌）。
func (m *MiniMaxAdapter) Kind() CredKind { return CredDesktopToken }

// Domain 返回空字符串（桌面端令牌不绑定 cookie 域）。
func (m *MiniMaxAdapter) Domain() string { return "" }

// minimaxAuthPath 返回新版 OAuth 凭据文件路径。
func minimaxAuthPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".minimax", "auth", "prod", "cn", "mcode-public", "auth.json")
}

// minimaxConfigPath 返回客户端配置文件路径（提供 uid）。
func minimaxConfigPath() string {
	appdata := os.Getenv("APPDATA")
	if appdata == "" {
		return ""
	}
	return filepath.Join(appdata, "MiniMax", "minimax-agent-cn-config.json")
}

// ResolveCred 从本机 MiniMax 客户端登录态读取 token 与 uid。
func (m *MiniMaxAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	// 1) token（同时记录过期时间，供界面提前提示）
	token := ""
	var expMs int64
	if p := minimaxAuthPath(); p != "" {
		if data, err := os.ReadFile(p); err == nil {
			var store struct {
				Records map[string]struct {
					AccessToken string `json:"accessToken"`
					ExpiresAtMs int64  `json:"expiresAtMs"`
				} `json:"records"`
			}
			if json.Unmarshal(data, &store) == nil {
				var best int64 = -1
				for _, rec := range store.Records {
					if strings.HasPrefix(rec.AccessToken, "mmoat_") && rec.ExpiresAtMs >= best {
						token, best = rec.AccessToken, rec.ExpiresAtMs
					}
				}
				if best > 0 {
					expMs = best
				}
			}
		}
	}

	// 2) uid（realUserID）
	//
	// 实测（2026-11，MiniMax Code 桌面端）：配置文件里真正有账号信息的是
	// sharedUser 节点，user 节点是空对象 {}。旧代码只读 user 会拿到空 uid，
	// 导致整条链路被判成「未登录」。这里两个节点都认，sharedUser 优先。
	uid := ""
	account := AccountInfo{}
	if p := minimaxConfigPath(); p != "" {
		if data, err := os.ReadFile(p); err == nil {
			var cfg struct {
				SharedUser struct {
					RealUserID  string `json:"realUserID"`
					UserID      string `json:"userID"`
					SubUserName string `json:"subUserName"`
					Nickname    string `json:"nickname"`
					AvatarURL   string `json:"avatarUrl"`
				} `json:"sharedUser"`
				User struct {
					RealUserID string `json:"realUserID"`
					UserID     string `json:"userID"`
					Name       string `json:"name"`
					Nickname   string `json:"nickname"`
					AvatarURL  string `json:"avatarUrl"`
				} `json:"user"`
			}
			if json.Unmarshal(data, &cfg) == nil {
				uid = firstNonEmpty(
					cfg.SharedUser.RealUserID, cfg.SharedUser.UserID,
					cfg.User.RealUserID, cfg.User.UserID,
				)
				// subUserName 是子账号名（如 "Allen"），比 user.name 更常出现。
				account.Name = firstNonEmpty(
					cfg.SharedUser.SubUserName, cfg.SharedUser.Nickname,
					cfg.User.Nickname, cfg.User.Name,
				)
				account.Avatar = firstNonEmpty(cfg.SharedUser.AvatarURL, cfg.User.AvatarURL)
			}
		}
	}
	if token == "" || uid == "" {
		return Auth{}, nil
	}
	account.LoggedIn = true
	if account.Name == "" {
		account.Name = "MiniMax 用户 " + uid[:minInt(len(uid), 8)]
	}
	// token 有效期约 24 小时，过期后接口返回 401。这里提前标注，
	// 让界面能直接看出「不是签到失败，是登录态过期了」。
	expired := expMs > 0 && time.Now().UnixMilli() > expMs
	if expired {
		account.Note = "MiniMax Code · 登录态已过期（打开客户端可自动刷新）"
	} else {
		account.Note = "MiniMax Code 桌面端"
	}
	extra := map[string]string{"minimax_uid": uid}
	if expMs > 0 {
		extra["minimax_expires_ms"] = strconv.FormatInt(expMs, 10)
	}
	return Auth{
		Token:   token,
		Extra:   extra,
		Account: account,
	}, nil
}

// minimaxParams 复刻前端签到请求的查询参数（顺序会影响签名）。
func minimaxParams(uid string, nowMs int64) string {
	vals := [][2]string{
		{"device_platform", "web"}, {"biz_id", "3"}, {"app_id", "3001"},
		{"version_code", "22201"}, {"unix", strconv.FormatInt(nowMs, 10)},
		{"timezone_offset", "28800"}, {"is_desktop", "1"}, {"desktop_version", ""},
		{"sys_language", "zh"}, {"lang", "zh"},
		{"uuid", "da1d5085-eb02-44d4-8e97-901604497e62"},
		{"device_id", "51702562"}, {"os_name", "Windows"},
		{"browser_name", "Chrome"}, {"device_memory", "16"}, {"cpu_core_num", "20"},
		{"browser_language", "zh-CN"}, {"browser_platform", "Win32"},
		{"user_id", uid}, {"op_ticket", "undefined"},
		{"screen_width", "1707"}, {"screen_height", "960"}, {"client", "desktop"}, {"timezone_id", "Asia/Shanghai"},
	}
	parts := make([]string, 0, len(vals))
	for _, kv := range vals {
		parts = append(parts, uriComponent(kv[0])+"="+uriComponent(kv[1]))
	}
	return strings.Join(parts, "&")
}

// minimaxHeaders 构造带签名的请求头与完整 URL。
// extra 里的键值会追加到固定参数之后（顺序即签名所用顺序）。
func minimaxHeaders(path, uid, token, method, body string, nowMs int64, extra map[string]string) (string, map[string]string) {
	nowSec := nowMs / 1000
	query := minimaxParams(uid, nowMs)
	// 追加调用方指定参数（如分页）。签名基于最终完整 URL，服务端同样按收到的 URL 校验。
	if len(extra) > 0 {
		keys := make([]string, 0, len(extra))
		for k := range extra {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, uriComponent(k)+"="+uriComponent(extra[k]))
		}
		query += "&" + strings.Join(parts, "&")
	}
	fullPath := path + "?" + query
	bodyStr := ""
	if strings.EqualFold(method, "POST") {
		bodyStr = body
	}
	xSig := md5Hex(strconv.FormatInt(nowSec, 10) + minimaxSignSecret + bodyStr)
	yy := md5Hex(uriComponent(fullPath) + "_" + "{}" + md5Hex(strconv.FormatInt(nowMs, 10)) + "ooui")
	h := map[string]string{
		"yy": yy, "x-timestamp": strconv.FormatInt(nowSec, 10), "x-signature": xSig,
		"origin": "https://agent.minimax.cn", "referer": "https://agent.minimax.cn/",
		"user-agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
	}
	if strings.HasPrefix(token, "mmoat_") {
		h["Authorization"] = "Bearer " + token
	} else {
		h["token"] = token
	}
	if strings.EqualFold(method, "POST") {
		h["content-type"] = "application/json"
	}
	return minimaxHost + fullPath, h
}

// minimaxRequest 发一次带签名的请求。
func minimaxRequest(ctx context.Context, path, uid, token, method, body string) (map[string]any, error) {
	return minimaxRequestExtra(ctx, path, uid, token, method, body, nil)
}

// errMiniMaxUnauthorized 表示 access token 失效（HTTP 401 / invalid access token）。
var errMiniMaxUnauthorized = errors.New("MiniMax access token 已失效")

// minimaxRequestExtra 同 minimaxRequest，但可附加查询参数（分页等）。
func minimaxRequestExtra(ctx context.Context, path, uid, token, method, body string, extra map[string]string) (map[string]any, error) {
	nowMs := time.Now().UnixMilli()
	url, headers := minimaxHeaders(path, uid, token, method, body, nowMs, extra)
	var payload []byte
	if body != "" {
		payload = []byte(body)
	}
	resp, data, err := DoRequest(ctx, method, url, headers, payload, 1)
	if err != nil {
		return nil, err
	}
	// token 失效时接口返回 HTTP 401 + {"error":"invalid access token"}，
	// 既没有 base_resp 也没有 code —— 不显式识别会被误判成「code=0」。
	if resp != nil && resp.StatusCode == 401 {
		return nil, errMiniMaxUnauthorized
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("解析 MiniMax 响应失败: %w", err)
	}
	if strings.Contains(strings.ToLower(getStr(m, "error")), "invalid access token") {
		return nil, errMiniMaxUnauthorized
	}
	return m, nil
}

// minimaxSigninDay 是本轮签到面板里的某一天。
type minimaxSigninDay struct {
	DayNo       int  `json:"day_no"`
	Points      int  `json:"points"`
	BonusPoints int  `json:"bonus_points"`
	Status      int  `json:"status"` // 3=已领取，1=未领取
	IsToday     bool `json:"is_today"`
}

// minimaxSigninPanel 从状态接口的 data 节点解析出签到面板。
//
// 实测返回（2026-11）只有 days 与 scene 两个字段，**没有 total_credits**，
// 所以「累计积分」不能从这里拿；能拿到的是连签天数与今日可得积分。
type minimaxSigninPanel struct {
	Days  []minimaxSigninDay `json:"days"`
	Scene int                `json:"scene"`
}

// parseMinimaxPanel 解析状态接口的 data 节点。
func parseMinimaxPanel(data map[string]any) minimaxSigninPanel {
	var p minimaxSigninPanel
	if data == nil {
		return p
	}
	if raw, ok := data["days"].([]any); ok {
		for _, item := range raw {
			d := asMap(item)
			if d == nil {
				continue
			}
			p.Days = append(p.Days, minimaxSigninDay{
				DayNo:       getInt(d, "day_no"),
				Points:      getInt(d, "points"),
				BonusPoints: getInt(d, "bonus_points"),
				Status:      getInt(d, "status"),
				IsToday:     getBool(d, "is_today"),
			})
		}
	}
	p.Scene = getInt(data, "scene")
	return p
}

// today 返回「今天」那一格，没有则返回零值。
func (p minimaxSigninPanel) today() minimaxSigninDay {
	for _, d := range p.Days {
		if d.IsToday {
			return d
		}
	}
	return minimaxSigninDay{}
}

// signedDays 返回本轮已签到的天数（status==3 的格子数），作为连签天数。
func (p minimaxSigninPanel) signedDays() int {
	n := 0
	for _, d := range p.Days {
		if d.Status == 3 {
			n++
		}
	}
	return n
}

// nextReward 返回今天之后第一个未领取格子的（天数, 积分）。
// 本轮奖励不是每天均等（实测第 4 天是 1,000，其余 400），
// 因此提示「明天 +N」比笼统说「每天 400」更有用；本轮签满后返回 (0, 0)。
func (p minimaxSigninPanel) nextReward(afterDay int) (int, int) {
	for _, d := range p.Days {
		if d.DayNo > afterDay && d.Status != 3 {
			return d.DayNo, d.Points
		}
	}
	return 0, 0
}

// minimaxGrantMessage 组装领取成功的文案，并附上下一天的奖励提示。
//
// 本轮奖励并不均等（实测第 4 天是 1,000，其余 400），
// 只报「今天 +400」会让用户误以为每天都一样。
func minimaxGrantMessage(p minimaxSigninPanel, dayNo, points int) string {
	msg := fmt.Sprintf("签到成功，第 %d 天 +%d 积分", dayNo, points)
	if nd, np := p.nextReward(dayNo); np > 0 {
		msg += fmt.Sprintf("；第 %d 天 +%d", nd, np)
	}
	return msg
}

// Checkin 查询 MiniMax 签到状态，可领取时才领取。
func (m *MiniMaxAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	token := auth.Token
	uid := auth.Extra["minimax_uid"]
	if token == "" || uid == "" {
		return Result{Product: m.name, Status: StatusSkipped, Message: "未找到 MiniMax 登录态"}, nil
	}
	// token 过期就别再打接口了：直接给出可执行的指引。
	// 有效期约 24 小时，客户端启动时会自动刷新。
	if exp := auth.Extra["minimax_expires_ms"]; exp != "" {
		if ms, perr := strconv.ParseInt(exp, 10, 64); perr == nil && ms > 0 && time.Now().UnixMilli() > ms {
			when := time.UnixMilli(ms).Format("01-02 15:04")
			return Result{Product: m.name, Status: StatusError,
				Message:        fmt.Sprintf("登录态已过期（%s 到期）。打开 MiniMax Code 客户端会自动刷新，刷新后再签到即可", when),
				NeedsAttention: true}, nil
		}
	}

	status, err := minimaxRequest(ctx, minimaxStatusPath, uid, token, "GET", "")
	if err != nil {
		return m.wrapErr(err), nil
	}
	// 成功码在 base_resp.status_code 里（不是顶层 code）。
	if !respOK(status) {
		code := baseStatusCode(status)
		if code != 0 {
			msg := baseStatusMsg(status)
			if isMiniMaxAuthErr(code) {
				return Result{Product: m.name, Status: StatusError,
					Message:        fmt.Sprintf("登录态已失效，请重新打开 MiniMax Code 登录（code=%d %s）", code, msg),
					NeedsAttention: true}, nil
			}
			return Result{Product: m.name, Status: StatusError,
				Message: fmt.Sprintf("查询签到状态失败 code=%d %s", code, msg)}, nil
		}
	}
	data := asMap(status["data"])
	panel := parseMinimaxPanel(data)
	today := panel.today()

	// status==3 表示今日已领取。
	if today.Status == 3 {
		msg := fmt.Sprintf("今日已签到（本轮第 %d 天，今日 +%d 积分", today.DayNo, today.Points)
		if nd, np := panel.nextReward(today.DayNo); np > 0 {
			msg += fmt.Sprintf("；第 %d 天 +%d", nd, np)
		}
		return Result{Product: m.name, Status: StatusAlready,
			Streak:  panel.signedDays(),
			Message: msg + "）"}, nil
	}

	claim, err := minimaxRequest(ctx, minimaxClaimPath, uid, token, "POST", "{}")
	if err != nil {
		return m.wrapErr(err), nil
	}
	if respOK(claim) {
		grant := asMap(claim["data"])
		points := getInt(grant, "points")
		if points <= 0 {
			points = today.Points
		}
		dayNo := getInt(grant, "day_no")
		if dayNo <= 0 {
			dayNo = today.DayNo
		}
		return Result{Product: m.name, Status: StatusSuccess, Points: points,
			Streak:  panel.signedDays(),
			Message: minimaxGrantMessage(panel, dayNo, points)}, nil
	}

	code := baseStatusCode(claim)
	msg := baseStatusMsg(claim)
	if code == 10001 || code == 40001 || strings.Contains(msg, "已签到") || strings.Contains(msg, "已经") {
		return Result{Product: m.name, Status: StatusAlready, Streak: panel.signedDays(),
			Message: "今日已签到"}, nil
	}
	return Result{Product: m.name, Status: StatusError,
		Message: fmt.Sprintf("签到失败 code=%d %s", code, msg)}, nil
}

// wrapErr 把底层错误转成用户能直接照做的提示。
//
// 关键：token 失效时接口返回 HTTP 401 + {"error":"invalid access token"}，
// 这种响应既没有 base_resp.status_code 也没有顶层 code，若不单独识别，
// 会被下游当成「签到失败 code=0」，让用户完全看不出真实原因。
func (m *MiniMaxAdapter) wrapErr(err error) Result {
	if errors.Is(err, errMiniMaxUnauthorized) {
		return Result{Product: m.name, Status: StatusError,
			Message:        "登录态已失效，请打开 MiniMax Code 客户端（启动会自动刷新登录态），刷新后点「立即签到」重试",
			NeedsAttention: true}
	}
	return Result{Product: m.name, Status: StatusError, Message: err.Error()}
}

// isMiniMaxAuthErr 判断错误码是否属于「登录态失效」。
// 401/403 是标准语义；42001/10002 等为业务侧 token 失效码（保守起见只覆盖已知值）。
func isMiniMaxAuthErr(code int) bool {
	switch code {
	case 401, 403, 10002, 42001:
		return true
	}
	return false
}

// ---------------------------------------------------------------- 积分（用量）

// minimaxCreditPath 是积分明细接口（客户端「用量」页用的同一接口）。
// GET，参数 page_number / page_size / include_expired。
const minimaxCreditPath = "/minimax-cloud/api/v1/credit/details"

// minimaxCreditDetail 是一条积分发放记录。
// 金额字段是字符串（"400.00"），不是数字，必须按 float 解析。
type minimaxCreditDetail struct {
	ConsumedAmount  string `json:"consumed_amount"`
	CreditType      int    `json:"credit_type"`
	ExpireAtMs      int64  `json:"expire_at_ms"`
	GrantedAmount   string `json:"granted_amount"`
	GrantedAtMs     int64  `json:"granted_at_ms"`
	RemainingAmount string `json:"remaining_amount"`
}

// MiniMaxCreditInfo 是 MiniMax 的积分快照。
type MiniMaxCreditInfo struct {
	// Total 是未过期明细的剩余积分之和（客户端「可用积分」）。
	Total string
	// Today 是今天发放的积分之和。
	Today string
	// Streak 是签到面板里的连签天数。
	Streak int
	// Signins 是明细里的签到记录（真实到账时间）。
	//
	// 与签到历史的分工：Checkin 的结果只反映「本轮检查」，应用没运行时
	// 那一天就没有记录；而明细是平台侧的权威事实，能补上应用没运行、
	// 或还没对接时用户自己在客户端签到的那些天。
	Signins []SigninRecord
	// ExpireAtMs 是最近一笔尚未过期积分的到期时间（毫秒）。
	// 平台规则是「到账后 30 天」，但每笔 independently 到期，接口里的
	// expire_at_ms 才是权威值，用它做倒计时比按签到日推算准确。
	ExpireAtMs int64
}

// miniMaxSigninCreditType 是积分明细里「签到」的来源类型。
// 客户端「积分明细」页把 credit_type=2 显示为「类别：签到」。
const miniMaxSigninCreditType = 2

// SigninRecord 是平台侧记录的一次签到事实（来自积分明细）。
//
// 与 Result 的区别：Result 描述「本轮检查的结果」，SigninRecord 描述
// 「平台上确实发生过的一次发放」，时间是真实的到账时间。
type SigninRecord struct {
	Date   string // 2006-01-02
	Time   string // 15:04
	Points int
}

// sumMiniMaxSignins 从积分明细里挑出签到类记录，按日期聚合后倒序返回。
//
// 同一天一般只有一条；若出现多条（例如重试导致的重复发放），合并成一条并
// 累计积分，时间取最早的那次到账。
func sumMiniMaxSignins(details []minimaxCreditDetail) []SigninRecord {
	byDate := map[string]SigninRecord{}
	for _, d := range details {
		if d.CreditType != miniMaxSigninCreditType || d.GrantedAtMs <= 0 {
			continue
		}
		t := time.UnixMilli(d.GrantedAtMs)
		date := t.Format("2006-01-02")
		hhmm := t.Format("15:04")
		points := int(parseAmount(d.GrantedAmount))
		if prev, ok := byDate[date]; ok {
			prev.Points += points
			if hhmm < prev.Time {
				prev.Time = hhmm
			}
			byDate[date] = prev
			continue
		}
		byDate[date] = SigninRecord{Date: date, Time: hhmm, Points: points}
	}
	out := make([]SigninRecord, 0, len(byDate))
	for _, r := range byDate {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date > out[j].Date })
	return out
}

// QueryMiniMaxCredits 读取积分余额与今日所得。
//
// 数据源：
//   - /credit/details 明细（余额 = 未过期条目 remaining_amount 之和）
//   - /signin/status 面板（连签天数，失败不影响余额）
//
// 只统计 expire_at_ms 未过期的明细：接口传 include_expired=true 是为了拿到
// 完整流水，但过期积分不能算进可用余额。
func QueryMiniMaxCredits(ctx context.Context, uid, token string) (MiniMaxCreditInfo, error) {
	var info MiniMaxCreditInfo
	if uid == "" || token == "" {
		return info, errors.New("MiniMax 登录态缺失")
	}

	const pageSize = 100
	var all []minimaxCreditDetail
	totalCount := -1
	for page := 1; page <= 20; page++ {
		m, err := minimaxRequestExtra(ctx, minimaxCreditPath, uid, token, "GET", "", map[string]string{
			"page_number":     strconv.Itoa(page),
			"page_size":       strconv.Itoa(pageSize),
			"include_expired": "true",
		})
		if err != nil {
			return info, err
		}
		if !respOK(m) {
			code := baseStatusCode(m)
			if isMiniMaxAuthErr(code) {
				return info, fmt.Errorf("登录态已失效（code=%d）", code)
			}
			return info, fmt.Errorf("查询积分失败 code=%d %s", code, baseStatusMsg(m))
		}
		if c, ok := m["total_count"]; ok {
			totalCount = int(numOrZero(c))
		}
		batch := parseMiniMaxCredits(m["details"])
		all = append(all, batch...)
		// 已经取全（或本页为空）就停。
		if len(batch) == 0 || (totalCount >= 0 && len(all) >= totalCount) || len(batch) < pageSize {
			break
		}
	}

	now := time.Now()
	total, today := sumMiniMaxCredits(all, now)
	info.Total = formatCreditAmount(total)
	info.Today = formatCreditAmount(today)
	info.Signins = sumMiniMaxSignins(all)

	// 最早到期的那一笔未过期积分：用于界面倒计时与「尽快使用」提醒。
	nowMs := now.UnixMilli()
	for _, d := range all {
		if d.ExpireAtMs <= nowMs || parseAmount(d.RemainingAmount) <= 0 {
			continue
		}
		if info.ExpireAtMs == 0 || d.ExpireAtMs < info.ExpireAtMs {
			info.ExpireAtMs = d.ExpireAtMs
		}
	}

	// 连签天数：面板接口失败不算整体失败，余额仍然可用。
	if st, err := minimaxRequest(ctx, minimaxStatusPath, uid, token, "GET", ""); err == nil && respOK(st) {
		panel := parseMinimaxPanel(asMap(st["data"]))
		info.Streak = panel.signedDays()
	}
	return info, nil
}

// parseMiniMaxCredits 把接口返回的 details 数组解析成结构体列表。
func parseMiniMaxCredits(v any) []minimaxCreditDetail {
	items, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]minimaxCreditDetail, 0, len(items))
	for _, it := range items {
		m := asMap(it)
		if m == nil {
			continue
		}
		out = append(out, minimaxCreditDetail{
			ConsumedAmount:  getStr(m, "consumed_amount"),
			CreditType:      getInt(m, "credit_type"),
			ExpireAtMs:      int64(numOrZero(m["expire_at_ms"])),
			GrantedAmount:   getStr(m, "granted_amount"),
			GrantedAtMs:     int64(numOrZero(m["granted_at_ms"])),
			RemainingAmount: getStr(m, "remaining_amount"),
		})
	}
	return out
}

// sumMiniMaxCredits 汇总可用余额与今日所得。
// 已过期（expire_at_ms 早于当前时间）的明细不计入余额。
func sumMiniMaxCredits(details []minimaxCreditDetail, now time.Time) (total, today float64) {
	nowMs := now.UnixMilli()
	// 今日零点（本地时区）起的毫秒时间戳。
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).UnixMilli()
	for _, d := range details {
		if d.ExpireAtMs > 0 && d.ExpireAtMs <= nowMs {
			continue // 已过期
		}
		total += parseAmount(d.RemainingAmount)
		if d.GrantedAtMs >= dayStart && d.GrantedAtMs <= nowMs {
			today += parseAmount(d.GrantedAmount)
		}
	}
	return total, today
}

// parseAmount 解析 "400.00" 形式的金额。
func parseAmount(s string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return f
}

// numOrZero 把任意 JSON 数值转成 float64。
func numOrZero(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case int:
		return float64(x)
	case int64:
		return float64(x)
	case string:
		f, _ := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f
	default:
		return 0
	}
}

// formatCreditAmount 把积分格式化成展示用字符串：
// 整数不带小数点（800），有小数最多保留两位（12.5）。
func formatCreditAmount(f float64) string {
	if f == 0 {
		return ""
	}
	if f == float64(int64(f)) {
		return strconv.FormatInt(int64(f), 10)
	}
	return strconv.FormatFloat(f, 'f', 2, 64)
}

// 编译期接口检查。
var (
	_ CredentialResolver = (*MiniMaxAdapter)(nil)
	_ Adapter            = (*MiniMaxAdapter)(nil)
	_                    = errors.New
	_                    = crypto.DPAPIUnprotect
)
