package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// MiniMaxWebSite 是桌面端 WEB_SITES 中 MiniMax Code 网页登录的站点标识。
const MiniMaxWebSite = "minimax"

// MiniMaxWebAdapter 让 MiniMax Code 同时支持两种登录态：
//  1. 软件内网页登录（优先）——保存 agent.minimax.cn 的 localStorage（_token +
//     user_detail_agent）；网页 token 与桌面 token 复用同一套签名接口。
//  2. 桌面客户端本地 OAuth token（兼容回退）——没有网页会话时由 MultiProvider 再试。
//
// 逆向要点（2026-11）：网页前端请求头 token 取自 localStorage('_token')（若空则
// user_detail_agent.token），user_id 取自 user_detail_agent.realUserID；签名算法、
// 签到/积分接口路径与桌面端完全一致。网页 token 通常不是 mmoat_ 前缀，会走
// minimaxHeaders 里的 `token` 请求头分支（已兼容）。
type MiniMaxWebAdapter struct {
	*MiniMaxAdapter
}

// NewMiniMaxWebAdapter 包装已有MiniMax适配器，追加网页会话支持。
func NewMiniMaxWebAdapter(m *MiniMaxAdapter) *MiniMaxWebAdapter {
	return &MiniMaxWebAdapter{MiniMaxAdapter: m}
}

// minimaxWebDetail 是 user_detail_agent（localStorage）里本工具需要的字段。
type minimaxWebDetail struct {
	Token      string `json:"token"`
	RealUserID string `json:"realUserID"`
	UserID     string `json:"userID"`
	Nickname   string `json:"nickname"`
	SubName    string `json:"subUserName"`
	AvatarURL  string `json:"avatarUrl"`
	OpTicket   string `json:"op_ticket"`
}

// minimaxWebCred 从网页会话的 localStorage 里取出 token 与 uid。
func minimaxWebCred(sess WebSession) (token, uid string, detail minimaxWebDetail) {
	token = strings.TrimSpace(sess.LocalStorage["_token"])
	if raw := strings.TrimSpace(sess.LocalStorage["user_detail_agent"]); raw != "" {
		_ = json.Unmarshal([]byte(raw), &detail)
	}
	if token == "" {
		token = strings.TrimSpace(detail.Token)
	}
	uid = strings.TrimSpace(detail.RealUserID)
	if uid == "" {
		uid = strings.TrimSpace(detail.UserID)
	}
	return token, uid, detail
}

// ResolveCred 优先读网页 localStorage 会话；没有网页会话时回退桌面端 OAuth token。
//
// 注意：包装器覆盖了 MiniMaxAdapter.ResolveCred，必须在这里显式调用原实现。
// 早期版本只在无网页会话时返回 ErrNoCredential，MultiProvider 接着去调
// ResolveDesktop("MiniMax Code")，而 ResolveDesktop 并不认识这个名字，于是
// 桌面端已经登录也会报「未知桌面端产品: MiniMax Code」、界面显示「需要登录」。
func (m *MiniMaxWebAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	if sess, err := LoadWebSession(MiniMaxWebSite); err == nil {
		token, uid, detail := minimaxWebCred(sess)
		if token != "" && uid != "" {
			name := firstNonEmpty(detail.SubName, detail.Nickname)
			if name == "" {
				name = "MiniMax 用户 " + uid[:minInt(len(uid), 8)]
			}
			extra := map[string]string{
				"minimax_uid": uid,
				"source":      "website",
			}
			if detail.OpTicket != "" && detail.OpTicket != "undefined" {
				extra["minimax_op_ticket"] = detail.OpTicket
			}
			return Auth{
				Token: token,
				Extra: extra,
				Account: AccountInfo{
					LoggedIn: true,
					Name:     name,
					UID:      uid,
					Avatar:   detail.AvatarURL,
					Note:     "MiniMax Code 网页端",
				},
			}, nil
		}
	}
	// 网页会话不存在或不完整：回退桌面客户端本地 OAuth 令牌。
	// 注意原实现在没读到文件时会返回 (空 Auth, nil)，所以要检查 LoggedIn，
	// 不能只看 error 是否为 nil。
	if auth, derr := m.MiniMaxAdapter.ResolveCred(ctx); derr == nil && auth.Account.LoggedIn {
		return auth, nil
	}
	return Auth{}, fmt.Errorf("%w：未找到 MiniMax 网页登录态，桌面端回退也失败", ErrNoCredential)
}

// WebSessionSite 让登录窗口保存会话前、以及每小时巡检时都能校验这份网页会话。
func (m *MiniMaxWebAdapter) WebSessionSite() string { return MiniMaxWebSite }

// validateMiniMaxWebSession 校验一份 MiniMax 网页会话是否有效。
// 保存前与每小时巡检都走这里：前者传入内存中待落盘的会话，后者传入磁盘读出的
// 会话。绝不能只在保存前从磁盘再读一次——首次登录时磁盘还没有文件，会死循环。
func validateMiniMaxWebSession(ctx context.Context, sess WebSession) error {
	token, uid, _ := minimaxWebCred(sess)
	if token == "" || uid == "" {
		return fmt.Errorf("MiniMax 网页登录态不完整，请重新登录")
	}
	status, err := minimaxRequest(ctx, minimaxStatusPath, uid, token, "GET", "")
	if err != nil {
		if errors.Is(err, errMiniMaxUnauthorized) {
			return fmt.Errorf("MiniMax 网页登录态已失效，请重新登录")
		}
		return err // 网络错误交给巡检判为 unknown，不误报过期
	}
	if !respOK(status) {
		code := baseStatusCode(status)
		if isMiniMaxAuthErr(code) {
			return fmt.Errorf("MiniMax 网页登录态已失效（code=%d），请重新登录", code)
		}
		return fmt.Errorf("MiniMax 会话校验失败（code=%d %s）", code, baseStatusMsg(status))
	}
	return nil
}

// ValidateSession 供旧的 WebSessionValidator 接口使用：只传 cookie 字符串，
// 而 MiniMax 登录态在 localStorage，所以忽略入参、从磁盘读取本站点会话。
// doWebSessionSave 现在优先走 ValidateWebSession，本方法仅作兼容保留。
func (m *MiniMaxWebAdapter) ValidateSession(ctx context.Context, _ string) error {
	sess, err := LoadWebSession(MiniMaxWebSite)
	if err != nil {
		return fmt.Errorf("MiniMax 网页登录态不存在，请重新登录")
	}
	return validateMiniMaxWebSession(ctx, sess)
}

// ValidateWebSession 校验「待保存的」完整会话（含 localStorage）。
// 这是首次网页登录能成功落盘的关键。
func (m *MiniMaxWebAdapter) ValidateWebSession(ctx context.Context, sess WebSession) error {
	return validateMiniMaxWebSession(ctx, sess)
}

var (
	_ CredentialResolver      = (*MiniMaxWebAdapter)(nil)
	_ WebSessionValidator     = (*MiniMaxWebAdapter)(nil)
	_ FullWebSessionValidator = (*MiniMaxWebAdapter)(nil)
	_ Adapter                 = (*MiniMaxWebAdapter)(nil)
)
