package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// 华为码道 CodeArts（devcloud）每日积分签到（Web 登录，手机号+验证码）。
//
// 站点：https://devcloud.cn-north-4.huaweicloud.com/chat/home
// 认证：华为云账号登录（auth.huaweicloud.com），会话落 *.huaweicloud.com。
//
// 协议来自前端 bundle（CodeArtsWorkWeb 126.11.3）逆向 + 网络请求拦截实测：
//
//	GET  /chat/rest/me                                       当前用户
//	GET  /codebaseservice/v1/cloudagent/benefit/tokens/balance  积分余额
//	POST /codebaseservice/v1/cloudagent/benefit/claim           领取福利
//	GET  /codebaseservice/v1/cloudagent/benefit/gateway/config  福利配置
//	POST /PromptCenterService/v1/ops/claim                      活动领取
//	POST /PromptCenterService/v1/ops/lottery/reward             抽奖
//	GET  /PromptCenterService/v1/ops/tasks/conversation?channel=WEB 任务
//
// **只带 Cookie 不够**：所有业务接口都要求额外的请求头（见 huaweiHeaders），
// 其中 cftk 取自 cookie `devclouddevuibjtcftk`（前端 cftk_cookie_key_cf2）。
// 缺这些头时服务端会返回 HTML 登录跳转页而不是 JSON。
const (
	huaweiSite        = "huawei"
	HuaweiProductName = "华为码道"
	huaweiOrigin      = "https://devcloud.cn-north-4.huaweicloud.com"

	// huaweiUserPath 是前端实际使用的用户接口（不是 /snap-manager/v1/sso/user）。
	huaweiUserPath = "/chat/rest/me"
	// huaweiOverviewPath 是积分概览（可用积分在这里，不是 benefit/tokens/balance）。
	//
	// benefit/* 那套接口需要 channel 且当前场景返回 "invalid channel, group not found"，
	// 真正能用的是 snap-manager 的套餐概览：all_credit_package.package_credit_remain。
	huaweiOverviewPath = "/chat/snap-manager/v1/package/overview"
	// huaweiOpsPrefix 是活动/任务/抽奖接口的前缀。
	huaweiOpsPrefix = "/chat/PromptCenterService/v1"
	// huaweiCftkCookie 是 CSRF token 所在 cookie 名。
	huaweiCftkCookie = "devclouddevuibjtcftk"
)

// 活动状态（前端 bundle 定义）：
//
//	ELIGIBLE                        → 可领取
//	CLAIMED / CONFIRMED / CONSUMED  → 已完成
//	SOLD_OUT / WINDOW_ENDED         → 已结束
const (
	huaweiStatusEligible = "ELIGIBLE"
	huaweiCampaignLogin  = "USER_LOGIN"
)

// huaweiStatusDone 判断活动状态是否属于「已完成」。
func huaweiStatusDone(status string) bool {
	switch strings.ToUpper(status) {
	case "CLAIMED", "CONFIRMED", "CONSUMED":
		return true
	}
	return false
}

// HuaweiAdapter 实现华为码道签到。
type HuaweiAdapter struct{ name string }

// NewHuaweiAdapter 创建华为码道签到适配器。
func NewHuaweiAdapter() *HuaweiAdapter { return &HuaweiAdapter{name: HuaweiProductName} }

// Name 返回产品展示名。
func (h *HuaweiAdapter) Name() string { return h.name }

// Kind 返回凭据类型（Web Cookie）。
func (h *HuaweiAdapter) Kind() CredKind { return CredCookie }

// Domain 返回登录域。
func (h *HuaweiAdapter) Domain() string { return "huaweicloud.com" }

// WebSessionSite 返回该适配器对应的 web 登录站点标识。
func (h *HuaweiAdapter) WebSessionSite() string { return huaweiSite }

// huaweiCftk 从 cookie 串里取 CSRF token。
//
// cookie 名形如 devclouddevuibjtcftk（前缀随环境变化），所以先按常见名取，
// 再退回「以 tcftk 结尾」的匹配。
func huaweiCftk(cookie string) string {
	if v := cookieValue(cookie, huaweiCftkCookie); v != "" {
		return v
	}
	for _, part := range strings.Split(cookie, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if ok && strings.HasSuffix(k, "tcftk") && v != "" {
			return v
		}
	}
	return ""
}

// huaweiHeaders 构造请求头。
//
// 这四个头缺一不可（实测：只带 Cookie 会返回 HTML 登录跳转页）：
//
//	Content-Type: application/json
//	x-requested-with: XMLHttpRequest
//	x-codearts-doer-scenario-type: web
//	cftk: <devclouddevuibjtcftk 的值>
func huaweiHeaders(cookie string) map[string]string {
	h := map[string]string{
		"Cookie":                        cookie,
		"Accept":                        "application/json, text/plain, */*",
		"Content-Type":                  "application/json",
		"x-requested-with":              "XMLHttpRequest",
		"x-codearts-doer-scenario-type": "web",
		"Referer":                       huaweiOrigin + "/chat/home",
		"Origin":                        huaweiOrigin,
		"User-Agent":                    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
	}
	if t := huaweiCftk(cookie); t != "" {
		h["cftk"] = t
	}
	return h
}

// ResolveCred 从通用 web 会话读取华为云 cookie。
func (h *HuaweiAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	sess, err := LoadWebSession(huaweiSite)
	if err != nil {
		return Auth{}, nil
	}
	cookie := sess.CookieForHost("devcloud.cn-north-4.huaweicloud.com")
	if strings.TrimSpace(cookie) == "" {
		cookie = sess.CookieForHost("huaweicloud.com")
	}
	if strings.TrimSpace(cookie) == "" {
		cookie = sess.Cookie
	}
	if strings.TrimSpace(cookie) == "" {
		return Auth{}, errNeedHuaweiLogin()
	}

	acct := AccountInfo{Name: "华为云用户", Note: "华为码道 Web 登录"}
	if u, err := h.queryUser(ctx, cookie); err == nil {
		acct.LoggedIn = true
		applyHuaweiUserinfo(&acct, u)
	} else if errors.Is(err, errHuaweiAuth) {
		return Auth{}, errNeedHuaweiLogin()
	}
	// 其他错误（网络抖动等）保持 LoggedIn=false，绝不默认报「已登录」。
	return Auth{
		Cookies: []Cookie{{Name: "Cookie", Value: cookie, Domain: "huaweicloud.com", Path: "/"}},
		Token:   cookie,
		Extra:   map[string]string{"huawei_cookie": cookie},
		Account: acct,
	}, nil
}

var errHuaweiAuth = errors.New("华为云会话无效")

// errNeedHuaweiLogin 返回「需要登录」的提示。
func errNeedHuaweiLogin() error {
	return errors.New("未检测到 华为码道 登录态，请点「登录领积分」用手机号+验证码登录")
}

// huaweiRequest 发一次请求，返回解析后的 JSON 与 HTTP 状态码。
//
// 关键判定：未登录时服务端返回的是 **HTML 登录跳转页**（HTTP 200），
// 不是 401。所以必须先看响应体是不是 HTML，否则会被当成「请求成功但字段为空」，
// 导致「明明没登录却显示已登录」。
func huaweiRequest(ctx context.Context, cookie, method, path string, body []byte) (map[string]any, int, error) {
	resp, data, err := DoRequest(ctx, method, huaweiOrigin+path, huaweiHeaders(cookie), body, 1)
	if err != nil {
		return nil, 0, err
	}
	code := 0
	if resp != nil {
		code = resp.StatusCode
	}
	trimmed := strings.TrimSpace(string(data))
	if code == 401 || code == 403 {
		return nil, code, errHuaweiAuth
	}
	if strings.HasPrefix(trimmed, "<") {
		// HTML 跳转页 = 会话无效（缺 cftk 头或缺登录态）。
		return nil, code, errHuaweiAuth
	}
	var m map[string]any
	if trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
			return nil, code, fmt.Errorf("解析响应失败：%w", err)
		}
	}
	return m, code, nil
}

// queryUser 读取当前用户信息（同时用于验证登录态）。
func (h *HuaweiAdapter) queryUser(ctx context.Context, cookie string) (map[string]any, error) {
	m, code, err := huaweiRequest(ctx, cookie, "GET", huaweiUserPath, nil)
	if err != nil {
		return nil, err
	}
	if code != 200 {
		return nil, fmt.Errorf("查询用户失败：HTTP %d", code)
	}
	if m == nil {
		// 华为云 WAF 对失效会话返回「200 + 空 body + 刷新 cftk」，
		// 不是 HTML 也不是 401。已登录时该接口必返回用户 JSON。
		// 空 body 必须判定为会话无效，否则会误报「已登录」。
		return nil, errHuaweiAuth
	}
	// 业务层可能再包一层 data。
	if d := asMap(m["data"]); d != nil {
		return d, nil
	}
	return m, nil
}

// applyHuaweiUserinfo 填充账号昵称/UID。
//
// 字段名待实测收敛，这里按常见写法兜住。
func applyHuaweiUserinfo(a *AccountInfo, u map[string]any) {
	if a == nil || u == nil {
		return
	}
	if n := firstNonEmpty(
		getStr(u, "userName"), getStr(u, "domainName"), getStr(u, "name"),
		getStr(u, "nickName"), getStr(u, "user_name"),
	); n != "" {
		a.Name = n
	}
	if id := firstNonEmpty(
		getStr(u, "userId"), getStr(u, "IAMUserId"), getStr(u, "id"),
	); id != "" {
		a.UID = id
	}
	a.Email = getStr(u, "email")
}

// ValidateSession 校验 web 会话是否真的登录成功。
func (h *HuaweiAdapter) ValidateSession(ctx context.Context, cookie string) error {
	if strings.TrimSpace(cookie) == "" {
		return errors.New("会话为空")
	}
	_, err := h.queryUser(ctx, cookie)
	if err != nil {
		if errors.Is(err, errHuaweiAuth) {
			return errors.New("尚未登录（华为云会话无效）")
		}
		return err
	}
	return nil
}

// huaweiCampaign 是「每日签到领积分」活动的当前状态。
// 协议来自前端 bundle 逆向（PromptCenterService/v1/ops/*）。
type huaweiCampaign struct {
	CampaignID string
	Status     string
	Amount     int
	Claimable  bool
}

// Checkin 查询今日签到状态、必要时自动领取，并返回积分余额。
//
// 华为码道每日积分走 PromptCenterService 活动：
//   1. ops/delivery 读 USER_LOGIN 活动状态；
//   2. ELIGIBLE（可领未领）时调 ops/claim + ops/confirm 自动领取；
//   3. 二次读 delivery 确认到账，snap-manager/overview 读权威余额。
//
// 注意：claim 对「今日已领」会返回 code 40001（尚未到达权益刷新时间），这是
// 幂等保护而非失败——遇到它时重新读状态即可，不谎报领取失败。
func (h *HuaweiAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	cookie := auth.Extra["huawei_cookie"]
	if strings.TrimSpace(cookie) == "" {
		return Result{Product: h.name, Status: StatusSkipped, Message: "未找到华为码道登录态"}, nil
	}

	balance, err := h.queryBalance(ctx, cookie)
	if err != nil {
		if errors.Is(err, errHuaweiAuth) {
			return Result{Product: h.name, Status: StatusError, NeedsAttention: true,
				Message: "登录态已失效，请点「登录领积分」用手机号+验证码重新登录"}, nil
		}
		return Result{Product: h.name, Status: StatusError,
			Message: "查询积分失败：" + err.Error()}, nil
	}

	camp, dErr := h.queryDailyCampaign(ctx, cookie)
	if dErr != nil && !errors.Is(dErr, errHuaweiAuth) {
		// 活动状态读不到不影响余额展示，只是无法判断今日是否已领。
		camp = huaweiCampaign{}
	}

	// 可领取 → 自动领取，然后二次确认状态。
	claimedNow := false
	var claimErr error
	if strings.EqualFold(camp.Status, huaweiStatusEligible) && camp.CampaignID != "" {
		// 先补报当日 user.login 事件：前端在登录时会调 ops/events/trigger，
		// 服务端据此判定「今日已登录」；只复用旧会话时该事件可能缺失，
		// 领取会返回 40001「尚未到达权益刷新时间」——这才是反复领不到的真因。
		h.reportLoginEvent(ctx, cookie)
		claimErr = h.claimDaily(ctx, cookie, camp.CampaignID)
		if claimErr == nil {
			claimedNow = true
			// 领取→到账有 1~2 秒传播延迟，最多再看两次，避免过早判定「待领取」。
			for i := 0; i < 3; i++ {
				if fresh, ferr := h.queryDailyCampaign(ctx, cookie); ferr == nil {
					camp = fresh
					if huaweiStatusDone(camp.Status) {
						break
					}
				}
				if i < 2 {
					time.Sleep(1500 * time.Millisecond)
				}
			}
			// 刷新余额。
			if b, berr := h.queryBalance(ctx, cookie); berr == nil && b != "" {
				balance = b
			}
		}
	}

	msg := "已登录华为码道"
	if balance != "" {
		msg += fmt.Sprintf("；当前积分 %s", balance)
		saveSimpleCredit(h.name, balance, "", "")
	}

	switch {
	case huaweiStatusDone(camp.Status):
		// CONFIRMED / CLAIMED / CONSUMED：今日积分已到账。
		if claimedNow {
			if camp.Amount > 0 {
				msg = fmt.Sprintf("签到成功 +%d 积分", camp.Amount)
			} else {
				msg = "签到成功"
			}
			if balance != "" {
				msg += fmt.Sprintf("；当前积分 %s", balance)
			}
			return Result{Product: h.name, Status: StatusSuccess, Points: camp.Amount, Message: msg}, nil
		}
		if camp.Amount > 0 {
			msg = fmt.Sprintf("今日已签到 +%d 积分", camp.Amount)
		} else {
			msg = "今日已签到"
		}
		if balance != "" {
			msg += fmt.Sprintf("；当前积分 %s", balance)
		}
		return Result{Product: h.name, Status: StatusAlready, Message: msg}, nil
	case strings.EqualFold(camp.Status, huaweiStatusEligible):
		// 仍是可领取：区分「权益未刷新（业务常态）」与「领取被拒（需关注）」。
		if errors.Is(claimErr, errHuaweiNotReady) || claimErr == nil {
			msg += "；今日积分暂未到刷新时间（24 小时滚动窗口），软件会每 10 分钟自动重试"
			return Result{Product: h.name, Status: StatusInactive, Message: msg}, nil
		}
		return Result{Product: h.name, Status: StatusError, NeedsAttention: true,
			Message: msg + "；领取失败：" + claimErr.Error()}, nil
	default:
		return Result{Product: h.name, Status: StatusInactive, Message: msg}, nil
	}
}

// queryDailyCampaign 读「每日签到领100积分」(USER_LOGIN) 活动的状态、额度和 campaignId。
// 活动不存在时返回零值。
func (h *HuaweiAdapter) queryDailyCampaign(ctx context.Context, cookie string) (huaweiCampaign, error) {
	m, code, err := huaweiRequest(ctx, cookie, "GET", huaweiOpsPrefix+"/ops/delivery?channel=WEB", nil)
	if err != nil {
		return huaweiCampaign{}, err
	}
	if code != 200 || m == nil {
		return huaweiCampaign{}, fmt.Errorf("签到活动接口返回 HTTP %d", code)
	}
	data := asMap(m["data"])
	if data == nil {
		return huaweiCampaign{}, nil
	}
	items, _ := data["items"].([]any)
	for _, it := range items {
		x := asMap(it)
		if x == nil {
			continue
		}
		// USER_LOGIN 是「每日签到领积分」，NEW_USER_REGISTER 等不是每日签到。
		if !strings.EqualFold(strOf(x["type"]), huaweiCampaignLogin) {
			continue
		}
		return huaweiCampaign{
			CampaignID: strings.TrimSpace(fmt.Sprintf("%v", x["campaignId"])),
			Status:     strOf(x["status"]),
			Amount:     int(numOrZero(x["benefitAmount"])),
			Claimable:  x["claimable"] == true,
		}, nil
	}
	return huaweiCampaign{}, nil
}

// errHuaweiNotReady 表示服务端拒绝领取且未到可领取时间（code 40001）。
//
// 这是「今天已领过 / 权益尚未刷新」的业务态，不是软件故障，不应提示用户去网页操作。
var errHuaweiNotReady = errors.New("尚未到达权益刷新时间")

// reportLoginEvent 上报当日 user.login 事件（幂等键按日期生成）。
//
// 协议来自前端 bundle：
//
//	POST /PromptCenterService/v1/ops/events/trigger
//	{"triggerEvent":"user.login","channel":"WEB","idempotentKey":"login-<yyyymmdd>-<rand>"}
//
// 失败不影响领取（有些账号该事件已存在，重复上报会返回幂等错误）。
func (h *HuaweiAdapter) reportLoginEvent(ctx context.Context, cookie string) {
	headers := huaweiHeaders(cookie)
	headers["Agent-Type"] = "PromptCenter"
	headers["X-Language"] = "zh-cn"
	body, _ := json.Marshal(map[string]any{
		"triggerEvent":  "user.login",
		"channel":       "WEB",
		"idempotentKey": fmt.Sprintf("login-%s-%d", time.Now().Format("20060102"), time.Now().UnixNano()%1000000),
	})
	_, _, _ = DoRequest(ctx, "POST", huaweiOrigin+huaweiOpsPrefix+"/ops/events/trigger", headers, body, 1)
}

// claimDaily 领取每日积分：ops/claim + ops/confirm。
//
// 协议严格对齐前端（CodeArtsWorkWeb 126.11.3）：
//
//	Eo = "/PromptCenterService/v1"
//	claim   body {campaignId:<number>, idempotentKey:<string>, channel:"WEB"}
//	confirm body {campaignId:<number>}
//	headers {...Gs, "Agent-Type":"PromptCenter", "X-Language":"zh-cn"}
//
// 关键：campaignId 必须是**数字**。旧实现用 %q 包成字符串，服务端不接受，
// 领取不会生效，之后就提示「请到网页领取」——这正是用户反馈的现象。
func (h *HuaweiAdapter) claimDaily(ctx context.Context, cookie, campaignID string) error {
	headers := huaweiHeaders(cookie)
	headers["Agent-Type"] = "PromptCenter"
	headers["X-Language"] = "zh-cn"

	campaignVal := huaweiCampaignValue(campaignID)
	claimBody := huaweiClaimBody(campaignVal, fmt.Sprintf("claim_%s_%d", campaignID, time.Now().UnixMilli()))
	resp, data, err := DoRequest(ctx, "POST", huaweiOrigin+huaweiOpsPrefix+"/ops/claim", headers, claimBody, 1)
	if err != nil {
		return err
	}
	m, err := huaweiDecode(resp, data)
	if err != nil {
		return err
	}
	code := int(numOrZero(m["code"]))
	switch code {
	case 0, 200:
		// 领取成功，继续 confirm 落账。
	case 40001:
		// 今日已领或权益未刷新：业务常态，不再调用 confirm。
		return errHuaweiNotReady
	default:
		return fmt.Errorf("领取失败：%s", strOf(m["message"]))
	}

	// confirm 落账（同样用数字 campaignId）。
	confirmBody := huaweiConfirmBody(campaignVal)
	resp2, data2, err := DoRequest(ctx, "POST", huaweiOrigin+huaweiOpsPrefix+"/ops/confirm", headers, confirmBody, 1)
	if err != nil {
		return err
	}
	m2, err := huaweiDecode(resp2, data2)
	if err != nil {
		return err
	}
	code2 := int(numOrZero(m2["code"]))
	if code2 != 0 && code2 != 200 {
		return fmt.Errorf("确认领取失败：%s", strOf(m2["message"]))
	}
	return nil
}

// huaweiCampaignValue 把活动 ID 转成接口要求的类型（数字）。
//
// 前端 body 是 {campaignId: <number>}；旧实现用 %q 生成字符串，服务端不认，
// 领取静默失败后界面才提示「请到网页领取」。解析失败时退回原字符串兜底。
func huaweiCampaignValue(campaignID string) any {
	if n, err := strconv.Atoi(strings.TrimSpace(campaignID)); err == nil {
		return n
	}
	return campaignID
}

// huaweiClaimBody 生成领取请求体（独立出来便于单测字段类型）。
func huaweiClaimBody(campaignVal any, idempotentKey string) []byte {
	b, _ := json.Marshal(map[string]any{
		"campaignId":    campaignVal,
		"idempotentKey": idempotentKey,
		"channel":       "WEB",
	})
	return b
}

// huaweiConfirmBody 生成落账请求体。
func huaweiConfirmBody(campaignVal any) []byte {
	b, _ := json.Marshal(map[string]any{"campaignId": campaignVal})
	return b
}

// huaweiDecode 把响应解成 map，并处理 WAF 的 HTML 跳转 / 401。
func huaweiDecode(resp *http.Response, data []byte) (map[string]any, error) {
	trimmed := strings.TrimSpace(string(data))
	if resp != nil && (resp.StatusCode == 401 || resp.StatusCode == 403) {
		return nil, errHuaweiAuth
	}
	if strings.HasPrefix(trimmed, "<") {
		return nil, errHuaweiAuth
	}
	var m map[string]any
	if trimmed != "" {
		if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
			return nil, fmt.Errorf("解析响应失败：%w", err)
		}
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// queryBalance 读取积分余额。
func (h *HuaweiAdapter) queryBalance(ctx context.Context, cookie string) (string, error) {
	m, code, err := huaweiRequest(ctx, cookie, "GET", huaweiOverviewPath, nil)
	if err != nil {
		return "", err
	}
	if code != 200 || m == nil {
		// 空 body = 会话无效（WAF 静默拦截），不是"接口正常但没字段"。
		return "", errHuaweiAuth
	}
	v := huaweiBalanceOf(m)
	if v == "" {
		return "", errors.New("余额响应里没有积分字段")
	}
	return v, nil
}

// huaweiBalanceOf 从余额响应里取可用积分。
//
// 字段名按常见写法兜住，真实字段待登录后实测收敛。
func huaweiBalanceOf(m map[string]any) string {
	d := asMap(m["data"])
	if d == nil {
		d = m
	}
	// overview 接口的权威字段：all_credit_package.package_credit_remain。
	// 注意：该字段是数字（float64），必须用 creditStr 而非 strOf（后者只认 string）。
	for _, pk := range []string{"all_credit_package", "credit_package", "package"} {
		if pkg := asMap(d[pk]); pkg != nil {
			for _, k := range []string{"package_credit_remain", "package_credit_user_remain", "credit_remain", "remain", "balance"} {
				if s := strings.TrimSpace(creditStr(pkg[k])); s != "" && s != "0" {
					return s
				}
			}
		}
	}
	// 有些实现把数字放在 tokens.balance 之类的嵌套里。
	for _, k := range []string{"balance", "tokens", "token", "availableTokens", "available_tokens", "amount", "total", "points"} {
		v, ok := d[k]
		if !ok || v == nil {
			continue
		}
		if sub := asMap(v); sub != nil {
			for _, k2 := range []string{"balance", "total", "available", "amount", "tokens"} {
				if s := strings.TrimSpace(creditStr(sub[k2])); s != "" && s != "0" {
					return s
				}
			}
			continue
		}
		if s := strings.TrimSpace(creditStr(v)); s != "" && s != "0" {
			return s
		}
	}
	return ""
}

// 编译期断言。
var (
	_ Adapter             = (*HuaweiAdapter)(nil)
	_ CredentialResolver  = (*HuaweiAdapter)(nil)
	_ WebSessionValidator = (*HuaweiAdapter)(nil)
)

// today 便于后续按日期判断今日是否已领取。
func huaweiToday() string { return time.Now().Format("2006-01-02") }
