package credential

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"auto-checkin/internal/adapter"
)

// Provider locates credentials for a product adapter.
type Provider interface {
	Resolve(ctx context.Context, a adapter.Adapter) (adapter.Auth, error)
}

// MultiProvider dispatches by credential kind.
type MultiProvider struct {
	CookieDir string // directory holding cookies/<domain>.json
}

// Resolve returns credentials for the adapter based on its kind.
func (p *MultiProvider) Resolve(ctx context.Context, a adapter.Adapter) (adapter.Auth, error) {
	// 自带凭据解析器的适配器优先（秒悟 Web 登录态、WorkBuddy 网页会话、智谱令牌等）。
	// 若解析器明确返回 ErrNoCredential，继续走该适配器原本的凭据类型；
	// WorkBuddy 借此实现「网页登录优先、桌面端令牌回退」。
	if r, ok := a.(adapter.CredentialResolver); ok {
		auth, err := r.ResolveCred(ctx)
		if err == nil || !errors.Is(err, adapter.ErrNoCredential) {
			return auth, err
		}
	}
	switch a.Kind() {
	case adapter.CredCookie:
		return p.resolveCookie(a.Domain())
	case adapter.CredDesktopToken:
		return ResolveDesktop(ctx, a.Name())
	case adapter.CredSignToken:
		if r, ok := a.(adapter.CredentialResolver); ok {
			return r.ResolveCred(ctx)
		}
		return adapter.Auth{}, nil
	default:
		return adapter.Auth{}, nil
	}
}

// resolveCookie 从本地 cookies 目录读取指定域的 Cookie 列表并转换为 Auth。
func (p *MultiProvider) resolveCookie(domain string) (adapter.Auth, error) {
	dir := p.CookieDir
	if dir == "" {
		dir = "cookies"
	}
	cands := []string{filepath.Join(dir, domain+".json")}
	if len(domain) > 1 && domain[0] == '.' {
		cands = append(cands, filepath.Join(dir, domain[1:]+".json"))
	}
	for _, path := range cands {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var cs []adapter.Cookie
		if err := json.Unmarshal(data, &cs); err != nil {
			return adapter.Auth{}, err
		}
		return adapter.Auth{Cookies: cs}, nil
	}
	return adapter.Auth{}, nil
}
