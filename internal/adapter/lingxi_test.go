package adapter

import (
	"encoding/json"
	"testing"
)

// lingxiTasksFixture 是灵犀任务中心接口的结构（2026-11 从客户端 app.asar 逆向确认）。
//
// 关键点：
//   - 信封是 { result:"ok", data:{...} }，不是 code/success
//   - 签到状态在 task.extra.check_in_days[day==today_day].status，不在 task 上
//   - task_key 固定 "daily_check_in"
const lingxiTasksFixture = `{
  "result": "ok",
  "data": {
    "total_claimed_credits": 300,
    "tasks": [
      {
        "task_key": "daily_check_in",
        "type": "daily",
        "status": "claimable",
        "reward_amount": 100,
        "extra": {
          "today_day": 2,
          "check_in_days": [
            { "day": 1, "status": "claimed", "reward_amount": 100 },
            { "day": 2, "status": "available", "reward_amount": 100 },
            { "day": 3, "status": "locked", "reward_amount": 100 }
          ]
        }
      },
      {
        "task_key": "group_chat",
        "type": "one_time",
        "status": "claimable",
        "reward_amount": 400
      }
    ]
  }
}`

// TestParseLingxiTasksAvailable 验证「今日可签到」的解析。
func TestParseLingxiTasksAvailable(t *testing.T) {
	var raw map[string]any
	if err := json.Unmarshal([]byte(lingxiTasksFixture), &raw); err != nil {
		t.Fatalf("解析 fixture 失败: %v", err)
	}
	st := parseLingxiTasks(asMap(raw["data"]))
	if !st.Found {
		t.Fatal("应找到 daily_check_in 任务")
	}
	if st.DayNo != 2 {
		t.Fatalf("today_day 应为 2，实际 %d", st.DayNo)
	}
	if st.Status != "available" {
		t.Fatalf("今天状态应为 available，实际 %q", st.Status)
	}
	if st.Total != 300 {
		t.Fatalf("累计应为 300，实际 %d", st.Total)
	}
	if st.Reward != 100 {
		t.Fatalf("奖励应为 100，实际 %d", st.Reward)
	}
}

// TestParseLingxiTasksClaimed 验证「今日已签到」的解析。
// 这是旧实现的致命盲点：它从 task.status 取状态，而真实状态在 extra.check_in_days 里。
func TestParseLingxiTasksClaimed(t *testing.T) {
	var raw map[string]any
	_ = json.Unmarshal([]byte(`{
	  "result":"ok",
	  "data":{
	    "total_claimed_credits":400,
	    "tasks":[{
	      "task_key":"daily_check_in","type":"daily","status":"claimable",
	      "extra":{"today_day":1,"check_in_days":[
	        {"day":1,"status":"claimed","reward_amount":100}
	      ]}
	    }]
	  }
	}`), &raw)
	st := parseLingxiTasks(asMap(raw["data"]))
	if st.Status != "claimed" {
		t.Fatalf("今天应解析为 claimed，实际 %q", st.Status)
	}
	if st.Total != 400 {
		t.Fatalf("累计应为 400，实际 %d", st.Total)
	}
}

// TestLingxiResultOK 验证响应信封判定：{ result:"ok" }。
func TestLingxiResultOK(t *testing.T) {
	var ok map[string]any
	_ = json.Unmarshal([]byte(`{"result":"ok","data":{"x":1}}`), &ok)
	if !lingxiResultOK(ok) {
		t.Fatal("result=ok 应判定为成功")
	}

	var bad map[string]any
	_ = json.Unmarshal([]byte(`{"result":"UserUnauthorized","v7code":401020001,"hint":"用户无权限"}`), &bad)
	if lingxiResultOK(bad) {
		t.Fatal("UserUnauthorized 不应判定为成功")
	}
	if !lingxiUnauthorized(bad) {
		t.Fatal("应识别为登录态失效")
	}
}

// TestParseLingxiTasksMissing 验证没有签到任务时不 panic。
func TestParseLingxiTasksMissing(t *testing.T) {
	var raw map[string]any
	_ = json.Unmarshal([]byte(`{"result":"ok","data":{"tasks":[]}}`), &raw)
	st := parseLingxiTasks(asMap(raw["data"]))
	if st.Found {
		t.Fatal("空任务列表不应判定为找到")
	}
}

// TestApplyLingxiUserinfo 验证账号信息填充。
// 真实返回（drive.wps.cn/api/v3/userinfo）是顶层对象，无 data 包装。
func TestApplyLingxiUserinfo(t *testing.T) {
	var u map[string]any
	payload := `{"id":30302945,"name":"百度一下",
	  "avatar":"https://img.qwps.cn/30302945_x?imageMogr2/thumbnail/180x180!",
	  "status":"active","is_plus":true,
	  "vipinfo":{"expire_time":2106490982,"memberid":10,"name":"注册用户"}}`
	if err := json.Unmarshal([]byte(payload), &u); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	acct := AccountInfo{LoggedIn: true, Name: "WPS 用户", Note: "灵犀 Web 登录"}
	applyLingxiUserinfo(&acct, u)

	if acct.Name != "百度一下" {
		t.Fatalf("昵称应为「百度一下」，实际 %q", acct.Name)
	}
	if acct.UID != "30302945" {
		t.Fatalf("UID 应为 30302945，实际 %q", acct.UID)
	}
	if acct.Avatar == "" {
		t.Fatal("应取到头像 URL")
	}
	if acct.Note != "灵犀 Web 登录 · 注册用户" {
		t.Fatalf("备注应带会员等级，实际 %q", acct.Note)
	}
}

// TestApplyLingxiUserinfoEmpty 验证异常数据不会覆盖已有值。
func TestApplyLingxiUserinfoEmpty(t *testing.T) {
	acct := AccountInfo{LoggedIn: true, Name: "WPS 用户"}
	applyLingxiUserinfo(&acct, map[string]any{})
	if acct.Name != "WPS 用户" {
		t.Fatalf("空响应不应覆盖默认名，实际 %q", acct.Name)
	}
	applyLingxiUserinfo(nil, map[string]any{"name": "x"}) // 不应 panic
}

// TestParseLingxiBalance 验证智点余额取值。
//
// 关键区分：真实余额是 total_balance（2376），而任务中心的
// total_claimed_credits 只是「任务累计获得」（400），不能当余额用。
func TestParseLingxiBalance(t *testing.T) {
	var raw map[string]any
	_ = json.Unmarshal([]byte(`{"data":{"enabled":true,"total_bonus":2376,
	  "total_purchased":0,"total_contract":0,"total_balance":2376,
	  "bonus_summary":{"total_value":2400,"total_consumed":24}}}`), &raw)
	if got := parseLingxiBalance(asMap(raw["data"])); got != 2376 {
		t.Fatalf("余额应为 2376，实际 %d", got)
	}

	// total_balance 缺失时退回 bonus + purchased
	_ = json.Unmarshal([]byte(`{"data":{"total_bonus":300,"total_purchased":50}}`), &raw)
	if got := parseLingxiBalance(asMap(raw["data"])); got != 350 {
		t.Fatalf("应退回 300+50=350，实际 %d", got)
	}

	if got := parseLingxiBalance(nil); got != 0 {
		t.Fatalf("空数据应返回 0，实际 %d", got)
	}
}

// TestSumLingxiTopup 验证今日获得统计：只累加 topup，排除 expense 与非当天。
func TestSumLingxiTopup(t *testing.T) {
	var raw map[string]any
	payload := `{"data":{"list":[
	  {"type":"topup","amount":400,"task_name":"任务奖励","time":"2026-11-24T00:35:43+08:00"},
	  {"type":"expense","amount":-3,"task_name":"明天天气发送","time":"2026-11-24T00:35:25+08:00"},
	  {"type":"topup","amount":800,"task_name":"任务奖励","time":"2026-11-24T00:33:41+08:00"},
	  {"type":"topup","amount":100,"task_name":"每日签到","time":"2026-11-24T00:17:14+08:00"},
	  {"type":"topup","amount":999,"task_name":"昨日奖励","time":"2026-11-23T18:00:00+08:00"}
	]}}`
	if err := json.Unmarshal([]byte(payload), &raw); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if got := sumLingxiTopup(asMap(raw["data"]), "2026-11-24"); got != 1300 {
		t.Fatalf("今日获得应为 400+800+100=1300（排除消费与昨天），实际 %d", got)
	}
	if got := sumLingxiTopup(nil, "2026-11-24"); got != 0 {
		t.Fatalf("空数据应返回 0，实际 %d", got)
	}
}
