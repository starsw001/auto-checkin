package adapter

import (
	"context"
	"encoding/json"
	"strings"
)

// fetchTeleAgentCreditDetails 读取天翼 AI（TeleAgent）积分明细。
//
// 接口：GET {teleagentBase}{prefix}/points/detail
//
//	{
//	  "code": 200,
//	  "data": {
//	    "pointsBalance": 6100,
//	    "groups": [{
//	      "type": "campaign", "typeName": "积分福利社",
//	      "active": [{
//	        "name": "积分福利社", "balance": 6100, "isAggregated": true,
//	        "effectiveEnd": "2026-12-31 23:59:59",
//	        "subItems": [
//	          {"name":"月度积分赠礼","balance":3000,"totalQuota":3000,"usedQuota":0,
//	           "effectiveStart":"2026-12-01 00:00:00","effectiveEnd":"2026-12-31 23:59:59"},
//	          {"name":"每日登录积分","balance":100,"effectiveEnd":"2027-01-13 23:59:59"}, ...
//	        ]
//	      }],
//	      "invalid": []
//	    }]
//	  }
//	}
//
// 聚合项（isAggregated=true）只是汇总，真正可展示的明细在 subItems 里；
// 没有 subItems 时聚合项本身就是唯一明细。
func fetchTeleAgentCreditDetails(ctx context.Context, auth Auth) CreditDetails {
	out := CreditDetails{Product: TeleAgentProductName, Source: "天翼 AI 积分明细（积分福利社）"}
	token := auth.Extra["teleagent_token"]
	cookie := auth.Extra["teleagent_cookie"]
	if strings.TrimSpace(cookie) == "" && len(auth.Cookies) > 0 {
		cookie = auth.Cookies[0].Value
	}
	if strings.TrimSpace(cookie) == "" {
		cookie = auth.Token
	}
	if strings.TrimSpace(token) == "" && strings.TrimSpace(cookie) == "" {
		out.Error = "未找到天翼 AI 登录态"
		return out
	}

	code, body, err := teleagentRequest(ctx, token, cookie, "/points/detail")
	if err != nil {
		out.Error = "积分明细查询失败：" + err.Error()
		return out
	}
	if code == 401 {
		out.Error = "天翼 AI 登录已过期，请重新登录"
		return out
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		out.Error = "积分明细响应解析失败"
		return out
	}
	data := asMap(m["data"])
	if data == nil {
		out.Error = "积分明细响应缺少 data"
		return out
	}

	balance := numberOf(data["pointsBalance"])
	out.TotalCredits = cdNumber(balance)

	groups, _ := data["groups"].([]any)
	for _, g := range groups {
		gm := asMap(g)
		if gm == nil {
			continue
		}
		tag := strOf(gm["typeName"])
		if tag == "" {
			tag = strOf(gm["type"])
		}
		for _, kind := range []string{"active", "invalid"} {
			items, _ := gm[kind].([]any)
			for _, it := range items {
				im := asMap(it)
				if im == nil {
					continue
				}
				leaves := teleagentPointLeaves(im)
				for _, leaf := range leaves {
					name := strOf(leaf["name"])
					if name == "" {
						name = "积分包"
					}
					bal := numberOf(leaf["balance"])
					total := numberOf(leaf["totalQuota"])
					used := numberOf(leaf["usedQuota"])
					end := strOf(leaf["effectiveEnd"])
					start := strOf(leaf["effectiveStart"])
					remaining := cdNumber(bal)
					if kind == "invalid" {
						remaining = "0.00"
					}
					grp := CreditGroup{
						Name:       name,
						Remaining:  remaining,
						Total:      cdNumber(total),
						Used:       cdNumber(used),
						ExpireTime: end,
					}
					if grp.Total == "" {
						grp.Total = remaining
					}
					out.Overview = append(out.Overview, grp)

					remark := "积分包"
					if tag != "" {
						remark = tag
					}
					if kind == "invalid" {
						remark += "（已过期）"
					}
					out.Entries = append(out.Entries, CreditDetailEntry{
						ID:       firstNonEmpty(strOf(leaf["planCode"]), name),
						Time:     start,
						Title:    name,
						Amount:   remaining,
						Kind:     "income",
						Remark:   remark,
						ExpireAt: end,
					})
				}
			}
		}
	}

	if len(out.Overview) == 0 && out.TotalCredits != "" {
		// 没有包明细时至少给出余额，不让界面误判为「未接入」。
		out.Overview = append(out.Overview, CreditGroup{
			Name: "可用积分", Remaining: out.TotalCredits, Total: out.TotalCredits,
		})
	}
	out.Available = out.TotalCredits != ""
	return out
}

// teleagentPointLeaves 取一个积分条目的可展示明细：有 subItems 用 subItems，
// 否则条目自身就是明细。
func teleagentPointLeaves(item map[string]any) []map[string]any {
	subs, _ := item["subItems"].([]any)
	var leaves []map[string]any
	for _, s := range subs {
		if sm := asMap(s); sm != nil {
			leaves = append(leaves, sm)
		}
	}
	if len(leaves) > 0 {
		return leaves
	}
	return []map[string]any{item}
}
