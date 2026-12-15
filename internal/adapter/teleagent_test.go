package adapter

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTeleagentCredentialFromCookie(t *testing.T) {
	sess := WebSession{Cookie: "a=1; operationToken=tok123; b=2"}
	tok, _, ok := teleagentCredential(sess)
	if !ok || tok != "tok123" {
		t.Errorf("cookie token = %q, %v; want tok123", tok, ok)
	}
}

func TestTeleagentCredentialFromParentDomain(t *testing.T) {
	// 2026-12-15 实测：token 在父域 .teleai.com.cn，通用 cookie 串可能为空。
	sess := WebSession{
		Cookie: "agent.teleai.com.cn=acw_tc; a=1",
		CookiesByDomain: map[string]string{
			"teleai.com.cn": "operToken=op; operationToken=real-token",
		},
	}
	tok, cookie, ok := teleagentCredential(sess)
	if !ok || tok != "real-token" {
		t.Errorf("parent-domain token = %q, %v; want real-token", tok, ok)
	}
	if !strings.Contains(cookie, "operationToken=real-token") {
		t.Errorf("合并 cookie 缺少 token: %q", cookie)
	}
}

func TestTeleagentCredentialFromLocalStorage(t *testing.T) {
	sess := WebSession{Cookie: "a=1", LocalStorage: map[string]string{"operToken": "ls-token"}}
	tok, _, ok := teleagentCredential(sess)
	if !ok || tok != "ls-token" {
		t.Errorf("localStorage token = %q, %v; want ls-token", tok, ok)
	}
	empty := WebSession{}
	if _, _, ok := teleagentCredential(empty); ok {
		t.Error("空会话不应有凭据")
	}
}

func TestDedupeCookie(t *testing.T) {
	got := dedupeCookie("a=1; b=2; a=1; c=3")
	if got != "a=1; b=2; c=3" {
		t.Errorf("dedupeCookie = %q", got)
	}
}

func TestTeleagentExpired(t *testing.T) {
	cases := []struct {
		body string
		want bool
	}{
		{`{"code":"4001"}`, true},
		{`{"code":4001}`, true},
		{`{"code":0}`, false},
		{`{"data":{"current_points_balance":100}}`, false},
	}
	for _, c := range cases {
		var m map[string]any
		_ = json.Unmarshal([]byte(c.body), &m)
		if got := teleagentExpired(m); got != c.want {
			t.Errorf("teleagentExpired(%s) = %v, want %v", c.body, got, c.want)
		}
	}
}

func TestTeleagentClaimable(t *testing.T) {
	cases := []struct {
		body string
		want bool
	}{
		{`{"action_status":"incomplete","action_type":"task"}`, true},
		{`{"action_status":"not_joined"}`, true},
		{`{"action_status":"fixed"}`, true},
		{`{"action_status":"incomplete","action_type":"web"}`, false},
		{`{"action_status":"claimed"}`, false},
		{`{}`, false},
	}
	for _, c := range cases {
		var m map[string]any
		_ = json.Unmarshal([]byte(c.body), &m)
		if got := teleagentClaimable(m); got != c.want {
			t.Errorf("teleagentClaimable(%s) = %v, want %v", c.body, got, c.want)
		}
	}
}

func TestTeleagentJumpURL(t *testing.T) {
	// 2026-12-15 修正：桌面端前缀要换成 web 门户前缀，不能只删掉。
	got := teleagentJumpURL("/superCowork/sapi/user/portal/companyStore/checkTask?type=daily_login")
	want := teleagentBase + "/meter/super-agent/user/portal/companyStore/checkTask?type=daily_login"
	if got != want {
		t.Errorf("jump url = %q, want %q", got, want)
	}
	// 已是门户前缀的不重复添加。
	got1 := teleagentJumpURL("/meter/super-agent/user/portal/companyStore/claim")
	if got1 != teleagentBase+"/meter/super-agent/user/portal/companyStore/claim" {
		t.Errorf("portal prefix duplicated: %q", got1)
	}
	got2 := teleagentJumpURL("https://agent.teleai.com.cn/act/claim")
	if got2 != "https://agent.teleai.com.cn/act/claim" {
		t.Errorf("absolute url changed: %q", got2)
	}
}

func TestTeleagentActivities(t *testing.T) {
	raw := `{"data":{"activity_data":[{"action_status":"incomplete"}]}}`
	var m map[string]any
	_ = json.Unmarshal([]byte(raw), &m)
	if got := len(teleagentActivities(m)); got != 1 {
		t.Errorf("activities = %d, want 1", got)
	}
}
