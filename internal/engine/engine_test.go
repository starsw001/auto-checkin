package engine

import (
	"context"
	"errors"
	"testing"

	"auto-checkin/internal/adapter"
	"auto-checkin/internal/credential"
)

// fakeTraeAdapter 模拟网页令牌领取失败、桌面令牌成功的场景。
type fakeTraeAdapter struct {
	calls   int
	desktop bool
}

func (f *fakeTraeAdapter) Name() string           { return "Trae CN" }
func (f *fakeTraeAdapter) Kind() adapter.CredKind { return adapter.CredDesktopToken }
func (f *fakeTraeAdapter) Domain() string         { return "" }

func (f *fakeTraeAdapter) Checkin(_ context.Context, auth adapter.Auth) (adapter.Result, error) {
	f.calls++
	if auth.Extra["source"] == "website" {
		return adapter.Result{Product: f.Name(), Status: adapter.StatusError,
				Message: "领取失败 code=9004: order params"},
			errors.Join(adapter.ErrTraeWebClaimNeedsDesktop, errors.New("9004"))
	}
	f.desktop = true
	return adapter.Result{Product: f.Name(), Status: adapter.StatusSuccess, Points: 100, Message: "签到成功"}, nil
}

// stubProvider 总是返回网页来源的凭据，避免触发真实网络。
type stubProvider struct{}

func (stubProvider) Resolve(_ context.Context, _ adapter.Adapter) (adapter.Auth, error) {
	return adapter.Auth{Token: "jwt", Extra: map[string]string{"source": "website"},
		Account: adapter.AccountInfo{LoggedIn: true}}, nil
}

func TestRunOneFallsBackToDesktopOnWebClaimFailure(t *testing.T) {
	old := resolveDesktopCred
	resolveDesktopCred = func(context.Context, string) (adapter.Auth, error) {
		return adapter.Auth{Token: "desktop"}, nil
	}
	defer func() { resolveDesktopCred = old }()

	f := &fakeTraeAdapter{}
	res := runOne(context.Background(), f, stubProvider{})
	if res.Status != adapter.StatusSuccess || res.Points != 100 {
		t.Fatalf("应回退桌面端并成功，实际 status=%s points=%d msg=%s", res.Status, res.Points, res.Message)
	}
	if f.calls != 2 || !f.desktop {
		t.Fatalf("应调用两次 Checkin（网页失败 + 桌面成功），实际 calls=%d desktop=%v", f.calls, f.desktop)
	}
}

func TestRunOneKeepsErrorWhenDesktopUnavailable(t *testing.T) {
	old := resolveDesktopCred
	resolveDesktopCred = func(context.Context, string) (adapter.Auth, error) {
		return adapter.Auth{}, errors.New("桌面端未登录")
	}
	defer func() { resolveDesktopCred = old }()

	f := &fakeTraeAdapter{}
	res := runOne(context.Background(), f, stubProvider{})
	if res.Status != adapter.StatusError || !res.NeedsAttention {
		t.Fatalf("桌面端不可用时应保留失败并标记需关注，实际 %+v", res)
	}
	if f.calls != 1 {
		t.Fatalf("不应重复调用 Checkin，实际 %d", f.calls)
	}
}

var _ credential.Provider = stubProvider{}
