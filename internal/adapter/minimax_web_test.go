package adapter

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMiniMaxWebCred(t *testing.T) {
	sess := WebSession{
		Site: MiniMaxWebSite,
		LocalStorage: map[string]string{
			"_token":            "web-token-abc",
			"user_detail_agent": `{"token":"inner-token","realUserID":"123456789001","nickname":"小明","op_ticket":"ticket-1"}`,
		},
	}
	token, uid, detail := minimaxWebCred(sess)
	if token != "web-token-abc" {
		t.Fatalf("token 应优先取 _token，实际 %q", token)
	}
	if uid != "123456789001" {
		t.Fatalf("uid 应取 realUserID，实际 %q", uid)
	}
	if detail.Nickname != "小明" || detail.OpTicket != "ticket-1" {
		t.Fatalf("details 解析失败: %+v", detail)
	}
}

func TestMiniMaxWebCredFallbackTokenAndUID(t *testing.T) {
	// _token 为空时回退 user_detail_agent.token；realUserID 为空时回退 userID。
	sess := WebSession{
		Site: MiniMaxWebSite,
		LocalStorage: map[string]string{
			"user_detail_agent": `{"token":"inner-token","userID":"uid-2"}`,
		},
	}
	token, uid, _ := minimaxWebCred(sess)
	if token != "inner-token" || uid != "uid-2" {
		t.Fatalf("回退解析失败: token=%q uid=%q", token, uid)
	}
}

func TestMiniMaxWebHeadersUseTokenHeader(t *testing.T) {
	// 网页 token 通常不是 mmoat_ 前缀，应走 token 请求头而非 Authorization。
	_, h := minimaxHeaders(minimaxStatusPath, "123", "web-token-abc", "GET", "", 1700000000000, nil)
	if h["token"] != "web-token-abc" {
		t.Fatalf("网页 token 应放 token 头，实际 %+v", h)
	}
	if h["Authorization"] != "" {
		t.Fatalf("非 mmoat_ token 不应有 Authorization 头，实际 %q", h["Authorization"])
	}
	// 桌面 token 仍走 Bearer。
	_, h2 := minimaxHeaders(minimaxStatusPath, "123", "mmoat_xxx", "GET", "", 1700000000000, nil)
	if h2["Authorization"] != "Bearer mmoat_xxx" {
		t.Fatalf("mmoat_ token 应走 Bearer，实际 %+v", h2)
	}
}

func TestMiniMaxWebResolveNoSessionFallsBack(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp) // 无网页会话
	t.Setenv("USERPROFILE", tmp)  // 无桌面端 auth.json
	t.Setenv("HOME", tmp)
	t.Setenv("APPDATA", tmp) // 无桌面端配置文件
	a := NewMiniMaxWebAdapter(NewMiniMaxAdapter())
	_, err := a.ResolveCred(context.Background())
	if err == nil || !strings.Contains(err.Error(), "网页登录态") {
		t.Fatalf("两种登录态都没有时应返回可回退的错误，实际 %v", err)
	}
}

func TestMiniMaxWebSite(t *testing.T) {
	a := NewMiniMaxWebAdapter(NewMiniMaxAdapter())
	if a.WebSessionSite() != MiniMaxWebSite {
		t.Fatalf("站点标识应为 %q，实际 %q", MiniMaxWebSite, a.WebSessionSite())
	}
	if a.Name() != minimaxProduct {
		t.Fatalf("产品名应保持 %q，实际 %q", minimaxProduct, a.Name())
	}
}

// 回归测试：首次网页登录时磁盘上还没有 web_minimax.json，校验必须使用
// 内存中待落盘的会话。旧实现从磁盘再读一次，必然返回「登录态不存在」，
// 导致会话永远保存不下来、界面一直显示「需要登录」。
func TestMiniMaxValidateWebSessionUsesInMemorySession(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())
	a := NewMiniMaxWebAdapter(NewMiniMaxAdapter())
	sess := WebSession{
		Site: MiniMaxWebSite,
		LocalStorage: map[string]string{
			"_token":            "fake-web-token",
			"user_detail_agent": `{"token":"fake-web-token","realUserID":"fake-uid"}`,
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	err := a.ValidateWebSession(ctx, sess)
	if err == nil {
		t.Fatal("假 token 不应通过校验")
	}
	if strings.Contains(err.Error(), "登录态不存在") {
		t.Fatalf("校验仍从磁盘读取会话，首次登录会死循环: %v", err)
	}
}

func TestFindFullSessionValidatorForMiniMax(t *testing.T) {
	Register(NewMiniMaxWebAdapter(NewMiniMaxAdapter()))
	if FindFullSessionValidator(MiniMaxWebSite) == nil {
		t.Fatal("MiniMax 应实现 FullWebSessionValidator，供保存前校验待落盘会话")
	}
}

// 回归测试：没有网页会话时，包装适配器必须回退到桌面端 OAuth token。
// v37 曾因包装器只返回 ErrNoCredential 而让 MultiProvider 转去调用
// ResolveDesktop("MiniMax Code")，那里并不认识这个名字，桌面端已登录也显示
// 「需要登录」。
func TestMiniMaxWebFallsBackToDesktopCred(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("LOCALAPPDATA", tmp) // 确保没有 web_minimax.json
	home := filepath.Join(tmp, "home")
	appdata := filepath.Join(tmp, "appdata")
	authDir := filepath.Join(home, ".minimax", "auth", "prod", "cn", "mcode-public")
	cfgDir := filepath.Join(appdata, "MiniMax")
	for _, dir := range []string{authDir, cfgDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	expMs := time.Now().Add(time.Hour).UnixMilli()
	authJSON := fmt.Sprintf(`{"records":{"default":{"accessToken":"mmoat_desktop_token","expiresAtMs":%d}}}`, expMs)
	if err := os.WriteFile(filepath.Join(authDir, "auth.json"), []byte(authJSON), 0600); err != nil {
		t.Fatal(err)
	}
	cfgJSON := `{"sharedUser":{"realUserID":"desktop-uid-001","subUserName":"Allen"}}`
	if err := os.WriteFile(filepath.Join(cfgDir, "minimax-agent-cn-config.json"), []byte(cfgJSON), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", appdata)

	a := NewMiniMaxWebAdapter(NewMiniMaxAdapter())
	auth, err := a.ResolveCred(context.Background())
	if err != nil {
		t.Fatalf("桌面端回退不应报错: %v", err)
	}
	if !auth.Account.LoggedIn || auth.Token != "mmoat_desktop_token" {
		t.Fatalf("应回退到桌面端凭据，实际 %+v", auth)
	}
	// 桌面端实现把 uid 放在 Extra（Account.UID 未填），这里按真实行为校验。
	if auth.Account.Name != "Allen" || auth.Extra["minimax_uid"] != "desktop-uid-001" {
		t.Fatalf("桌面端账号信息不正确: %+v / %+v", auth.Account, auth.Extra)
	}
	if !strings.Contains(auth.Account.Note, "桌面端") {
		t.Fatalf("来源应标记为桌面端，实际 %q", auth.Account.Note)
	}
}
