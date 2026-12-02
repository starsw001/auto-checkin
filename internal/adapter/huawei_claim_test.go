package adapter

import (
	"encoding/json"
	"testing"
)

func TestHuaweiClaimBodyUsesNumericCampaignID(t *testing.T) {
	// 前端协议：{campaignId:<number>, idempotentKey:<string>, channel:"WEB"}
	// 旧实现用 %q 把 campaignId 变成字符串，服务端不认 → 领取静默失败。
	body := huaweiClaimBody(huaweiCampaignValue("34"), "claim_34_1")
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("body 不是合法 JSON: %v (%s)", err, body)
	}
	if _, ok := m["campaignId"].(float64); !ok {
		t.Fatalf("campaignId 必须是数字，实际 %T（%s）", m["campaignId"], body)
	}
	if m["channel"] != "WEB" {
		t.Fatalf("channel 应为 WEB，实际 %v", m["channel"])
	}
	if _, ok := m["idempotentKey"].(string); !ok {
		t.Fatalf("idempotentKey 必须是字符串")
	}
}

func TestHuaweiCampaignValueFallback(t *testing.T) {
	if v, ok := huaweiCampaignValue("39").(int); !ok || v != 39 {
		t.Fatalf("数字 ID 应转成 int，实际 %T %v", huaweiCampaignValue("39"), huaweiCampaignValue("39"))
	}
	// 非数字（异常数据）退回字符串，避免 panic。
	if _, ok := huaweiCampaignValue("abc").(string); !ok {
		t.Fatal("非数字 ID 应退回字符串")
	}
}

func TestHuaweiConfirmBody(t *testing.T) {
	var m map[string]any
	if err := json.Unmarshal(huaweiConfirmBody(huaweiCampaignValue("34")), &m); err != nil {
		t.Fatalf("非法 JSON: %v", err)
	}
	if _, ok := m["campaignId"].(float64); !ok {
		t.Fatalf("confirm 的 campaignId 也必须是数字，实际 %T", m["campaignId"])
	}
}
