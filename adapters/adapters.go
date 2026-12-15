// Package adapters registers every supported product adapter.
package adapters

import (
	"encoding/json"
	"fmt"
	"strings"

	"auto-checkin/internal/adapter"
)

// desktopSpecs are the desktop-client token based products (策略 B).
// WorkBuddy/CodeBuddy and Qoder CN reuse the reference implementations' endpoints.
var desktopSpecs = []adapter.DesktopSpec{
	{
		DisplayName: "WorkBuddy/CodeBuddy",
		// BaseURL 由本地凭据里的 endpoint 决定（extra["endpoint"]），缺省回落 copilot.tencent.com。
		BaseURL:  "https://copilot.tencent.com",
		Verified: true,
		// 桌面端令牌用 Bearer，网页登录用同域 Cookie；统一由 WorkBuddyHeaders
		// 按 extra["source"] 分流，避免签到/积分/成长中心三处鉴权漂移。
		AuthHeader: adapter.WorkBuddyHeaders,
		// 先查状态：活动是否开启、今天是否已签；再领取。
		StatusMethod: "POST",
		StatusPath:   "/v2/billing/meter/checkin-activity-status",
		ParseStatus: func(code int, body []byte) (bool, bool, error) {
			if code == 401 || code == 403 {
				return false, false, fmt.Errorf("认证被拒（HTTP %d），请检查客户端登录状态", code)
			}
			if code < 200 || code >= 300 {
				return false, false, fmt.Errorf("状态接口异常 HTTP %d: %s", code, truncate(body))
			}
			var m map[string]any
			if err := json.Unmarshal(body, &m); err != nil {
				return false, false, err
			}
			if active := toBool(adapter.Dig(m, "active")); active != nil && !*active {
				return false, true, nil // 活动未开启
			}
			if tc := toBool(adapter.Dig(m, "today_checked_in")); tc != nil && *tc {
				return true, false, nil // 今日已签
			}
			return false, false, nil
		},
		ClaimMethod: "POST",
		ClaimPath:   "/v2/billing/meter/daily-checkin",
		ParseClaim: func(code int, body []byte) (int, bool, error) {
			if code == 401 || code == 403 {
				return 0, false, fmt.Errorf("认证被拒（HTTP %d），请检查客户端登录状态", code)
			}
			if isAlreadyClaim(body) {
				return 0, true, nil
			}
			if code < 200 || code >= 300 {
				return 0, false, fmt.Errorf("领取接口异常 HTTP %d: %s", code, truncate(body))
			}
			var m map[string]any
			if err := json.Unmarshal(body, &m); err != nil {
				return 0, false, nil
			}
			pts := 0
			if c := adapter.Dig(m, "credit"); c != nil {
				if f, ok := c.(float64); ok {
					pts = int(f)
				}
			}
			return pts, false, nil
		},
	},
}

// RegisterAll registers every adapter into the global registry.
func RegisterAll() {
	for _, s := range desktopSpecs {
		if s.DisplayName == "WorkBuddy/CodeBuddy" {
			// WorkBuddy 优先使用软件内网页登录的 Cookie；没有网页会话时
			// ResolveCred 返回 ErrNoCredential，由 MultiProvider 回退桌面端令牌。
			adapter.Register(adapter.NewWorkBuddyAdapter(adapter.NewDesktopAdapter(s)))
			continue
		}
		adapter.Register(adapter.NewDesktopAdapter(s))
	}
	// 智谱清言：唯一符合「干净 HTTP 接口 + 本地签名」的 Web 产品（已验证）。
	adapter.Register(adapter.NewZhipuAdapter())
	// Qoder CN：桌面端令牌（本地解密已验证），认领流程待真实活动列表校准。
	adapter.Register(adapter.NewQoderAdapter())
	// Trae CN：网页登录优先（站点 Cookie 换 Cloud-IDE-JWT），桌面端加密登录态回退。
	adapter.Register(adapter.NewTraeWebAdapter(adapter.NewTraeAdapter()))
	// 秒悟 Meoo：Web 登录态 + 每日登录积分（首次登录当天自动到账）。
	adapter.Register(adapter.NewMeooAdapter())
	// -------- 第二批：已逆向验证的客户端 / Web 平台 --------
	// MiniMax Code：优先软件内网页登录（agent.minimax.cn 的 localStorage），
	// 没有网页会话时回退桌面端 OAuth token + 签名接口。
	adapter.Register(adapter.NewMiniMaxWebAdapter(adapter.NewMiniMaxAdapter()))
	// 讯飞星辰 AStudio：网页登录优先（ssoSessionId + account_id Cookie），
	// 没有网页会话时回退桌面客户端会话文件。
	adapter.Register(adapter.NewAStudioWebAdapter(adapter.NewAStudioAdapter()))
	// 百度搭子 DuMate：本地加密 cookie（AES-GCM）+ console.bce 接口。
	adapter.Register(adapter.NewDuMateAdapter())
	// 魔搭 ModelScope：ms- 令牌，调 login/info 触发每日签到（Web 登录）。
	adapter.Register(adapter.NewModelScopeAdapter())
	// WPS 灵犀：wps_sid cookie + 每日签到任务（Web 登录）。
	adapter.Register(adapter.NewLingxiAdapter())
	// 商汤小浣熊：xhx_token cookie + 登录心跳触发额度（Web 登录）。
	adapter.Register(adapter.NewRaccoonAdapter())
	// 华为码道 CodeArts：华为云账号会话（Web 登录）。
	adapter.Register(adapter.NewHuaweiAdapter())
	// 豆包（个人版）：Web 登录 cookie + 活动组签到（幂等 + 回读确认）。
	adapter.Register(adapter.NewDoubaoAdapter())
	// 天翼 AI TeleAgent：Web 登录 cookie/token + 双前缀活动领取。
	adapter.Register(adapter.NewTeleAgentAdapter())
}

// toBool coerces a decoded JSON value to a *bool (nil if not representable).
func toBool(v any) *bool {
	switch x := v.(type) {
	case bool:
		return &x
	case float64:
		b := x != 0
		return &b
	case int:
		b := x != 0
		return &b
	}
	return nil
}

// isAlreadyClaim reports whether a claim response indicates "today already checked in".
func isAlreadyClaim(body []byte) bool {
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return false
	}
	if code, ok := m["code"]; ok {
		if f, ok := code.(float64); ok && int(f) == 10001 {
			return true
		}
	}
	if msg, ok := m["msg"].(string); ok && strings.Contains(msg, "已签") {
		return true
	}
	return false
}

// truncate 截断响应文本用于日志，最多保留 300 个字符。
func truncate(b []byte) string {
	s := string(b)
	if len(s) > 300 {
		s = s[:300] + "..."
	}
	return s
}
