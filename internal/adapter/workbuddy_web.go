package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// WorkBuddyWebSite 是桌面端 WEB_SITES 中 WorkBuddy 网页登录的站点标识。
const WorkBuddyWebSite = "workbuddy"

// WorkBuddyWebBase 是官网同域接口基址。官网前端用 withCredentials 调这些接口，
// 因此网页登录保存下来的 workbuddy.cn Cookie 可直接复用。
const WorkBuddyWebBase = "https://www.workbuddy.cn"

// WorkBuddyAdapter 让 WorkBuddy 同时支持两种登录态：
//  1. 软件内网页登录（优先）——保存官方站点的 Cookie；
//  2. 桌面客户端本地令牌（兼容回退）——没有网页会话时由 MultiProvider 再试。
//
// 签到、积分、成长中心的请求路径与桌面端完全一致，只是换成本站 Cookie 鉴权。
type WorkBuddyAdapter struct {
	*DesktopAdapter
}

// NewWorkBuddyAdapter 包装通用 DesktopAdapter，追加网页会话支持。
func NewWorkBuddyAdapter(d *DesktopAdapter) *WorkBuddyAdapter {
	return &WorkBuddyAdapter{DesktopAdapter: d}
}

// workBuddyWebAccount 是官网 /console/account 返回的账号字段（只取本工具需要的）。
type workBuddyWebAccount struct {
	UID            string `json:"uid"`
	UIN            string `json:"uin"`
	Nickname       string `json:"nickname"`
	EnterpriseName string `json:"enterpriseName"`
	EnterpriseID   string `json:"enterpriseId"`
	AvatarURL      string `json:"avatarUrl"`
	AccountType    string `json:"type"`
}

// ResolveCred 优先读网页登录会话；没有网页会话时返回 ErrNoCredential，
// 让 MultiProvider 继续尝试桌面客户端令牌。
func (w *WorkBuddyAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	sess, err := LoadWebSession(WorkBuddyWebSite)
	if err != nil {
		return Auth{}, fmt.Errorf("%w：未找到 WorkBuddy 网页登录态", ErrNoCredential)
	}
	acct, err := fetchWorkBuddyWebAccount(ctx, sess.Cookie)
	if err != nil {
		return Auth{}, err
	}

	extra := map[string]string{
		"source":   "website",
		"endpoint": WorkBuddyWebBase,
		"domain":   "www.workbuddy.cn",
		"uid":      acct.UID,
	}
	if acct.EnterpriseID != "" {
		extra["enterprise_id"] = acct.EnterpriseID
	}
	name := acct.Nickname
	if name == "" {
		name = acct.EnterpriseName
	}
	if name == "" {
		name = firstNonEmpty(acct.UIN, acct.UID)
	}
	note := "个人账号"
	if acct.AccountType == "enterprise" || acct.EnterpriseID != "" {
		note = "企业账号"
	}
	return Auth{
		Token: sess.Cookie,
		Extra: extra,
		Account: AccountInfo{
			LoggedIn: true,
			Name:     name,
			UID:      acct.UID,
			Avatar:   acct.AvatarURL,
			Note:     note,
		},
	}, nil
}

// WebSessionSite 让登录窗口保存会话前、以及每小时巡检时都能校验这份 Cookie。
func (w *WorkBuddyAdapter) WebSessionSite() string { return WorkBuddyWebSite }

// ValidateSession 用官网真实的账号接口验证 Cookie 是否仍然有效。
func (w *WorkBuddyAdapter) ValidateSession(ctx context.Context, cookie string) error {
	if strings.TrimSpace(cookie) == "" {
		return fmt.Errorf("WorkBuddy 网页登录态为空，请重新登录")
	}
	_, err := fetchWorkBuddyWebAccount(ctx, cookie)
	return err
}

// fetchWorkBuddyWebAccount 请求官网 /console/account，确认网页会话有效并取回账号信息。
func fetchWorkBuddyWebAccount(ctx context.Context, cookie string) (workBuddyWebAccount, error) {
	var out workBuddyWebAccount
	headers := map[string]string{
		"Accept":       "application/json",
		"Content-Type": "application/json",
		"Cookie":       cookie,
		"User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
			"(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	}
	resp, body, err := DoRequest(ctx, "GET", WorkBuddyWebBase+"/console/account", headers, nil, 3)
	if err != nil {
		return out, fmt.Errorf("连接 WorkBuddy 官网失败：%w", err)
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return out, fmt.Errorf("WorkBuddy 网页登录态已失效（HTTP %d），请重新登录", resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return out, fmt.Errorf("WorkBuddy 账号接口异常（HTTP %d）", resp.StatusCode)
	}
	var env struct {
		Code float64             `json:"code"`
		Msg  string              `json:"msg"`
		Data workBuddyWebAccount `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return out, fmt.Errorf("解析 WorkBuddy 账号信息失败：%w", err)
	}
	if env.Code != 0 && env.Code != 200 {
		return out, fmt.Errorf("WorkBuddy 网页登录态已失效（%s），请重新登录", env.Msg)
	}
	if env.Data.UID == "" {
		return out, fmt.Errorf("WorkBuddy 网页登录态无用户 ID，请重新登录")
	}
	return env.Data, nil
}
