package engine

import (
	"context"
	"errors"
	"strings"

	"auto-checkin/internal/adapter"
	"auto-checkin/internal/credential"
	"auto-checkin/internal/notify"
)

// Run iterates the given adapters, resolving credentials and performing check-in.
func Run(ctx context.Context, adapters []adapter.Adapter, prov credential.Provider,
	enabled func(string) bool, log *notify.Logger) []adapter.Result {
	results := make([]adapter.Result, 0, len(adapters))
	for _, a := range adapters {
		if enabled != nil && !enabled(a.Name()) {
			continue
		}
		res := runOne(ctx, a, prov)
		results = append(results, res)
		if log != nil {
			log.Record(res)
		}
	}
	return results
}

// resolveDesktopCred 默认为 credential.ResolveDesktop；抽成变量便于单测替换。
var resolveDesktopCred = credential.ResolveDesktop

// runOne 为单个适配器解析凭据并执行签到，把异常归一化为 Result。
func runOne(ctx context.Context, a adapter.Adapter, prov credential.Provider) adapter.Result {
	auth, err := prov.Resolve(ctx, a)
	if err != nil {
		return adapter.Result{Product: a.Name(), Status: adapter.StatusError,
			Message:        "读取凭据失败: " + err.Error(),
			NeedsAttention: true}
	}
	if auth.Empty(a.Kind()) {
		return adapter.Result{Product: a.Name(), Status: adapter.StatusSkipped,
			Message: "未找到凭据（cookie 文件缺失或桌面端未登录）"}
	}
	res, err := a.Checkin(ctx, auth)
	if err != nil {
		// 网页令牌无法完成领取（如 Trae 的 9004）：改用桌面端令牌重试一次。
		// 这类平台网页端只够查状态/余额，真正的下单必须带设备绑定。
		if errors.Is(err, adapter.ErrTraeWebClaimNeedsDesktop) {
			// 回退桌面端令牌；把桌面端失败的真实原因一并展示，
			// 否则界面只剩一句 9004，用户无法判断是平台改了还是桌面端掉了。
			if deskAuth, derr := resolveDesktopCred(ctx, a.Name()); derr == nil {
				r2, e2 := a.Checkin(ctx, deskAuth)
				if e2 == nil && r2.Status != adapter.StatusError {
					return r2
				}
				switch {
				case r2.Message != "":
					if containsAny(r2.Message, "1001", "401", "authenticate") {
						// 桌面端令牌过期：这是可在本机恢复的，引导用户打开客户端刷新令牌。
						res.Message += "；桌面端令牌已失效（" + r2.Message + "）" +
							"。请打开并登录 Trae CN 客户端（保持运行）后再试：网页端领取接口已被平台停用，只有客户端令牌能领"
					} else {
						res.Message += "；桌面端令牌也不可用：" + r2.Message
					}
				case e2 != nil:
					res.Message += "；桌面端令牌回退失败：" + e2.Error()
				}
			} else {
				// 桌面端也不可用：给出可操作的提示，而不是只报 9004。
				res.Message += "；桌面端令牌不可用（" + derr.Error() +
					"），请登录 Trae 桌面客户端，或到网页端手动签到"
			}
		}
		res.NeedsAttention = true
	}
	return res
}

// containsAny 判断 s 是否包含任一子串（用于识别错误码/关键词）。
func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if sub != "" && strings.Contains(s, sub) {
			return true
		}
	}
	return false
}
