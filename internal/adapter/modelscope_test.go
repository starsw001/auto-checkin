package adapter

import (
	"encoding/json"
	"testing"
)

// modelscopeTxFixture 是魔搭积分流水接口的真实返回（2026-11-23 实测，已脱敏）。
// 关键点：日期字段是 gmt_created（不是 created_at），分类在 category_key。
const modelscopeTxFixture = `{
  "success": true,
  "data": {
    "page": 1, "page_size": 10, "total": 3,
    "records": [
      {
        "gmt_created": "2026-11-23", "type": "EARN",
        "rule_key": "infocomplement_profile_experience", "category_key": "profile",
        "title": "编辑个人介绍", "total_amount": 50, "expire_days": 90
      },
      {
        "gmt_created": "2026-11-23", "type": "EARN",
        "rule_key": "daily_active", "category_key": "daily",
        "title": "注册并登录", "total_amount": 200, "expire_days": 1
      },
      {
        "gmt_created": "2026-11-23", "type": "EARN",
        "rule_key": "aliyun_bindlogin", "category_key": "daily",
        "title": "绑定阿里云账号", "total_amount": 50, "expire_days": 1
      }
    ]
  }
}`

// TestSummarizeModelScopeEarn 验证今日魔粒汇总与「是否已发放每日魔粒」判断。
// 这是本次修复的核心：旧实现读 created_at 字段（不存在），导致永远判为未发放。
func TestSummarizeModelScopeEarn(t *testing.T) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(modelscopeTxFixture), &raw); err != nil {
		t.Fatalf("解析 fixture 失败: %v", err)
	}
	data := modelscopeData(raw)
	if data == nil {
		t.Fatal("取不到 data 节点")
	}

	earn := summarizeModelScopeEarn(data, "2026-11-23")
	if earn.Today != 300 {
		t.Fatalf("今日全部所得应为 300，实际 %d", earn.Today)
	}
	if earn.Daily != 250 {
		t.Fatalf("每日发放应为 250（200+50），实际 %d", earn.Daily)
	}
	if !earn.HasDaily {
		t.Fatal("应识别出当天已有每日发放记录")
	}
}

// TestSummarizeModelScopeEarnOtherDay 验证非当天的流水不会被误算。
func TestSummarizeModelScopeEarnOtherDay(t *testing.T) {
	var raw map[string]any
	_ = json.Unmarshal([]byte(modelscopeTxFixture), &raw)
	// 查「昨天」：应无记录。
	earn := summarizeModelScopeEarn(modelscopeData(raw), "2026-11-22")
	if earn.Today != 0 || earn.HasDaily {
		t.Fatalf("非当天不应计入，实际 %+v", earn)
	}
}

// TestSummarizeModelScopeEarnIgnoresSpend 验证消费（非 EARN）不计入收入。
func TestSummarizeModelScopeEarnIgnoresSpend(t *testing.T) {
	var raw map[string]any
	_ = json.Unmarshal([]byte(`{"data":{"records":[
	  {"gmt_created":"2026-11-23","type":"SPEND","category_key":"daily","total_amount":-100},
	  {"gmt_created":"2026-11-23","type":"EARN","category_key":"daily","total_amount":200}
	]}}`), &raw)
	earn := summarizeModelScopeEarn(modelscopeData(raw), "2026-11-23")
	if earn.Today != 200 {
		t.Fatalf("消费不应计入收入，实际 %d", earn.Today)
	}
}

// TestModelScopeAccountFields 验证账号展示字段：Name 优先于 NickName。
// 实测 NickName 是随机 ID（3457asdflaasdf），可读昵称在 Name（ai666allen88）。
func TestModelScopeAccountFields(t *testing.T) {
	// 直接验证取值优先级逻辑（与 ResolveCred 中一致）。
	d := map[string]any{
		"Name":     "ai666allen88",
		"NickName": "3457asdflaasdf",
		"Avatar":   "https://example.com/a.png",
		"Email":    "a@b.com",
	}
	name := firstNonEmpty(getStr(d, "Name"), getStr(d, "NickName"), getStr(d, "nickname"))
	if name != "ai666allen88" {
		t.Fatalf("账号名应优先取 Name，实际 %q", name)
	}
	if firstNonEmpty(getStr(d, "Avatar"), getStr(d, "avatar")) == "" {
		t.Fatal("应能取到头像 URL")
	}
}
