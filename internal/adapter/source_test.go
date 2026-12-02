package adapter

import "testing"

// TestLoginSourceByKind 验证按凭据类型推断登录来源。
func TestLoginSourceByKind(t *testing.T) {
	cases := []struct {
		name string
		a    Adapter
		want string
	}{
		{"Web cookie（华为）", NewHuaweiAdapter(), LoginViaWeb},
		{"Web cookie（小浣熊）", NewRaccoonAdapter(), LoginViaWeb},
		{"桌面端（MiniMax）", NewMiniMaxAdapter(), LoginViaDesktop},
		{"桌面端（讯飞）", NewAStudioAdapter(), LoginViaDesktop},
	}
	for _, c := range cases {
		if got := LoginSource(c.a, Auth{}); got != c.want {
			t.Errorf("%s: 期望 %q，实际 %q", c.name, c.want, got)
		}
	}
}

// TestLoginSourceFromExtra 验证适配器自报来源优先于类型推断。
//
// 智谱有三条取凭据的路（桌面端 / 本地令牌文件 / 浏览器 cookie），
// 只看 Kind 无法区分，必须用它写进 Extra["source"] 的真实来源。
func TestLoginSourceFromExtra(t *testing.T) {
	z := NewZhipuAdapter() // Kind 是 CredSignToken，默认会推断成 Web
	cases := map[string]string{
		"desktop": LoginViaDesktop,
		"session": LoginViaDesktop,
		"browser": LoginViaBrowser,
		"web":     LoginViaBrowser,
		"file":    LoginViaToken,
		"env":     LoginViaToken,
	}
	for src, want := range cases {
		auth := Auth{Extra: map[string]string{"source": src}}
		if got := LoginSource(z, auth); got != want {
			t.Errorf("source=%s: 期望 %q，实际 %q", src, want, got)
		}
	}
	// 没有 source 时退回类型推断（CredSignToken → Web）。
	if got := LoginSource(z, Auth{}); got != LoginViaWeb {
		t.Errorf("无 source 时应退回 Web，实际 %q", got)
	}
}

// TestLoginSourceEdgeCases 验证空值不会 panic。
func TestLoginSourceEdgeCases(t *testing.T) {
	if got := LoginSource(nil, Auth{}); got != "" {
		t.Errorf("nil adapter 应返回空串，实际 %q", got)
	}
	// Extra 为 nil 时不能 panic。
	if got := LoginSource(NewHuaweiAdapter(), Auth{Extra: nil}); got != LoginViaWeb {
		t.Errorf("Extra 为 nil 时应按 Kind 推断，实际 %q", got)
	}
	// 未知 source 值退回 Kind 推断。
	auth := Auth{Extra: map[string]string{"source": "whatever"}}
	if got := LoginSource(NewMiniMaxAdapter(), auth); got != LoginViaDesktop {
		t.Errorf("未知 source 应退回桌面端，实际 %q", got)
	}
}
