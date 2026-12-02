package adapter

import (
	"context"
	"net/http"
)

// Endpoint describes one HTTP step in a check-in flow.
type Endpoint struct {
	Method      string
	URL         string
	NeedCookies []string // cookie names required; missing -> skip
	// Eval interprets the response. Return values:
	//  points   - points granted (0 if none)
	//  already  - true if already claimed today
	//  inactive - true if no active check-in activity
	//  done     - true if this step completed the flow successfully
	//  err      - hard error
	Eval func(resp *http.Response, body []byte) (points int, already, inactive, done bool, err error)
}

// Spec is a declarative description of a browser-cookie based check-in flow.
type Spec struct {
	DisplayName string
	Domain      string
	Endpoints   []Endpoint
	Verified    bool // false => will not run unless ALLOW_UNVERIFIED=1
}

// SpecAdapter runs a Spec as an Adapter (CredCookie).
type SpecAdapter struct{ spec Spec }

// NewSpecAdapter 按配置创建基于 Cookie 的通用适配器。
func NewSpecAdapter(s Spec) *SpecAdapter { return &SpecAdapter{spec: s} }

// Name 返回配置中的产品展示名。
func (a *SpecAdapter) Name() string { return a.spec.DisplayName }

// Kind 返回所需凭据类型（Cookie）。
func (a *SpecAdapter) Kind() CredKind { return CredCookie }

// Domain 返回配置中的 Cookie 域名。
func (a *SpecAdapter) Domain() string { return a.spec.Domain }

// Checkin 按配置依次请求签到接口，并归一化为 Result。
func (a *SpecAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	if !a.spec.Verified && !allowUnverified() {
		return Result{Product: a.Name(), Status: StatusSkipped,
			Message: "签到接口待验证（设 ALLOW_UNVERIFIED=1 可试运行）"}, nil
	}
	cookies := auth.Cookies
	byName := map[string]string{}
	for _, c := range cookies {
		byName[c.Name] = c.Value
	}
	for _, ep := range a.spec.Endpoints {
		for _, n := range ep.NeedCookies {
			if _, ok := byName[n]; !ok {
				return Result{Product: a.Name(), Status: StatusSkipped,
					Message:        "缺少必要 Cookie: " + n,
					NeedsAttention: true}, nil
			}
		}
		headers := map[string]string{"User-Agent": "auto-checkin/0.1"}
		if h := CookieHeader(cookies); h != "" {
			headers["Cookie"] = h
		}
		resp, body, err := DoRequest(ctx, ep.Method, ep.URL, headers, nil, 3)
		if err != nil {
			return Result{Product: a.Name(), Status: StatusError,
				Message:        err.Error(),
				NeedsAttention: true}, err
		}
		points, already, inactive, done, evalErr := ep.Eval(resp, body)
		if evalErr != nil {
			return Result{Product: a.Name(), Status: StatusError,
				Message:        evalErr.Error(),
				NeedsAttention: true}, evalErr
		}
		if inactive {
			return Result{Product: a.Name(), Status: StatusInactive, Message: "当前无签到活动"}, nil
		}
		if already {
			return Result{Product: a.Name(), Status: StatusAlready, Message: "今日已签到"}, nil
		}
		if done || points > 0 {
			return Result{Product: a.Name(), Status: StatusSuccess, Points: points, Message: "签到成功"}, nil
		}
	}
	return Result{Product: a.Name(), Status: StatusSuccess, Message: "流程完成"}, nil
}

// GenericEval treats any 2xx as a successful completion (smoke-test default).
func GenericEval(resp *http.Response, body []byte) (int, bool, bool, bool, error) {
	if resp.StatusCode >= 400 {
		return 0, false, false, false, &HTTPError{Code: resp.StatusCode, Body: string(body)}
	}
	return 0, false, false, true, nil
}
