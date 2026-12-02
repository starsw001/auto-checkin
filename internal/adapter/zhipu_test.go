package adapter

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestResolveZhipuTokenHintIsMachineIndependent 保证未配置智谱令牌时给出的
// 提示只写通用路径，不把当前 Windows 用户名暴露给别的电脑。
func TestResolveZhipuTokenHintIsMachineIndependent(t *testing.T) {
	t.Setenv("CHECKIN_DATA_DIR", t.TempDir())
	t.Setenv("CHATGLM_TOKEN", "")

	_, err := resolveZhipuToken()
	if err == nil {
		t.Fatal("expected an error when no token is configured")
	}
	msg := err.Error()
	if !strings.Contains(msg, zhipuTokenHint()) {
		t.Fatalf("error %q does not contain machine-independent hint %q", msg, zhipuTokenHint())
	}
	if strings.Contains(msg, `C:\Users\`) {
		t.Fatalf("error leaks an absolute Windows user path: %q", msg)
	}
	if home, herr := os.UserHomeDir(); herr == nil {
		if name := filepath.Base(home); name != "" && strings.Contains(msg, name) {
			t.Fatalf("error leaks current username %q: %q", name, msg)
		}
	}
}
