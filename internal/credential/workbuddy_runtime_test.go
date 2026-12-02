package credential

import (
	"strings"
	"testing"
)

func TestLastJSONObject(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{`{"ok":true}`, `{"ok":true}`},
		{"activation-log launch version=5.12.1\n{\"ok\":true,\"accessToken\":\"a\"}\nmore log", `{"ok":true,"accessToken":"a"}`},
		{`log {"a":{"b":1},"c":"}"} tail`, `{"a":{"b":1},"c":"}"}`},
		{`no json here`, ``},
	}
	for _, c := range cases {
		got := string(lastJSONObject([]byte(c.in)))
		if got != c.want {
			t.Fatalf("lastJSONObject(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestWorkBuddyRuntimePrefersAppExe(t *testing.T) {
	// 5.12.x 起安装根的 WorkBuddy.exe 只是启动器，会打印 activation-log；
	// 必须优先使用 WorkBuddy-app.exe（含 versions\<ver>\ 布局）。
	cands := workbuddyRuntimeCandidates()
	if len(cands) == 0 {
		t.Fatal("候选列表为空")
	}
	first := strings.ToLower(cands[0])
	if !strings.Contains(first, "workbuddy-app.exe") {
		t.Fatalf("首个候选应为 WorkBuddy-app.exe，实际 %q", cands[0])
	}
}
