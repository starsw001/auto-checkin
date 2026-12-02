package adapter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"auto-checkin/internal/crypto"
)

// 百度搭子 DuMate 每日登录积分适配器。
//
// 凭据：%APPDATA%/qianfan-desktop-app/auth.json 的 cookies（加密 cookie 罐），
// 密钥同目录 .cookie-key（32 字节）。密文布局 base64(iv[12] || tag[16] || ciphertext)，
// AES-256-GCM。必带 csrftoken 头（取 bce-user-info cookie 去引号）。
// 接口（base https://console.bce.baidu.com）：
//   GET  /api/dumate/points/loginBonusInfo  状态：result.hasIssued / totalPoints / signInDays
//   POST /api/dumate/points/loginBonus      领取（幂等）

const dumateProduct = "百度搭子 DuMate"

// DuMateAdapter 实现 DuMate 签到。
type DuMateAdapter struct{ name string }

// NewDuMateAdapter 创建 DuMate 签到适配器。
func NewDuMateAdapter() *DuMateAdapter { return &DuMateAdapter{name: dumateProduct} }

// Name 返回产品展示名。
func (d *DuMateAdapter) Name() string { return d.name }

// Kind 返回凭据类型（桌面端令牌）。
func (d *DuMateAdapter) Kind() CredKind { return CredDesktopToken }

// Domain 返回空字符串。
func (d *DuMateAdapter) Domain() string { return "" }

// dumateDir 返回 DuMate 数据目录。
func dumateDir() string {
	appdata := os.Getenv("APPDATA")
	if appdata == "" {
		return ""
	}
	return filepath.Join(appdata, "qianfan-desktop-app")
}

// dumateDecryptCookies 解密本地 cookie 罐，返回 cookie 对象数组。
func dumateDecryptCookies() ([]map[string]any, error) {
	dir := dumateDir()
	if dir == "" {
		return nil, nil
	}
	rawAuth, err := os.ReadFile(filepath.Join(dir, "auth.json"))
	if err != nil {
		return nil, nil
	}
	var auth map[string]any
	if err := json.Unmarshal(rawAuth, &auth); err != nil {
		return nil, err
	}
	enc := getStr(auth, "cookies")
	if enc == "" {
		for _, p := range asArray(auth["accountProfiles"]) {
			if e := getStr(asMap(p), "encryptedCookies"); e != "" {
				enc = e
				break
			}
		}
	}
	if enc == "" {
		return nil, nil
	}
	key, err := os.ReadFile(filepath.Join(dir, ".cookie-key"))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("DuMate cookie 密钥缺失或格式异常")
	}
	blob, err := base64.StdEncoding.DecodeString(enc)
	if err != nil || len(blob) < 28 {
		return nil, fmt.Errorf("DuMate cookie 密文格式异常")
	}
	iv, tag, ct := blob[:12], blob[12:28], blob[28:]
	// Go 的 GCM.Open 需要 ciphertext||tag
	ctAndTag := make([]byte, 0, len(ct)+len(tag))
	ctAndTag = append(ctAndTag, ct...)
	ctAndTag = append(ctAndTag, tag...)
	plain, err := crypto.AESGCMDecrypt(key, iv, ctAndTag)
	if err != nil {
		return nil, fmt.Errorf("DuMate cookie 解密失败: %w", err)
	}
	var cookies []map[string]any
	if err := json.Unmarshal(plain, &cookies); err != nil {
		return nil, fmt.Errorf("DuMate cookie 载荷解析失败: %w", err)
	}
	return cookies, nil
}

// asArray 把值转成 []any。
func asArray(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}

// dumateCookieHeader 拼出发往 console.bce.baidu.com 的 Cookie 头，并提取 csrf。
func dumateCookieHeader(cookies []map[string]any) (string, string) {
	parts := []string{}
	csrf := ""
	for _, c := range cookies {
		name := getStr(c, "name")
		value := getStr(c, "value")
		domain := strings.TrimPrefix(getStr(c, "domain"), ".")
		if domain != "" && domain != "console.bce.baidu.com" &&
			!strings.HasSuffix("console.bce.baidu.com", "."+domain) {
			continue
		}
		if value != "" {
			parts = append(parts, name+"="+value)
		}
		if name == "bce-user-info" {
			csrf = strings.Trim(value, `"`)
		}
	}
	return strings.Join(parts, "; "), csrf
}

// dumateHeaders 构造请求头。
func dumateHeaders(cookie, csrf string) map[string]string {
	return map[string]string{
		"Cookie": cookie, "csrftoken": csrf,
		"Accept": "application/json", "X-Requested-With": "XMLHttpRequest",
		"Origin":     "https://console.bce.baidu.com",
		"Referer":    "https://console.bce.baidu.com/dumate/enterprise/console",
		"User-Agent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/131.0.0.0 Safari/537.36",
	}
}

// ResolveCred 从本地加密 cookie 读取 DuMate 登录态。
func (d *DuMateAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	cookies, err := dumateDecryptCookies()
	if err != nil || len(cookies) == 0 {
		return Auth{}, nil
	}
	cookie, csrf := dumateCookieHeader(cookies)
	if cookie == "" || csrf == "" {
		return Auth{}, nil
	}
	acct := AccountInfo{LoggedIn: true, Name: "百度搭子用户", Note: "DuMate 桌面端"}
	for _, c := range cookies {
		if getStr(c, "name") == "bce-user-info" {
			var info map[string]any
			if json.Unmarshal([]byte(strings.Trim(getStr(c, "value"), `"`)), &info) == nil {
				acct.Name = firstNonEmpty(getStr(info, "userName"), getStr(info, "name"), acct.Name)
			}
		}
	}
	return Auth{
		Token:   cookie,
		Extra:   map[string]string{"dumate_cookie": cookie, "dumate_csrf": csrf},
		Account: acct,
	}, nil
}

// Checkin 领取 DuMate 每日登录积分。
func (d *DuMateAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	cookie := auth.Extra["dumate_cookie"]
	csrf := auth.Extra["dumate_csrf"]
	if cookie == "" {
		return Result{Product: d.name, Status: StatusSkipped, Message: "未找到 DuMate 登录态"}, nil
	}
	h := dumateHeaders(cookie, csrf)
	_, infoBody, err := DoRequest(ctx, "GET", "https://console.bce.baidu.com/api/dumate/points/loginBonusInfo", h, nil, 2)
	if err != nil {
		return Result{Product: d.name, Status: StatusError, Message: err.Error()}, nil
	}
	var info map[string]any
	if json.Unmarshal(infoBody, &info) != nil || getInt(info, "code") != 0 {
		return Result{Product: d.name, Status: StatusError, Message: "查询 DuMate 积分状态失败"}, nil
	}
	result := asMap(info["result"])
	total := getInt(result, "totalPoints")
	if getBool(result, "hasIssued") {
		saveSimpleCredit(d.name, fmt.Sprintf("%d", total), "", "免费版")
		return Result{Product: d.name, Status: StatusAlready,
			Message: fmt.Sprintf("今日已领取；累计积分 %d", total)}, nil
	}
	_, claimBody, err := DoRequest(ctx, "POST", "https://console.bce.baidu.com/api/dumate/points/loginBonus", h, []byte("{}"), 1)
	if err != nil {
		return Result{Product: d.name, Status: StatusError, Message: err.Error()}, nil
	}
	var claim map[string]any
	if json.Unmarshal(claimBody, &claim) == nil && getInt(claim, "code") == 0 && getBool(claim, "success") {
		saveSimpleCredit(d.name, fmt.Sprintf("%d", total+500), "500", "免费版")
		return Result{Product: d.name, Status: StatusSuccess, Points: 500,
			Message: "每日登录积分已到账"}, nil
	}
	return Result{Product: d.name, Status: StatusError,
		Message: fmt.Sprintf("领取失败: %s", getStr(claim, "message"))}, nil
}

var (
	_ CredentialResolver = (*DuMateAdapter)(nil)
	_ Adapter            = (*DuMateAdapter)(nil)
)
