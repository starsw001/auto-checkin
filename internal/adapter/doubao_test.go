package adapter

import (
	"encoding/json"
	"testing"
)

func TestIsStaffUser(t *testing.T) {
	cases := []struct {
		name   string
		cookie string
		want   bool
	}{
		{"普通个人版", "sessionid=abc; ttwid=xyz", false},
		// 2026-12-15 实测：个人版也带这两个字段，不能据此判定企业号。
		{"个人版带统一登录字段", "sessionid=abc; feishu_dpop_keypair=xxx; has_biz_token=true; is_staff_user=false", false},
		{"企业号", "sessionid=abc; is_staff_user=true", true},
		{"has_biz_token 无 is_staff_user", "sessionid=abc; has_biz_token=1", true},
		{"空", "", false},
	}
	for _, c := range cases {
		if got := isStaffUser(c.cookie); got != c.want {
			t.Errorf("%s: isStaffUser(%q) = %v, want %v", c.name, c.cookie, got, c.want)
		}
	}
}

func TestDoubaoLoginCookie(t *testing.T) {
	sess := WebSession{Cookie: "a=1; sessionid=abc; b=2"}
	if got := doubaoLoginCookie(sess); got == "" {
		t.Error("应识别含 sessionid 的 cookie")
	}
	sess2 := WebSession{Cookie: "ttwid=xyz"}
	if got := doubaoLoginCookie(sess2); got != "" {
		t.Errorf("缺少 sessionid 应返回空，got %q", got)
	}
}

func TestDoubaoTaskFromDetail(t *testing.T) {
	raw := `{"data":{"tasks":[{"campaign_code":"chat_activity"},{"campaign_code":"daily_signin","daily_checkin":{"checked_in_today":false,"continuous_days":3,"reward":{"reward_amount":200}}}]}}`
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	task := doubaoTaskFromDetail(m)
	if task == nil {
		t.Fatal("应找到 daily_signin 任务")
	}
	if doubaoCheckedToday(task) {
		t.Error("checked_in_today=false 不应判为已签")
	}
	points, streak := doubaoTaskReward(task)
	if points != 200 || streak != 3 {
		t.Errorf("reward=%d streak=%d, want 200/3", points, streak)
	}
}

func TestDoubaoCheckedTodayAuthority(t *testing.T) {
	// task_status=3 不能覆盖明确的 checked_in_today=false。
	task := map[string]any{
		"task_status": float64(3),
		"daily_checkin": map[string]any{"checked_in_today": false},
	}
	if doubaoCheckedToday(task) {
		t.Error("明确的 false 不应被 task_status=3 覆盖")
	}
	task2 := map[string]any{"daily_checkin": map[string]any{"checked_in_today": true}}
	if !doubaoCheckedToday(task2) {
		t.Error("true 应判为已签")
	}
}
