package adapter

import "strings"

// WorkBuddyDefaultEndpoint 是 WorkBuddy/CodeBuddy 签到与成长中心接口的缺省基址。
const WorkBuddyDefaultEndpoint = "https://copilot.tencent.com"

// WorkBuddyEndpoint 返回本地登录态里带出的 endpoint，缺省回落官方域名。
func WorkBuddyEndpoint(extra map[string]string) string {
	if ep := extra["endpoint"]; ep != "" {
		return strings.TrimRight(ep, "/")
	}
	return WorkBuddyDefaultEndpoint
}

// WorkBuddyHeaders 构造 WorkBuddy/CodeBuddy 的请求头。
//
// 签到接口与成长中心接口共用同一套头（含 X-User-Id / X-Domain / 租户号），
// 所以放在一处，避免两边漂移。
func WorkBuddyHeaders(token string, extra map[string]string) map[string]string {
	// 网页登录保存的是官方站点 Cookie；官网前端用 withCredentials 调同域接口，
	// 不带 Authorization。这里必须改用 Cookie，否则会拿 Cookie 当 Bearer 令牌。
	if extra["source"] == "website" {
		h := map[string]string{
			"Accept":           "application/json",
			"Content-Type":     "application/json",
			"Cookie":           token,
			"User-Agent":       "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
			"X-Requested-With": "XMLHttpRequest",
		}
		if uid := extra["uid"]; uid != "" {
			h["X-User-Id"] = uid
		}
		return h
	}
	h := map[string]string{
		"Accept":        "application/json",
		"Authorization": "Bearer " + token,
		"Content-Type":  "application/json",
		"User-Agent":    "WorkBuddy",
	}
	if uid := extra["uid"]; uid != "" {
		h["X-User-Id"] = uid
	}
	if dom := extra["domain"]; dom != "" {
		h["X-Domain"] = dom
	}
	if ent := extra["enterprise_id"]; ent != "" {
		h["X-Enterprise-Id"] = ent
		h["X-Tenant-Id"] = ent
	}
	return h
}
