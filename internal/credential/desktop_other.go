//go:build !windows

package credential

import (
	"context"
	"fmt"

	"auto-checkin/internal/adapter"
)

// ResolveDesktop resolves a desktop-client token. Only Windows is implemented so far.
func ResolveDesktop(ctx context.Context, name string) (adapter.Auth, error) {
	return adapter.Auth{}, fmt.Errorf("桌面端凭据解析仅支持 Windows（%s 暂未实现）", name)
}
