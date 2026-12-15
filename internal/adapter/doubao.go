package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// 豆包（个人版）每日签到领额度（Web 登录，手机号/二维码登录 www.doubao.com）。
//
// 机制与常见的「签到按钮」不同（2026-12 逆向 + 多源交叉确认）：
//   - 活动组由 /alice/user/launch 识别；实测浏览器登录账号的 launch 里
//     campaign_group_code 为空，但固定组 pc_incentive_task_mvp_v3 可直接查到任务。
//   - 任务面板 POST /alice/ug/campaign/v3/detail/，body 带 campaign_group_code，
//     data.tasks[] 里 campaign_code == "daily_signin" 的任务带 daily_checkin：
//     checked_in_today / continuous_days / reward.reward_amount。
//   - 领取 POST /alice/ug/campaign/landing/checkin，body {}；重复调用返回
//     idempotent:true；领取后必须回读 detail 的 checked_in_today=true 才算成功。
//
// 关键坑：
//   - 活动页「仅支持在豆包电脑版参与」靠 UA 里的 SamanthaDoubao 子串判定，
//     普通浏览器 UA 会被拦截，因此请求头必须是桌面端 UA。
//   - 710012001 = 登录已过期；710010702 = 账号没有签到活动（工作版/企业版，
//     或需要官方活动页 SDK 的 biz_params，不能伪造）。两者都不是网络故障。
//   - 工作版（com.work.pc.doubao）/飞书企业号没有签到：cookie 含
//     feishu_dpop_keypair 或 has_biz_token 可提前识别，避免误报。
//
// 幂等：detail.checked_in_today=true 直接 already；不重复提交领取。

const (
	doubaoSite        = "doubao"
	DoubaoProductName = "豆包"
	doubaoBase        = "https://www.doubao.com"
	// doubaoGroupCode 是签到活动组固定值；launch 拿不到时用它兜底。
	doubaoGroupCode = "pc_incentive_task_mvp_v3"
	// doubaoDesktopUA 必须带 SamanthaDoubao，否则活动页判为「非电脑版」。
	doubaoDesktopUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
		"(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 SamanthaDoubao/2.33.5"
	// 豆包业务码。
	doubaoCodeExpired  = 710012001 // 登录态过期
	doubaoCodeNoTask   = 710010702 // 无可领签到（工作版 / 需官方活动页 SDK）
)

// DoubaoAdapter 实现豆包个人版签到。
type DoubaoAdapter struct{ name string }

// NewDoubaoAdapter 创建豆包签到适配器。
func NewDoubaoAdapter() *DoubaoAdapter { return &DoubaoAdapter{name: DoubaoProductName} }

// Name 返回产品展示名。
func (d *DoubaoAdapter) Name() string { return d.name }

// Kind 返回凭据类型（Web Cookie）。
func (d *DoubaoAdapter) Kind() CredKind { return CredCookie }

// Domain 返回登录域。
func (d *DoubaoAdapter) Domain() string { return "doubao.com" }

// WebSessionSite 返回该适配器对应的 web 登录站点标识。
func (d *DoubaoAdapter) WebSessionSite() string { return doubaoSite }

// doubaoHeaders 构造桌面端请求头。UA 里的 SamanthaDoubao 是活动页硬性判据。
func doubaoHeaders(cookie string) map[string]string {
	h := map[string]string{
		"Accept":       "application/json",
		"Content-Type": "application/json",
		"Origin":       doubaoBase,
		"Referer":      doubaoBase + "/pc/agent-explore",
		"User-Agent":   doubaoDesktopUA,
	}
	if cookie != "" {
		h["Cookie"] = cookie
	}
	return h
}

// doubaoCookieValue 从完整 cookie 串里取某个键的值。
func doubaoCookieValue(cookie, name string) string {
	for _, part := range strings.Split(cookie, ";") {
		part = strings.TrimSpace(part)
		if k, v, ok := strings.Cut(part, "="); ok && k == name {
			return v
		}
	}
	return ""
}

// isStaffUser 识别飞书企业号账号。
//
// 关键修正（2026-12-15 实测）：has_biz_token / feishu_dpop_keypair 是豆包
// 统一登录（passport）给**所有**账号都下发的字段，个人版同样带有，不能用
// 它们的「存在」判定工作版——否则个人版被误报「企业版无签到」。
// 真正的判据是 is_staff_user=true（或 has_biz_token 值为 true 且
// is_staff_user 缺失），以及签到接口返回 710010702。这里只用前者做提示，
// 最终以接口为准，避免误伤个人版。
func isStaffUser(cookie string) bool {
	v := strings.ToLower(doubaoCookieValue(cookie, "is_staff_user"))
	if v == "true" || v == "1" {
		return true
	}
	// has_biz_token 为 true 且没有明确的 is_staff_user=false 时才怀疑企业号。
	hasBiz := strings.ToLower(doubaoCookieValue(cookie, "has_biz_token"))
	return (hasBiz == "true" || hasBiz == "1") && v == ""
}

// doubaoLoginCookie 从会话里挑出豆包域 cookie；没有 sessionid 时不算登录。
func doubaoLoginCookie(sess WebSession) string {
	cookie := sess.CookieForHost("doubao.com")
	if strings.TrimSpace(cookie) == "" {
		cookie = sess.Cookie
	}
	if !strings.Contains(cookie, "sessionid=") && !strings.Contains(cookie, "sessionid_ss=") {
		return ""
	}
	return cookie
}

// doubaoProbe 用只读探针校验登录态。该接口不是 chat 接口，不产生会话记录。
func doubaoProbe(ctx context.Context, cookie string) error {
	if strings.TrimSpace(cookie) == "" {
		return errors.New("尚未登录（豆包会话为空）")
	}
	st, body, err := DoRequest(ctx, "POST",
		doubaoBase+"/samantha/user/preference/get", doubaoHeaders(cookie), []byte("{}"), 1)
	if err != nil {
		return fmt.Errorf("校验豆包登录态失败: %w", err)
	}
	if st != nil && st.StatusCode == 401 {
		return errors.New("尚未登录（登录已过期）")
	}
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	switch baseStatusCode(m) {
	case 0:
		return nil
	case doubaoCodeExpired:
		return errors.New("尚未登录（登录已过期）")
	default:
		return fmt.Errorf("尚未登录（code=%d %s）", baseStatusCode(m), baseStatusMsg(m))
	}
}

// ValidateSession 实现 WebSessionValidator：保存会话前真正校验一次登录态。
func (d *DoubaoAdapter) ValidateSession(ctx context.Context, cookie string) error {
	if c := doubaoLoginCookie(WebSession{Cookie: cookie}); c == "" {
		return errors.New("尚未登录（豆包 cookie 缺少 sessionid）")
	}
	return doubaoProbe(ctx, cookie)
}

// ResolveCred 读取通用 web 会话，校验登录态并补账号昵称。
func (d *DoubaoAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	sess, err := LoadWebSession(doubaoSite)
	if err != nil {
		return Auth{}, nil // 未登录走 skipped，不算失败
	}
	cookie := doubaoLoginCookie(sess)
	if cookie == "" {
		return Auth{}, errors.New("未检测到豆包个人版登录态，请点「登录领积分」登录 www.doubao.com")
	}
	if err := doubaoProbe(ctx, cookie); err != nil {
		return Auth{}, err
	}
	acct := AccountInfo{LoggedIn: true, Name: "豆包用户", Note: "个人版 Web 登录"}
	// 昵称取不到不影响签到，失败静默忽略。
	if _, body, e := DoRequest(ctx, "GET",
		doubaoBase+"/passport/account/info/v2/", doubaoHeaders(cookie), nil, 1); e == nil {
		var info map[string]any
		if json.Unmarshal(body, &info) == nil && respOK(info) {
			if n := firstNonEmpty(getStr(info, "nickname"), getStr(info, "name")); n != "" {
				acct.Name = n
			}
		}
	}
	if isStaffUser(cookie) {
		acct.Note = "工作版/企业版（签到接口可能无活动）"
	} else {
		acct.Note = "个人版 Web 登录"
	}
	return Auth{
		Cookies: []Cookie{{Name: "Cookie", Value: cookie, Domain: "doubao.com", Path: "/"}},
		Token:   cookie,
		Extra:   map[string]string{"doubao_cookie": cookie, "source": "website"},
		Account: acct,
	}, nil
}

// doubaoGroupCodes 返回待尝试的活动组代码：固定值优先，launch 的动态值次之。
func doubaoGroupCodes(ctx context.Context, cookie string) []string {
	codes := []string{doubaoGroupCode}
	_, body, err := DoRequest(ctx, "POST", doubaoBase+"/alice/user/launch",
		doubaoHeaders(cookie), []byte("{}"), 1)
	if err != nil {
		return codes
	}
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return codes
	}
	if g := firstNonEmpty(getStr(m, "campaign_group_code"),
		getStr(asMap(Dig(m, "ug_campaign_info")), "campaign_group_code")); g != "" && g != codes[0] {
		codes = append([]string{g}, codes...)
	}
	return codes
}

// doubaoTaskFromDetail 从 detail 响应里找到每日签到任务。
func doubaoTaskFromDetail(root map[string]any) map[string]any {
	data := asMap(root["data"])
	sources := []map[string]any{data, root}
	for _, src := range sources {
		if src == nil {
			continue
		}
		for _, key := range []string{"tasks", "campaigns", "campaign_list", "daily_tasks"} {
			for _, raw := range asArray(src[key]) {
				task := asMap(raw)
				if task == nil {
					continue
				}
				code := strings.ToLower(firstNonEmpty(getStr(task, "campaign_code"),
					getStr(task, "task_code"), getStr(task, "task_kind"), getStr(task, "code")))
				if code == "daily_signin" || code == "daily_checkin" || asMap(task["daily_checkin"]) != nil {
					return task
				}
			}
		}
	}
	return nil
}

// doubaoCheckedToday 判断今日是否已签到。checked_in_today 是权威字段；
// task_status=3 只在权威字段缺失时兜底，不能覆盖明确的 false。
func doubaoCheckedToday(task map[string]any) bool {
	dc := asMap(task["daily_checkin"])
	if _, ok := dc["checked_in_today"]; ok {
		return getBool(dc, "checked_in_today")
	}
	if _, ok := task["checked_in_today"]; ok {
		return getBool(task, "checked_in_today")
	}
	return getInt(task, "task_status") == 3
}

// doubaoTaskReward 取签到奖励额度与连续天数。
func doubaoTaskReward(task map[string]any) (int, int) {
	dc := asMap(task["daily_checkin"])
	reward := asMap(dc["reward"])
	points := getInt(reward, "reward_amount")
	if points <= 0 {
		points = getInt(dc, "reward_amount")
	}
	if points <= 0 {
		points = getInt(task, "reward_amount")
	}
	return points, getInt(dc, "continuous_days")
}

// doubaoDetail 查询任务面板；返回 (任务, 业务码, 错误)。
func doubaoDetail(ctx context.Context, cookie, group string) (map[string]any, int, error) {
	payload, _ := json.Marshal(map[string]string{"campaign_group_code": group})
	st, body, err := DoRequest(ctx, "POST", doubaoBase+"/alice/ug/campaign/v3/detail/",
		doubaoHeaders(cookie), payload, 1)
	if err != nil {
		return nil, 0, err
	}
	if st != nil && st.StatusCode == 401 {
		return nil, 0, errors.New("登录已过期")
	}
	var m map[string]any
	if json.Unmarshal(body, &m) != nil {
		return nil, 0, errors.New("解析签到任务响应失败")
	}
	return m, baseStatusCode(m), nil
}

// doubaoAuthError 把豆包业务码转成面向用户的提示。
func doubaoAuthError(name string, code int) (Result, bool) {
	switch code {
	case doubaoCodeExpired:
		return Result{Product: name, Status: StatusError, NeedsAttention: true,
			Message: "豆包登录态已过期，请重新登录"}, true
	case doubaoCodeNoTask:
		return Result{Product: name, Status: StatusInactive,
			Message: "该账号没有可领的每日签到（工作版/企业版无签到，或需先在豆包电脑版活动页点一次）"}, true
	}
	return Result{}, false
}

// Checkin 领取豆包每日签到额度。
func (d *DoubaoAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	cookie := auth.Extra["doubao_cookie"]
	if strings.TrimSpace(cookie) == "" {
		cookie = auth.Token
	}
	if strings.TrimSpace(cookie) == "" {
		return Result{Product: d.name, Status: StatusSkipped, Message: "未找到豆包登录态"}, nil
	}
	// 不再按 cookie 名称提前判定工作版（个人版也带 has_biz_token /
	// feishu_dpop_keypair，实测会误伤）。一律查签到接口，以接口返回为准。

	// 1) 查今日签到状态（多个活动组逐一尝试）。
	var task map[string]any
	var code int
	for _, group := range doubaoGroupCodes(ctx, cookie) {
		m, c, err := doubaoDetail(ctx, cookie, group)
		if err != nil {
			return Result{Product: d.name, Status: StatusError,
				Message: "查询豆包签到任务失败: " + err.Error()}, nil
		}
		code = c
		if r, ok := doubaoAuthError(d.name, code); ok {
			return r, nil
		}
		task = doubaoTaskFromDetail(m)
		if task != nil {
			break
		}
	}
	if task == nil {
		// 实测（2026-12-15，飞书个人版账号）：
		//   - launch 里 ug_campaign_info.campaign_group_code 为空；
		//   - 带全套客户端 query 参数后 detail 返回 710010702，需官方活动页
		//     SDK 现场生成 biz_params 风控字段，纯 HTTP 无法复现；
		//   - 用真实 cookie + 桌面 UA 打开活动页仍显示「该活动仅支持在豆包
		//     电脑版参与」，唯一按钮是「去下载」——浏览器也进不去；
		//   - 710010702 反复请求会吃掉当天额度，绝不能自动重试。
		// 结论：这是平台机制（签到锁定在豆包电脑版客户端内），不是登录失败，
		// 也不是本工具可自动化的范围。如实说明，不谎报、不重试。
		return Result{Product: d.name, Status: StatusInactive,
			Message: "签到活动仅限豆包电脑版客户端内参与（网页/浏览器均被拦截，本工具无法自动领取）；请在豆包电脑版的「福利/签到」页手动领取，登录态已保留"}, nil
	}
	reward, streak := doubaoTaskReward(task)
	if doubaoCheckedToday(task) {
		msg := "今日已签到"
		if reward > 0 {
			msg = fmt.Sprintf("今日已签到（+%d 额度）", reward)
		}
		if streak > 0 {
			msg += fmt.Sprintf("；连签 %d 天", streak)
		}
		return Result{Product: d.name, Status: StatusAlready, Points: reward, Streak: streak, Message: msg}, nil
	}

	// 2) 领取今日签到（幂等接口，重复调用安全）。
	_, body, err := DoRequest(ctx, "POST", doubaoBase+"/alice/ug/campaign/landing/checkin",
		doubaoHeaders(cookie), []byte("{}"), 1)
	if err != nil {
		return Result{Product: d.name, Status: StatusError,
			Message: "领取豆包签到失败: " + err.Error()}, nil
	}
	var claim map[string]any
	if json.Unmarshal(body, &claim) != nil {
		return Result{Product: d.name, Status: StatusError, Message: "解析领取响应失败"}, nil
	}
	if code := baseStatusCode(claim); code != 0 {
		if r, ok := doubaoAuthError(d.name, code); ok {
			return r, nil
		}
		return Result{Product: d.name, Status: StatusError,
			Message: fmt.Sprintf("领取失败（code=%d %s）", code, baseStatusMsg(claim))}, nil
	}
	if getBool(claim, "idempotent") {
		return Result{Product: d.name, Status: StatusAlready, Points: reward,
			Streak: streak, Message: "今日已签到（重复领取已跳过）"}, nil
	}

	// 3) 回读确认：只有 detail.checked_in_today=true 才算真正到账，不谎报。
	confirmed := false
	for _, group := range doubaoGroupCodes(ctx, cookie) {
		m, c, err := doubaoDetail(ctx, cookie, group)
		if err != nil || c != 0 {
			continue
		}
		if t := doubaoTaskFromDetail(m); t != nil && doubaoCheckedToday(t) {
			confirmed = true
			reward2, streak2 := doubaoTaskReward(t)
			if reward2 > 0 {
				reward = reward2
			}
			if streak2 > 0 {
				streak = streak2
			}
			break
		}
	}
	if !confirmed {
		return Result{Product: d.name, Status: StatusSkipped,
			Message: "已发起领取但任务状态未确认，请打开豆包电脑版活动页确认是否到账"}, nil
	}
	msg := fmt.Sprintf("签到成功")
	if reward > 0 {
		msg = fmt.Sprintf("签到成功 +%d 额度", reward)
	}
	if streak > 0 {
		msg += fmt.Sprintf("；连签 %d 天", streak)
	}
	if reward > 0 {
		saveSimpleCredit(d.name, "", strconv.Itoa(reward), "每日签到额度")
	}
	return Result{Product: d.name, Status: StatusSuccess, Points: reward,
		Streak: streak, Message: msg}, nil
}

var (
	_ CredentialResolver  = (*DoubaoAdapter)(nil)
	_ Adapter             = (*DoubaoAdapter)(nil)
	_ WebSessionValidator = (*DoubaoAdapter)(nil)
)
