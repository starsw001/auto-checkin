package adapter

import (
	"context"
	"strings"
)

// DesktopSpec describes a desktop-client token based check-in (CredDesktopToken).
type DesktopSpec struct {
	DisplayName string
	BaseURL     string
	// AuthHeader builds request headers from the resolved token and extra fields
	// (e.g. uid, domain) captured during credential resolution.
	AuthHeader func(token string, extra map[string]string) map[string]string
	// StatusMethod/StatusPath query check-in status first (optional).
	StatusMethod string
	StatusPath   string
	// ParseStatus interprets the status response.
	ParseStatus func(code int, body []byte) (already, inactive bool, err error)
	// ClaimMethod/ClaimPath perform the actual claim.
	ClaimMethod string
	ClaimPath   string
	// ParseClaim interprets the claim response.
	ParseClaim func(code int, body []byte) (points int, already bool, err error)
	Verified   bool
}

// DesktopAdapter runs a DesktopSpec as an Adapter (CredDesktopToken).
type DesktopAdapter struct{ spec DesktopSpec }

// NewDesktopAdapter 按给定的桌面端签到配置创建适配器。
func NewDesktopAdapter(s DesktopSpec) *DesktopAdapter { return &DesktopAdapter{spec: s} }

// Name 返回产品展示名。
func (d *DesktopAdapter) Name() string { return d.spec.DisplayName }

// Kind 返回所需凭据类型（桌面端令牌）。
func (d *DesktopAdapter) Kind() CredKind { return CredDesktopToken }

// Domain 返回空字符串，桌面端令牌不绑定浏览器域。
func (d *DesktopAdapter) Domain() string { return "" }

// baseURL prefers the endpoint resolved from the local credential (extra),
// falling back to the spec's fixed BaseURL.
func (d *DesktopAdapter) baseURL(auth Auth) string {
	if ep := auth.Extra["endpoint"]; ep != "" {
		return strings.TrimRight(ep, "/")
	}
	return strings.TrimRight(d.spec.BaseURL, "/")
}

// Checkin 执行桌面端签到：按需查状态、构造请求头、领取积分并归一化为 Result。
func (d *DesktopAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	if !d.spec.Verified && !allowUnverified() {
		return Result{Product: d.Name(), Status: StatusSkipped,
			Message: "签到接口待验证（设 ALLOW_UNVERIFIED=1 可试运行）"}, nil
	}
	token := auth.Token
	if token == "" {
		return Result{Product: d.Name(), Status: StatusSkipped, Message: "未找到桌面端登录态"}, nil
	}
	headers := d.spec.AuthHeader(token, auth.Extra)
	base := d.baseURL(auth)

	// 1) optional status query (detect already / inactive before claiming)
	if d.spec.StatusPath != "" {
		method := d.spec.StatusMethod
		if method == "" {
			method = "POST"
		}
		resp, body, err := DoRequest(ctx, method, base+d.spec.StatusPath, headers, nil, 3)
		if err == nil {
			already, inactive, perr := d.spec.ParseStatus(resp.StatusCode, body)
			if inactive {
				return Result{Product: d.Name(), Status: StatusInactive, Message: "当前无签到活动"}, nil
			}
			if already {
				return Result{Product: d.Name(), Status: StatusAlready, Message: "今日已签到"}, nil
			}
			if perr != nil {
				return Result{Product: d.Name(), Status: StatusError,
					Message:        perr.Error(),
					NeedsAttention: true}, perr
			}
		}
	}

	// 2) claim
	method := d.spec.ClaimMethod
	if method == "" {
		method = "POST"
	}
	resp, body, err := DoRequest(ctx, method, base+d.spec.ClaimPath, headers, nil, 3)
	if err != nil {
		return Result{Product: d.Name(), Status: StatusError,
			Message:        err.Error(),
			NeedsAttention: true}, err
	}
	points, already, cerr := d.spec.ParseClaim(resp.StatusCode, body)
	if cerr != nil {
		return Result{Product: d.Name(), Status: StatusError,
			Message:        cerr.Error(),
			NeedsAttention: true}, cerr
	}
	if already {
		return Result{Product: d.Name(), Status: StatusAlready, Message: "今日已签到"}, nil
	}
	return Result{Product: d.Name(), Status: StatusSuccess, Points: points, Message: "签到成功"}, nil
}
