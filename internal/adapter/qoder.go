package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"
)

// QoderAdapter implements the Qoder CN daily check-in.
//
// 协议来源：参考实现 qoder_signin.py（2026-11 实测）。
//
//	GET  {base}/sash/api/v1/me/campaigns
//	POST {base}/sash/api/v1/me/campaigns/{campaignId}/claim   （幂等）
//
// 关键点：
//   - 头部必须带 Cosy-ClientType，缺了服务端会返回 200 但活动列表静默为空；
//     机器指纹头（MachineId/Version/Hostname/机器令牌）也取客户端真实值，
//     不要用随机值 —— 随机 MachineId 是"领不到"的常见原因。
//   - 只处理 actionType == "CLAIM_BENEFIT" 且在有效期内的活动：
//     claimStatus == "CLAIMABLE" 可领，"CLAIMED" 是本窗口已领。
//   - 认领成功：HTTP 200 且 data.status == "CLAIMED"；奖励数额取 data.benefit.amount。
type QoderAdapter struct {
	name     string
	base     string
	verified bool
}

// NewQoderAdapter builds the Qoder CN adapter.
func NewQoderAdapter() *QoderAdapter {
	return &QoderAdapter{name: "Qoder CN", base: "https://openapi.qoder.com.cn", verified: true}
}

// Name 返回产品展示名「Qoder CN」。
func (q *QoderAdapter) Name() string { return q.name }

// Kind 返回所需凭据类型（桌面端令牌）。
func (q *QoderAdapter) Kind() CredKind { return CredDesktopToken }

// Domain 返回空字符串，桌面端令牌不绑定浏览器域。
func (q *QoderAdapter) Domain() string { return "" }

// qoderAuthHint 生成「令牌失效」的可操作提示。
//
// 实测（2026-12-07）：Qoder 桌面客户端登录态正常、网页端也已登录，但
// auth.v1.dat 自 11-24 未更新，里面 12-05 到期的令牌早已失效 —— 客户端把
// 新令牌留在内存里，没有落盘。此时网页登录完全无效（活动接口只认 Bearer 令牌），
// 必须让客户端重新落盘，所以提示要指向「完全退出并重开客户端」。
func qoderAuthHint(auth Auth, code int) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("登录态被拒绝（HTTP %d）", code))
	exp := auth.Account.ExpireAt
	if !exp.IsZero() {
		b.WriteString(fmt.Sprintf("：桌面端令牌已于 %s 到期", exp.Local().Format("2006-01-02 15:04")))
	}
	if mt := QoderAuthFileModTime(); !mt.IsZero() {
		b.WriteString(fmt.Sprintf("，本地令牌文件自 %s 未更新", mt.Local().Format("2006-01-02")))
	}
	b.WriteString("。请「完全退出」Qoder 客户端（托盘右键退出，不要只关窗口）后重新打开，" +
		"让客户端把新令牌写回磁盘；网页登录无法用于签到。")
	return b.String()
}

// qoderHeaders 构造 Qoder CN 的请求头。
func qoderHeaders(token string, extra map[string]string) map[string]string {
	h := map[string]string{
		"Accept":          "application/json",
		"Content-Type":    "application/json",
		"Authorization":   "Bearer " + strings.TrimPrefix(token, "Bearer "),
		"User-Agent":      "Qoder/claim",
		"Cosy-ClientType": "10",
		"Cosy-MachineOS":  QoderMachineOS(),
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		h["Cosy-MachineHostname"] = host
	}
	if v := extra["qoder_version"]; v != "" {
		h["Cosy-Version"] = v
	}
	if id := extra["qoder_machine_id"]; id != "" {
		h["Cosy-MachineId"] = id
	}
	if v := extra["qoder_client_version"]; v != "" {
		h["Cosy-ClientVersion"] = v
	}
	// 机器令牌类头是补充项，取不到就不发。
	for k, v := range qoderMachineHeaders(extra) {
		h[k] = v
	}
	return h
}

// qoderMachineHeaders 返回客户端的机器令牌类头（取不到时为空）。
func qoderMachineHeaders(extra map[string]string) map[string]string {
	if v := extra["qoder_machine_token"]; v != "" {
		return map[string]string{"Cosy-MachineToken": v}
	}
	return map[string]string{}
}

// Checkin 使用桌面端令牌领取 Qoder CN 签到活动奖励。
func (q *QoderAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	if !q.verified && !allowUnverified() {
		return Result{Product: q.name, Status: StatusSkipped,
			Message: "签到接口待验证（设 ALLOW_UNVERIFIED=1 可试运行）"}, nil
	}
	token := strings.TrimPrefix(auth.Token, "Bearer ")
	if token == "" {
		return Result{Product: q.name, Status: StatusSkipped, Message: "未找到桌面端登录态"}, nil
	}

	headers := qoderHeaders(token, auth.Extra)

	// 1) 列出当前活动
	resp, body, err := DoRequest(ctx, "GET", q.base+"/sash/api/v1/me/campaigns", headers, nil, 3)
	if err != nil {
		return Result{Product: q.name, Status: StatusError, Message: err.Error(), NeedsAttention: true}, err
	}
	if resp != nil && (resp.StatusCode == 401 || resp.StatusCode == 403) {
		return Result{Product: q.name, Status: StatusError,
			Message:        qoderAuthHint(auth, resp.StatusCode),
			NeedsAttention: true}, nil
	}
	campaigns := parseQoderCampaigns(body)
	if len(campaigns) == 0 {
		return Result{Product: q.name, Status: StatusInactive,
			Message: "活动列表为空（服务端未下发签到活动，或需要补充机器指纹头）"}, nil
	}

	groups := selectQoderCampaigns(campaigns, time.Now())
	if len(groups.todo) == 0 {
		if len(groups.claimed) > 0 {
			return Result{Product: q.name, Status: StatusAlready, Message: "今日已签到"}, nil
		}
		return Result{Product: q.name, Status: StatusInactive,
			Message: fmt.Sprintf("当前没有可领取的签到活动（共 %d 个发币活动）", len(groups.benefit))}, nil
	}

	// 2) 逐个认领
	var parts []string
	total := 0.0
	haveTotal := false
	failures := 0
	for _, c := range groups.todo {
		id, _ := c["campaignId"].(string)
		if id == "" {
			id, _ = c["campaignKey"].(string)
		}
		if id == "" {
			continue
		}
		cresp, cbody, cerr := DoRequest(ctx, "POST",
			q.base+"/sash/api/v1/me/campaigns/"+id+"/claim", headers, []byte("{}"), 3)
		if cerr != nil {
			failures++
			parts = append(parts, fmt.Sprintf("领取 %s 失败：%v", qoderCampaignLabel(c), cerr))
			continue
		}
		if cresp != nil && cresp.StatusCode == 401 {
			return Result{Product: q.name, Status: StatusError,
				Message:        qoderAuthHint(auth, 401),
				NeedsAttention: true}, nil
		}
		data := qoderClaimData(cbody)
		status, _ := data["status"].(string)
		if status != "CLAIMED" {
			failures++
			parts = append(parts, fmt.Sprintf("领取 %s 未成功：%s", qoderCampaignLabel(c), truncateJSON(cbody)))
			continue
		}
		amount := qoderBenefitAmount(data)
		if amount > 0 {
			total += amount
			haveTotal = true
		}
		parts = append(parts, fmt.Sprintf("领取 %s 成功", qoderCampaignLabel(c)))
	}

	if haveTotal {
		parts = append(parts, fmt.Sprintf("共获得 %.0f Credits", total))
	}
	msg := strings.Join(parts, "；")
	if msg == "" {
		msg = "签到完成"
	}
	if failures > 0 && failures == len(groups.todo) {
		return Result{Product: q.name, Status: StatusError, Message: msg, NeedsAttention: true}, nil
	}
	if failures > 0 {
		return Result{Product: q.name, Status: StatusSuccess, Message: msg}, nil
	}
	return Result{Product: q.name, Status: StatusSuccess, Message: msg,
		Points: int(total)}, nil
}

// parseQoderCampaigns 解析活动列表响应。
func parseQoderCampaigns(body []byte) []map[string]any {
	var root map[string]any
	_ = json.Unmarshal(body, &root)
	var out []map[string]any
	if c := Dig(root, "campaigns"); c != nil {
		if arr, ok := c.([]any); ok {
			for _, it := range arr {
				if m, ok := it.(map[string]any); ok {
					out = append(out, m)
				}
			}
		}
	}
	if len(out) == 0 {
		var direct []map[string]any
		if err := json.Unmarshal(body, &direct); err == nil {
			out = direct
		}
	}
	return out
}

// qoderCampaignGroups 是活动列表的分组结果。
type qoderCampaignGroups struct {
	benefit []map[string]any // 全部发币活动
	active  []map[string]any // 有效期内的
	todo    []map[string]any // 可领取
	claimed []map[string]any // 本窗口已领
}

// selectQoderCampaigns 按参考实现的规则给活动分组。
func selectQoderCampaigns(campaigns []map[string]any, now time.Time) qoderCampaignGroups {
	var g qoderCampaignGroups
	for _, c := range campaigns {
		if at, _ := c["actionType"].(string); at != "CLAIM_BENEFIT" {
			continue
		}
		g.benefit = append(g.benefit, c)
		if !qoderCampaignActive(c, now) {
			continue
		}
		g.active = append(g.active, c)
		switch st, _ := c["claimStatus"].(string); st {
		case "CLAIMABLE":
			g.todo = append(g.todo, c)
		case "CLAIMED":
			g.claimed = append(g.claimed, c)
		}
	}
	return g
}

// qoderCampaignActive 判断活动是否在有效期内。
func qoderCampaignActive(c map[string]any, now time.Time) bool {
	if v, ok := c["startAt"].(float64); ok && now.Unix() < int64(v) {
		return false
	}
	if v, ok := c["endAt"].(float64); ok && now.Unix() >= int64(v) {
		return false
	}
	return true
}

// qoderCampaignLabel 生成活动的展示名。
func qoderCampaignLabel(c map[string]any) string {
	for _, k := range []string{"name", "title", "campaignName"} {
		if v, ok := c[k].(string); ok && v != "" {
			return v
		}
	}
	if v, ok := c["campaignKey"].(string); ok && v != "" {
		return v
	}
	return "签到活动"
}

// qoderClaimData 取认领响应里的 data 部分。
func qoderClaimData(body []byte) map[string]any {
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	if d, ok := m["data"].(map[string]any); ok {
		return d
	}
	return m
}

// qoderBenefitAmount 取奖励数额。
func qoderBenefitAmount(data map[string]any) float64 {
	benefit, ok := data["benefit"].(map[string]any)
	if !ok {
		return 0
	}
	switch v := benefit["amount"].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	}
	return 0
}

// keep runtime imported on non-windows builds of this file.
var _ = runtime.GOOS
