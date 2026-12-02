package adapter

import (
	"context"
	"strings"
	"testing"
)

func TestAStudioWebSite(t *testing.T) {
	a := NewAStudioWebAdapter(NewAStudioAdapter())
	if a.WebSessionSite() != AStudioWebSite {
		t.Fatalf("站点标识应为 %q，实际 %q", AStudioWebSite, a.WebSessionSite())
	}
	if a.Name() != astudioProduct {
		t.Fatalf("产品名应保持 %q，实际 %q", astudioProduct, a.Name())
	}
}

func TestCookieField(t *testing.T) {
	c := "ssoSessionId=abc123; account_id=u-9; sso_sessionid=abc123; token=t1"
	cases := map[string]string{
		"ssoSessionId": "abc123",
		"account_id":   "u-9",
		"token":        "t1",
		"missing":      "",
	}
	for name, want := range cases {
		if got := cookieField(c, name); got != want {
			t.Fatalf("cookieField(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestAStudioWebSessionCred(t *testing.T) {
	sess := WebSession{Cookie: "account_id=u-1; ssoSessionId=s-1"}
	sso, account := astudioWebSessionCred(sess)
	if sso != "s-1" || account != "u-1" {
		t.Fatalf("sso=%q account=%q", sso, account)
	}
	// 只有 sso_sessionid 的历史会话也要能取到。
	sso, _ = astudioWebSessionCred(WebSession{Cookie: "sso_sessionid=s-2"})
	if sso != "s-2" {
		t.Fatalf("回退 sso_sessionid 失败: %q", sso)
	}
}

func TestAStudioHeadersForAuth(t *testing.T) {
	webAuth := Auth{Token: "sso", Extra: map[string]string{
		"source":          "website",
		"astudio_sso":     "sso",
		"astudio_account": "u-1",
		"astudio_cookie":  "ssoSessionId=sso; account_id=u-1",
	}}
	h := astudioHeadersForAuth(webAuth)
	if h["clientType"] != "23" || h["X-Client-Type"] != "web" {
		t.Fatalf("网页身份头不正确: %v", h)
	}
	if h["Cookie"] != "ssoSessionId=sso; account_id=u-1" {
		t.Fatalf("Cookie 应原样透传，实际 %q", h["Cookie"])
	}

	deskAuth := Auth{Token: "tok", Extra: map[string]string{"astudio_sso": "sso", "astudio_account": "u-1"}}
	dh := astudioHeadersForAuth(deskAuth)
	if dh["clientType"] != "21" {
		t.Fatalf("桌面端身份头应保持 21，实际 %q", dh["clientType"])
	}
	if !strings.Contains(dh["Cookie"], "token=tok") {
		t.Fatalf("桌面端 Cookie 应包含 token: %q", dh["Cookie"])
	}
}

func TestAStudioWebResolveFallsBack(t *testing.T) {
	// 没有网页会话时应回退到桌面客户端会话文件（本包内直接调用），
	// 绝不能落到 MultiProvider 的 ResolveDesktop，否则会报
	// 「未知桌面端产品: 讯飞星辰 AStudio」。
	a := NewAStudioWebAdapter(NewAStudioAdapter())
	auth, err := a.ResolveCred(context.Background())
	if err == nil {
		if !auth.Account.LoggedIn || auth.Token == "" {
			t.Fatalf("解析成功但凭据不完整: %+v", auth)
		}
		return // 命中网页会话或桌面会话，均属正常
	}
	if strings.Contains(err.Error(), "未知桌面端产品") {
		t.Fatalf("回退链路不应报未知桌面端产品: %v", err)
	}
	if !strings.Contains(err.Error(), "网页登录态") {
		t.Fatalf("错误应说明缺少网页登录态: %v", err)
	}
}
