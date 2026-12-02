package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// WPS 灵犀每日签到（Web 登录，手机号/WPS 账号）。
//
// 凭据：通用 web 会话中的 wps_sid cookie。
//
// 协议（2026-11 从客户端 app.asar 逆向确认）：
//
//	GET  /api/public/v1/tasks?date=YYYY-MM-DD
//	     -> { result:"ok", data:{ tasks:[...], total_claimed_credits:N } }
//	POST /api/public/v1/tasks/daily_check_in/claim?date=YYYY-MM-DD
//	     -> { result:"ok", data:{ extra:{ today_reward }, total_claimed_credits:N } }
//
// 签到任务的 task_key 固定为 "daily_check_in"，type 为 "daily"。
// **签到状态不在 task 上**，而在 task.extra.check_in_days[] 里：
//   extra.today_day        今天对应第几天
//   extra.check_in_days[]  { day, status }，status: "available" 可签 / "claimed" 已签
// 连签奖励：前 6 天各 100 智点，第 7 天 200。
//
// 响应信封是 { result:"ok", data:{...} }，不是 code/success 那套；
// 未登录时返回 { result:"UserUnauthorized", v7code:401020001 }。

const (
	lingxiSite        = "lingxi"
	LingxiProductName = "WPS 灵犀"
	lingxiBase        = "https://lingxi.wps.cn"
	// lingxiCheckinTask 是每日签到任务的固定 key（客户端常量 uFe）。
	lingxiCheckinTask = "daily_check_in"
)

// LingxiAdapter 实现 WPS 灵犀签到。
type LingxiAdapter struct{ name string }

// NewLingxiAdapter 创建 WPS 灵犀签到适配器。
func NewLingxiAdapter() *LingxiAdapter { return &LingxiAdapter{name: LingxiProductName} }

// Name 返回产品展示名。
func (l *LingxiAdapter) Name() string { return l.name }

// Kind 返回凭据类型（Web Cookie）。
func (l *LingxiAdapter) Kind() CredKind { return CredCookie }

// Domain 返回登录域。
func (l *LingxiAdapter) Domain() string { return "lingxi.wps.cn" }

// lingxiHeaders 构造请求头。
func lingxiHeaders(cookie string) map[string]string {
	h := map[string]string{
		"Accept":     "application/json",
		"Referer":    lingxiBase + "/",
		"User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
	}
	if cookie != "" {
		h["Cookie"] = cookie
	}
	return h
}

// lingxiResultOK 判断响应是否成功：信封是 { result:"ok", data:{...} }。
func lingxiResultOK(m map[string]any) bool {
	if m == nil {
		return false
	}
	if strings.EqualFold(getStr(m, "result"), "ok") {
		return true
	}
	// 兼容可能存在的其它信封。
	return respOK(m)
}

// lingxiUnauthorized 判断是否登录态失效。
func lingxiUnauthorized(m map[string]any) bool {
	if m == nil {
		return false
	}
	if strings.EqualFold(getStr(m, "result"), "UserUnauthorized") {
		return true
	}
	if getInt(m, "v7code") == 401020001 {
		return true
	}
	return false
}

// lingxiUserInfoURL 是 WPS 账号信息接口。
//
// 注意 base 是 drive.wps.cn 而不是 lingxi.wps.cn：客户端里
// `jT.get("/api/v3/userinfo")` 的实例 baseURL 取的是 DRIVE 枚举
// （drive.wps.cn）。在 lingxi.wps.cn 下请求该路径会 404。
// 返回是顶层对象（没有 data 包装）：{ id, name, avatar, vipinfo:{name,...} }。
const lingxiUserInfoURL = "https://drive.wps.cn/api/v3/userinfo"

// applyLingxiUserinfo 把 userinfo 响应的字段填进账号信息。
//
// 响应是顶层对象：{ id, name, avatar, vipinfo:{ name } }。
// 抽出成函数是为了可单测（ResolveCred 本身要发网络请求）。
func applyLingxiUserinfo(acct *AccountInfo, u map[string]any) {
	if acct == nil || u == nil {
		return
	}
	if name := firstNonEmpty(getStr(u, "name"), getStr(u, "nickname")); name != "" {
		acct.Name = name
	}
	if avatar := getStr(u, "avatar"); avatar != "" {
		acct.Avatar = avatar
	}
	if id := getInt(u, "id"); id > 0 {
		acct.UID = strconv.Itoa(id)
	}
	if vip := asMap(u["vipinfo"]); vip != nil {
		if vn := getStr(vip, "name"); vn != "" {
			acct.Note = "灵犀 Web 登录 · " + vn
		}
	}
}

// ResolveCred 从通用 web 会话读取灵犀 cookie，并补上账号昵称/头像。
func (l *LingxiAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	sess, err := LoadWebSession(lingxiSite)
	if err != nil {
		return Auth{}, nil
	}
	cookie := sess.CookieForHost("lingxi.wps.cn")
	if !strings.Contains(cookie, "wps_sid=") && sess.Cookie == "" {
		return Auth{}, errNeedClient(l.name)
	}
	acct := AccountInfo{LoggedIn: true, Name: "WPS 用户", Note: "灵犀 Web 登录"}
	// 取昵称与头像；失败不影响登录态判定。
	if _, body, err := DoRequest(ctx, "GET", lingxiUserInfoURL, lingxiHeaders(cookie), nil, 1); err == nil {
		var u map[string]any
		if json.Unmarshal(body, &u) == nil {
			applyLingxiUserinfo(&acct, u)
		}
	}
	return Auth{
		Cookies: []Cookie{{Name: "Cookie", Value: cookie, Domain: "lingxi.wps.cn", Path: "/"}},
		Token:   cookie,
		Extra:   map[string]string{"lingxi_cookie": cookie},
		Account: acct,
	}, nil
}

// lingxiCreditsPath 是智点余额接口（客户端「智点详情」页用的同一个）。
const lingxiCreditsPath = "/api/public/v1/credits/balance"

// lingxiTransactionsPath 是智点变动明细，用于统计今日获得。
const lingxiTransactionsPath = "/api/public/v1/credits/transaction/list"

// LingxiCredits 是灵犀智点快照。
type LingxiCredits struct {
	// Total 是当前智点余额（可用额度）。
	// 注意与任务中心的 total_claimed_credits 区分：后者只是「任务累计获得」，
	// 不含消费扣减、也不含其他来源，用它当余额会严重偏低（如 400 vs 真实 2376）。
	Total int
	// Today 是今天获得的智点（只累加 topup，不减消费）。
	Today int
}

// QueryLingxiCredits 读取智点余额与今日获得。
//
// 数据源：
//   - /credits/balance            -> data.total_balance
//   - /credits/transaction/list   -> data.list[] 里今天的 topup 累加
func QueryLingxiCredits(ctx context.Context, cookie string) (LingxiCredits, error) {
	var out LingxiCredits
	if cookie == "" {
		return out, errNeedClient(LingxiProductName)
	}
	h := lingxiHeaders(cookie)

	_, body, err := DoRequest(ctx, "GET", lingxiBase+lingxiCreditsPath, h, nil, 1)
	if err != nil {
		return out, err
	}
	var resp map[string]any
	if json.Unmarshal(body, &resp) != nil {
		return out, fmt.Errorf("解析智点余额失败")
	}
	if lingxiUnauthorized(resp) {
		return out, fmt.Errorf("灵犀登录态失效")
	}
	if !lingxiResultOK(resp) {
		return out, fmt.Errorf("查询智点余额失败: %s", getStr(resp, "hint"))
	}
	if data := asMap(resp["data"]); data != nil {
		out.Total = parseLingxiBalance(data)
	}

	// 今日获得：明细里的 topup（消费是 expense，不计入「今日 +N」）。
	today := time.Now().Format("2006-01-02")
	_, txBody, err := DoRequest(ctx, "GET",
		lingxiBase+lingxiTransactionsPath+"?type=all&include_future=false", h, nil, 1)
	if err == nil {
		var tx map[string]any
		if json.Unmarshal(txBody, &tx) == nil {
			out.Today = sumLingxiTopup(asMap(tx["data"]), today)
		}
	}
	return out, nil
}

// parseLingxiBalance 从余额响应里取可用额度。
// total_balance 是可用余额；缺失时退回 total_bonus + total_purchased。
func parseLingxiBalance(data map[string]any) int {
	if data == nil {
		return 0
	}
	if v := getInt(data, "total_balance"); v > 0 {
		return v
	}
	return getInt(data, "total_bonus") + getInt(data, "total_purchased")
}

// sumLingxiTopup 汇总某天获得的智点。
// 明细里 type 为 "topup" 表示获得、"expense" 表示消费；time 形如
// "2026-11-24T00:35:43+08:00"，按日期前缀过滤。
func sumLingxiTopup(data map[string]any, today string) int {
	if data == nil {
		return 0
	}
	sum := 0
	for _, raw := range asArray(data["list"]) {
		item := asMap(raw)
		if item == nil || !strings.EqualFold(getStr(item, "type"), "topup") {
			continue
		}
		if !strings.HasPrefix(getStr(item, "time"), today) {
			continue
		}
		if amt := getInt(item, "amount"); amt > 0 {
			sum += amt
		}
	}
	return sum
}

// lingxiCheckinState 是从任务列表里解析出的签到状态。
type lingxiCheckinState struct {
	Found  bool   // 是否找到签到任务
	DayNo  int    // 今天是第几天
	Status string // available / claimed
	Reward int    // 今日可得智点
	Total  int    // 累计获得智点
}

// parseLingxiTasks 从任务列表 data 里解析签到状态。
func parseLingxiTasks(data map[string]any) lingxiCheckinState {
	var st lingxiCheckinState
	if data == nil {
		return st
	}
	st.Total = getInt(data, "total_claimed_credits")
	for _, raw := range asArray(data["tasks"]) {
		task := asMap(raw)
		if task == nil || getStr(task, "task_key") != lingxiCheckinTask {
			continue
		}
		st.Found = true
		extra := asMap(task["extra"])
		st.DayNo = getInt(extra, "today_day")
		st.Reward = getInt(task, "reward_amount")
		// 今天那一天的 status 才是真正的签到状态。
		for _, d := range asArray(extra["check_in_days"]) {
			day := asMap(d)
			if day == nil || getInt(day, "day") != st.DayNo {
				continue
			}
			st.Status = getStr(day, "status")
			if reward := getInt(day, "reward_amount"); reward > 0 {
				st.Reward = reward
			}
			break
		}
		break
	}
	return st
}

// Checkin 领取灵犀每日签到智点。
func (l *LingxiAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	cookie := auth.Extra["lingxi_cookie"]
	if cookie == "" {
		cookie = auth.Token
	}
	if cookie == "" {
		return Result{Product: l.name, Status: StatusSkipped, Message: "未找到灵犀登录态"}, nil
	}
	today := time.Now().Format("2006-01-02")
	h := lingxiHeaders(cookie)

	// 1) 取任务列表（带 date，服务端据此计算今天是第几天）。
	_, body, err := DoRequest(ctx, "GET", lingxiBase+"/api/public/v1/tasks?date="+today, h, nil, 2)
	if err != nil {
		return Result{Product: l.name, Status: StatusError, Message: err.Error()}, nil
	}
	var resp map[string]any
	if json.Unmarshal(body, &resp) != nil {
		return Result{Product: l.name, Status: StatusError, Message: "解析灵犀任务列表失败"}, nil
	}
	if lingxiUnauthorized(resp) {
		return Result{Product: l.name, Status: StatusError,
			Message: "灵犀登录态失效，请重新登录", NeedsAttention: true}, nil
	}
	if !lingxiResultOK(resp) {
		return Result{Product: l.name, Status: StatusError,
			Message: fmt.Sprintf("获取任务列表失败: %s", getStr(resp, "hint"))}, nil
	}
	data := asMap(resp["data"])
	st := parseLingxiTasks(data)

	if st.Found && st.Status == "claimed" {
		// 已签到：查一次余额即可。
		msg := fmt.Sprintf("今日已签到（第 %d 天）", st.DayNo)
		if cred, err := QueryLingxiCredits(ctx, cookie); err == nil && cred.Total > 0 {
			msg += fmt.Sprintf("；智点余额 %d", cred.Total)
			saveSimpleCredit(l.name, strconv.Itoa(cred.Total), strconv.Itoa(cred.Today), "")
		}
		return Result{Product: l.name, Status: StatusAlready, Message: msg}, nil
	}
	if st.Found && st.Status != "" && st.Status != "available" {
		return Result{Product: l.name, Status: StatusSkipped,
			Message: fmt.Sprintf("签到状态异常（%s）", st.Status)}, nil
	}

	// 2) 领取今日签到。
	_, claimBody, err := DoRequest(ctx, "POST",
		lingxiBase+"/api/public/v1/tasks/"+lingxiCheckinTask+"/claim?date="+today, h, nil, 1)
	if err != nil {
		return Result{Product: l.name, Status: StatusError, Message: err.Error()}, nil
	}
	var claim map[string]any
	if json.Unmarshal(claimBody, &claim) != nil {
		return Result{Product: l.name, Status: StatusError, Message: "解析领取响应失败"}, nil
	}
	if !lingxiResultOK(claim) {
		hint := firstNonEmpty(getStr(claim, "hint"), getStr(claim, "msg"), "领取失败")
		// 已领取按幂等处理，不算失败。
		if strings.Contains(hint, "已签到") || strings.Contains(hint, "已领取") {
			return Result{Product: l.name, Status: StatusAlready, Message: "今日已签到"}, nil
		}
		return Result{Product: l.name, Status: StatusError, Message: hint}, nil
	}

	cdata := asMap(claim["data"])
	reward := 0
	if extra := asMap(cdata["extra"]); extra != nil {
		reward = getInt(extra, "today_reward")
	}
	if reward <= 0 {
		reward = st.Reward
	}
	total := getInt(cdata, "total_claimed_credits")
	if total <= 0 {
		total = st.Total
	}
	// 领取后重新查一次余额，展示真实可用额度（而不是任务累计值）。
	cred, credErr := QueryLingxiCredits(ctx, cookie)
	msg := fmt.Sprintf("签到成功 +%d 智点", reward)
	if st.DayNo > 0 {
		msg = fmt.Sprintf("签到成功（第 %d 天）+%d 智点", st.DayNo, reward)
	}
	if credErr == nil && cred.Total > 0 {
		msg += fmt.Sprintf("；余额 %d", cred.Total)
		saveSimpleCredit(l.name, strconv.Itoa(cred.Total), strconv.Itoa(cred.Today), "")
	} else if total > 0 {
		// 余额接口取不到时退回任务累计值，至少不空着。
		msg += fmt.Sprintf("；累计 %d", total)
	}
	return Result{Product: l.name, Status: StatusSuccess, Points: reward, Message: msg}, nil
}

var (
	_ CredentialResolver = (*LingxiAdapter)(nil)
	_ Adapter            = (*LingxiAdapter)(nil)
)
