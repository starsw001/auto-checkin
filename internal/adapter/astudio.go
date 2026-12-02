package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"auto-checkin/internal/crypto"
)

// 讯飞星辰 AStudio 每日登录积分适配器（Windows 实测 2026-11-22）。
//
// 会话路径由注册表 HKCU\SOFTWARE\AStudioStorage 的 ProductionDataRoot 决定：
//   <DataRoot>\userdata\astron-session.json
// 本机实测为 D:\Program Files\AStudio Data\userdata\astron-session.json。
// 字段：uid/accountId、token、ssoSessionId、modelBearerToken、mobile。
//
// Cookie 头（逆向 app.asar）：
//   ssoSessionId=<sso>; sso_sessionid=<sso>; account_id=<uid>; token=<token>
// 身份头：clientType=21（Win）、studioVersion=应用版本（如 3.7.0）。
// 接口（base https://agent.xfyun.cn/xingchen-studio/）：
//   GET  points/balance          余额（totalBalance/activityBalance）
//   GET  client-popups/pending   今日待完成弹窗；返回 data 数组，每日积分弹窗在其中
//   POST client-popups/complete  body {popupId,instanceKey} 领取
// 应答信封 {flag:true,code:0,data:...}；pending 为空即今日已领（登录时自动到账）。

const astudioProduct = "讯飞星辰 AStudio"

// AStudioAdapter 实现 AStudio 每日积分签到。
type AStudioAdapter struct{ name string }

// NewAStudioAdapter 创建 AStudio 签到适配器。
func NewAStudioAdapter() *AStudioAdapter { return &AStudioAdapter{name: astudioProduct} }

// Name 返回产品展示名。
func (a *AStudioAdapter) Name() string { return a.name }

// Kind 返回凭据类型（桌面端令牌）。
func (a *AStudioAdapter) Kind() CredKind { return CredDesktopToken }

// Domain 返回空字符串。
func (a *AStudioAdapter) Domain() string { return "" }

// astudioSessionPath 返回会话文件路径：优先注册表 DataRoot，其次若干已知回退。
func astudioSessionPath() string {
	var candidates []string
	// 1) Windows 注册表 DataRoot（AStudio 实际用这个决定数据目录）
	if root := astudioDataRootFromRegistry(); root != "" {
		candidates = append(candidates, filepath.Join(root, "userdata", "astron-session.json"))
	}
	// 2) 已知回退路径
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates,
			filepath.Join(home, ".acode", "acode", "userdata", "astron-session.json"),
		)
	}
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		candidates = append(candidates,
			filepath.Join(local, "AStudio", "userdata", "astron-session.json"),
		)
	}
	for _, p := range candidates {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// astudioVersion 返回 studioVersion 头：支持环境变量覆盖，默认实测版本 3.7.0。
// 该头仅用于客户端身份识别，版本略旧不影响积分领取（实测 3.7.0 可用）。
func astudioVersion() string {
	if v := strings.TrimSpace(os.Getenv("ASTUDIO_VERSION")); v != "" {
		return v
	}
	return "3.7.0"
}

// astudioHeaders 构造 AStudio 请求头（逆向 app.asar 的 buildAstronCookieHeader）。
func astudioHeaders(auth Auth) map[string]string {
	sso := auth.Extra["astudio_sso"]
	return map[string]string{
		"Content-Type": "application/json",
		"Accept":       "application/json",
		"Cookie": fmt.Sprintf("ssoSessionId=%s; sso_sessionid=%s; account_id=%s; token=%s",
			sso, sso, auth.Extra["astudio_account"], auth.Token),
		"clientType":    "21",
		"studioVersion": astudioVersion(),
		"User-Agent":    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
	}
}

// astudioRequest 发一个请求并解 JSON（信封 flag/code/data）。
func astudioRequest(ctx context.Context, path, method, body string, headers map[string]string) (map[string]any, error) {
	url := "https://agent.xfyun.cn/xingchen-studio/" + path
	var payload []byte
	if body != "" {
		payload = []byte(body)
	}
	_, data, err := DoRequest(ctx, method, url, headers, payload, 2)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// astudioRespOK 判断 {flag:true,code:0} 成功信封。
func astudioRespOK(m map[string]any) bool {
	return getBool(m, "flag") && getInt(m, "code") == 0
}

// ResolveCred 从本地会话文件读取 AStudio 登录态。
func (a *AStudioAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	p := astudioSessionPath()
	if p == "" {
		return Auth{}, nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return Auth{}, nil
	}
	var s struct {
		UID              string `json:"uid"`
		AccountID        string `json:"accountId"`
		Token            string `json:"token"`
		SSOSessionID     string `json:"ssoSessionId"`
		ModelBearerToken string `json:"modelBearerToken"`
		Mobile           string `json:"mobile"`
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return Auth{}, nil
	}
	uid := firstNonEmpty(s.UID, s.AccountID)
	token := firstNonEmpty(s.ModelBearerToken, s.Token)
	if token == "" || s.SSOSessionID == "" || uid == "" {
		return Auth{}, nil
	}
	acct := AccountInfo{
		LoggedIn: true,
		Name:     "讯飞用户 " + uid,
		UID:      uid,
		Phone:    s.Mobile,
		Note:     "讯飞星辰 AStudio",
	}
	return Auth{
		Token: token,
		Extra: map[string]string{
			"astudio_sso":     s.SSOSessionID,
			"astudio_account": uid,
		},
		Account: acct,
	}, nil
}

// Checkin 领取 AStudio 每日登录积分：查 pending 弹窗，逐个 complete。
func (a *AStudioAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	if auth.Token == "" {
		return Result{Product: a.name, Status: StatusSkipped, Message: "未找到 AStudio 登录态"}, nil
	}
	h := astudioHeaders(auth)
	pending, err := astudioRequest(ctx, "client-popups/pending", "GET", "", h)
	if err != nil {
		return Result{Product: a.name, Status: StatusError, Message: err.Error()}, nil
	}
	if !astudioRespOK(pending) {
		return Result{Product: a.name, Status: StatusError,
			Message: fmt.Sprintf("查询签到状态失败 code=%d", getInt(pending, "code"))}, nil
	}
	// data 直接是弹窗数组
	popups := asArray(pending["data"])
	if len(popups) == 0 {
		// 查余额用于展示
		total := ""
		if bal, err := astudioRequest(ctx, "points/balance", "GET", "", h); err == nil && astudioRespOK(bal) {
			d := asMap(bal["data"])
			total = creditStr(numVal(firstNonEmpty2(d["totalBalance"], d["activityBalance"])))
		}
		saveSimpleCredit(a.name, total, "", "体验版")
		return Result{Product: a.name, Status: StatusAlready,
			Message: fmt.Sprintf("今日已领取登录积分；余额 %s", total)}, nil
	}
	done := 0
	for _, raw := range popups {
		item := asMap(raw)
		if item == nil {
			continue
		}
		pid := getInt(item, "popupId")
		key := getStr(item, "instanceKey")
		if pid == 0 || key == "" {
			continue
		}
		body, _ := json.Marshal(map[string]any{"popupId": pid, "instanceKey": key})
		if _, err := astudioRequest(ctx, "client-popups/complete", "POST", string(body), h); err == nil {
			done++
		}
	}
	total := ""
	if bal, err := astudioRequest(ctx, "points/balance", "GET", "", h); err == nil && astudioRespOK(bal) {
		d := asMap(bal["data"])
		total = creditStr(numVal(firstNonEmpty2(d["totalBalance"], d["activityBalance"])))
	}
	saveSimpleCredit(a.name, total, "", "体验版")
	if done > 0 {
		return Result{Product: a.name, Status: StatusSuccess,
			Message: fmt.Sprintf("已领取每日登录积分；余额 %s", total)}, nil
	}
	return Result{Product: a.name, Status: StatusAlready, Message: "无可领取弹窗（今日积分可能已到账）"}, nil
}

var (
	_ CredentialResolver = (*AStudioAdapter)(nil)
	_ Adapter            = (*AStudioAdapter)(nil)
	_                    = crypto.DPAPIUnprotect
)
