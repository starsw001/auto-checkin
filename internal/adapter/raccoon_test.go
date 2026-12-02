package adapter

import (
	"context"
	"encoding/json"
	"testing"
)

// TestRaccoonBalance 验证余额字段兼容。
//
// 字段名尚未用真实登录态确认，先保证多种常见写法都能取到，
// 且取不到时返回 ok=false 而不是 0（0 会让界面显示「0 积分」）。
func TestRaccoonBalance(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    int
		ok      bool
	}{
		{"下划线写法", `{"available_points":1200}`, 1200, true},
		{"驼峰写法", `{"availablePoints":"800"}`, 800, true},
		{"balance", `{"balance":300}`, 300, true},
		{"points", `{"points":88}`, 88, true},
		{"都取不到", `{"foo":1}`, 0, false},
		{"空数据", `{}`, 0, false},
	}
	for _, c := range cases {
		var m map[string]any
		if err := json.Unmarshal([]byte(c.payload), &m); err != nil {
			t.Fatalf("%s: 解析失败 %v", c.name, err)
		}
		got, ok := raccoonBalance(m)
		if ok != c.ok || got != c.want {
			t.Errorf("%s: 期望 (%d,%v)，实际 (%d,%v)", c.name, c.want, c.ok, got, ok)
		}
	}
	if _, ok := raccoonBalance(nil); ok {
		t.Error("nil 应返回 ok=false")
	}
}

// TestRaccoonBills 验证今日发放的识别。
//
// 只认今天的、且类型含 daily/checkin/sign 的记录；
// 非今天的、其他类型（如消耗、邀请奖励）都不能算作「今日已签到」。
func TestRaccoonBills(t *testing.T) {
	payload := `{"records":[
	  {"biz_type":"daily_grant","created_at":"2026-11-24 08:00:00","points":100},
	  {"biz_type":"invite_reward","created_at":"2026-11-24 09:00:00","points":500},
	  {"biz_type":"daily_grant","created_at":"2026-11-23 08:00:00","points":100},
	  {"biz_type":"consume","created_at":"2026-11-24 10:00:00","points":-20}
	]}`
	var m map[string]any
	if err := json.Unmarshal([]byte(payload), &m); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	granted, sum := raccoonBills(m, "2026-11-24")
	if !granted {
		t.Fatal("今天有 daily_grant，应判定为已发放")
	}
	// 只有第一条算：邀请奖励类型不匹配、昨天的不算、消耗是负数且类型不匹配。
	if sum != 100 {
		t.Fatalf("今日发放应为 100，实际 %d", sum)
	}

	// 今天没有 daily 记录 → 未发放。
	if g, _ := raccoonBills(m, "2026-11-25"); g {
		t.Fatal("2026-11-25 没有记录，不应判定为已发放")
	}
	if g, s := raccoonBills(nil, "2026-11-24"); g || s != 0 {
		t.Error("nil 数据应返回 (false,0)")
	}
}

// TestRaccoonBillsTolerantFields 验证字段名兼容（createdAt / amount 等写法）。
func TestRaccoonBillsTolerantFields(t *testing.T) {
	payload := `{"records":[
	  {"type":"checkin","createdAt":"2026-11-24T08:00:00+08:00","amount":50}
	]}`
	var m map[string]any
	_ = json.Unmarshal([]byte(payload), &m)
	granted, sum := raccoonBills(m, "2026-11-24")
	if !granted || sum != 50 {
		t.Fatalf("驼峰字段应能识别，实际 granted=%v sum=%d", granted, sum)
	}
}

// TestRaccoonApplyUserinfo 验证账号信息填充。
func TestRaccoonApplyUserinfo(t *testing.T) {
	acct := AccountInfo{LoggedIn: true, Name: "小浣熊用户"}
	applyRaccoonUserinfo(&acct, map[string]any{
		"nickname": "小浣熊测试",
		"avatar":   "https://img.example/a.png",
		"uid":      float64(123456),
	})
	if acct.Name != "小浣熊测试" {
		t.Errorf("昵称未填充，实际 %q", acct.Name)
	}
	if acct.Avatar == "" {
		t.Error("头像未填充")
	}
	if acct.UID != "123456" {
		t.Errorf("UID 应为 123456，实际 %q", acct.UID)
	}

	// 空数据不应覆盖默认值，也不应 panic。
	applyRaccoonUserinfo(&acct, map[string]any{})
	if acct.Name != "小浣熊测试" {
		t.Error("空数据不应覆盖已有昵称")
	}
	applyRaccoonUserinfo(nil, map[string]any{"nickname": "x"})
}

// TestRaccoonValidatorRegistered 验证小浣熊已接入会话校验。
//
// 没有这道校验时，「只拿到跟踪 cookie、用户根本没登录」会被当成登录成功，
// 界面显示已登录、签到还假报 +300。
//
// 注册表（adapter.All）由 adapters 包在启动时填充，测试进程里是空的，
// 所以这里用编译期断言确认接口实现；实际注册是否生效由 TestFindSessionValidator 覆盖。
func TestRaccoonValidatorRegistered(t *testing.T) {
	// 编译期断言：RaccoonAdapter 必须实现 WebSessionValidator。
	var _ WebSessionValidator = (*RaccoonAdapter)(nil)

	r := NewRaccoonAdapter()
	if r.WebSessionSite() != "raccoon" {
		t.Fatalf("站点标识应为 raccoon，实际 %q", r.WebSessionSite())
	}
	// 空 cookie 必须直接判失败，不能因为「没报错」而放行。
	if err := r.ValidateSession(context.Background(), ""); err == nil {
		t.Error("空 cookie 应返回错误")
	}
	if err := r.ValidateSession(context.Background(), "   "); err == nil {
		t.Error("空白 cookie 应返回错误")
	}
}

// TestFindSessionValidator 验证按站点查找校验器。
func TestFindSessionValidator(t *testing.T) {
	// 临时注册一个 raccoon 适配器；注册表按名字去重，重复注册不会叠加。
	Register(NewRaccoonAdapter())
	t.Cleanup(func() { /* 测试进程结束即回收 */ })

	v := FindSessionValidator("raccoon")
	if v == nil {
		t.Fatal("注册后应能找到 raccoon 的会话校验器")
	}
	if v.WebSessionSite() != "raccoon" {
		t.Fatalf("站点标识应为 raccoon，实际 %q", v.WebSessionSite())
	}
	if FindSessionValidator("nonexistent-site") != nil {
		t.Error("未知站点不应返回校验器")
	}
	if FindSessionValidator("") != nil {
		t.Error("空站点不应返回校验器")
	}
}

// TestRaccoonPendingFromBody 验证 setting_info 里 point_grant_popups 的解析。
// 这是小浣熊真正的「待领取积分」来源——之前的实现完全没读这个字段。
func TestRaccoonPendingFromBody(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		want    int
	}{
		{
			"真实响应（每日300）",
			`{"code":0,"data":{"point_grant_popups":[{"source":"daily","display_name":"每日积分发放","points":300,"expire_at":"2026-12-02T23:59:59+08:00"}]}}`,
			300,
		},
		{
			"已领取（空数组）",
			`{"code":0,"data":{"point_grant_popups":[]}}`,
			0,
		},
		{
			"多笔累加",
			`{"code":0,"data":{"point_grant_popups":[{"source":"daily","points":300},{"source":"new_user","points":500}]}}`,
			800,
		},
		{
			"顶层无包装",
			`{"point_grant_popups":[{"points":300}]}`,
			300,
		},
		{
			"字段缺失",
			`{"code":0,"data":{}}`,
			0,
		},
	}
	for _, c := range cases {
		var m map[string]any
		if err := json.Unmarshal([]byte(c.payload), &m); err != nil {
			t.Fatalf("%s: 解析失败 %v", c.name, err)
		}
		if got := raccoonPendingFromBody(m); got != c.want {
			t.Errorf("%s: 期望 %d，实际 %d", c.name, c.want, got)
		}
	}
}

// TestRaccoonWithClientHeaders 验证 client headers 补齐且不丢失原头。
func TestRaccoonWithClientHeaders(t *testing.T) {
	h := raccoonWithClientHeaders(map[string]string{
		"Authorization": "Bearer xxx",
		"Cookie":        "a=1",
	})
	for k, want := range map[string]string{
		"Authorization":      "Bearer xxx",
		"Cookie":             "a=1",
		"X-Client-Platform":  "web",
		"X-Client-Version":   "131.0.0.0",
		"X-Client-Device-ID": "checkin-desktop-stable-id",
	} {
		if h[k] != want {
			t.Errorf("header %s: 期望 %q，实际 %q", k, want, h[k])
		}
	}
}
