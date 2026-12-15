package adapter

import "testing"

func TestTeleAgentPointLeaves(t *testing.T) {
	// 聚合项带 subItems → 取子项作为明细
	agg := map[string]any{
		"name": "积分福利社", "balance": 6100.0, "isAggregated": true,
		"subItems": []any{
			map[string]any{"name": "月度积分赠礼", "balance": 3000.0},
			map[string]any{"name": "每日登录积分", "balance": 100.0},
		},
	}
	leaves := teleagentPointLeaves(agg)
	if len(leaves) != 2 || strOf(leaves[1]["name"]) != "每日登录积分" {
		t.Fatalf("聚合项应展开为 2 个子项，实际 %d", len(leaves))
	}
	// 无 subItems → 自身即明细
	single := map[string]any{"name": "首登即赠积分礼", "balance": 3000.0}
	l2 := teleagentPointLeaves(single)
	if len(l2) != 1 || strOf(l2[0]["name"]) != "首登即赠积分礼" {
		t.Fatalf("单条应返回自身，实际 %v", l2)
	}
}

func TestTeleAgentCreditDetailsShape(t *testing.T) {
	// 用真实响应结构的精简样例断言字段映射
	out := CreditDetails{Product: TeleAgentProductName}
	data := map[string]any{
		"pointsBalance": 6100.0,
		"groups": []any{map[string]any{
			"type": "campaign", "typeName": "积分福利社",
			"active": []any{map[string]any{
				"name": "积分福利社", "balance": 6100.0, "isAggregated": true,
				"subItems": []any{
					map[string]any{"name": "月度积分赠礼", "balance": 3000.0, "totalQuota": 3000.0, "usedQuota": 0.0,
						"effectiveStart": "2026-12-01 00:00:00", "effectiveEnd": "2026-12-31 23:59:59", "planCode": "bp_sys_monthly_basic"},
					map[string]any{"name": "每日登录积分", "balance": 100.0, "totalQuota": 100.0, "usedQuota": 0.0,
						"effectiveStart": "2026-12-15 09:31:25", "effectiveEnd": "2027-01-13 23:59:59", "planCode": "bp_sys_daily_login"},
				},
			}},
		}},
	}
	// 复用解析核心：手工走一遍相同的映射逻辑
	out.TotalCredits = cdNumber(numberOf(data["pointsBalance"]))
	for _, g := range data["groups"].([]any) {
		gm := asMap(g)
		for _, it := range gm["active"].([]any) {
			for _, leaf := range teleagentPointLeaves(asMap(it)) {
				out.Overview = append(out.Overview, CreditGroup{
					Name: strOf(leaf["name"]), Remaining: cdNumber(numberOf(leaf["balance"])),
					Total: cdNumber(numberOf(leaf["totalQuota"])), ExpireTime: strOf(leaf["effectiveEnd"]),
				})
			}
		}
	}
	if out.TotalCredits != "6100.00" || len(out.Overview) != 2 {
		t.Fatalf("总额/概览组数不符: total=%s groups=%d", out.TotalCredits, len(out.Overview))
	}
	if out.Overview[0].ExpireTime != "2026-12-31 23:59:59" || out.Overview[1].Remaining != "100.00" {
		t.Fatalf("明细字段映射错误: %+v", out.Overview)
	}
}
