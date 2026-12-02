package adapter

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"auto-checkin/internal/jwt"
)

// zhipuSignSecret is the production signing secret used by the ChatGLM web
// client to compute the X-Sign request header.
const zhipuSignSecret = "8a1317a7468aa3ad86e997d08f3f31cb"

// ZhipuAdapter implements the 智谱清言 (ChatGLM) daily login-score check-in.
//
// 协议来源：已验证的开源实现 ChatGLM-Daily（签名可本地计算，无需抓包）。
//   - 端点：POST https://chatglm.cn/chatglm/member-api/member/daily_login_score  body {}
//   - 鉴权：Authorization: Bearer <JWT>，JWT 内 device_id 即 X-Device-Id
//   - 签名：X-Sign = md5("{X-Timestamp}-{X-Nonce}-{secret}")，secret(生产)=8a1317a7468aa3ad86e997d08f3f31cb
//   - X-Timestamp：毫秒串，倒数第二位被替换为 (各数位之和 - 倒数第二位) % 10
//   - status=10001 → 今日已领（幂等，可盲调）；status=0 且 score>0 → 成功
type ZhipuAdapter struct {
	name     string
	base     string
	verified bool
}

// NewZhipuAdapter builds the 智谱清言 adapter.
func NewZhipuAdapter() *ZhipuAdapter {
	return &ZhipuAdapter{name: "智谱清言", base: "https://chatglm.cn", verified: true}
}

// Name 返回产品展示名「智谱清言」。
func (z *ZhipuAdapter) Name() string { return z.name }

// Kind 返回所需凭据类型（签名令牌）。
func (z *ZhipuAdapter) Kind() CredKind { return CredSignToken }

// Domain 返回智谱清言登录域 chatglm.cn。
func (z *ZhipuAdapter) Domain() string { return "chatglm.cn" }

// ResolveCred reads the bearer token from env/file (recommended, works on every
// machine), then falls back to the browser's cookie store (Windows only, and
// only when the browser is NOT using app-bound encryption). This lets each user
// run the tool on their own machine without manually pasting a token — while
// still giving a clear fallback path when automatic extraction is unavailable.
// ResolveCred resolves the ChatGLM session, in order of reliability:
//
//  1. the desktop client's cookie store (fully local, no network, no browser);
//  2. a token file / CHATGLM_TOKEN;
//  3. the browser's cookie store.
//
// Each user therefore signs in once on their own machine and the tool picks
// the session up automatically.
func (z *ZhipuAdapter) ResolveCred(ctx context.Context) (Auth, error) {
	// 1) desktop client
	desktopErr := error(nil)
	if sess, err := resolveZhipuDesktopToken(); err == nil && sess.Token != "" {
		token := trimBearer(sess.Token)
		deviceID := jwtDeviceID(token)
		acct := zhipuDesktopAccount(sess)
		_ = SaveZhipuSession(token, sess.RefreshToken)
		return Auth{Token: token,
			Extra: map[string]string{
				"device_id": deviceID,
				"source":    "desktop",
			},
			Account: acct}, nil
	} else if err != nil {
		desktopErr = err
	}

	// 1b) previously stored session (renewed automatically when expired)
	if stored := zhipuTokenFromSession(); stored != "" {
		acct := zhipuAccount(stored)
		mergeCachedZhipuProfile(&acct)
		return Auth{Token: stored,
			Extra:   map[string]string{"device_id": jwtDeviceID(stored), "source": "session"},
			Account: acct}, nil
	}

	// 2) token file / environment variable
	if tok, err := resolveZhipuToken(); err == nil && strings.TrimSpace(tok) != "" {
		tok = trimBearer(tok)
		deviceID := jwtDeviceID(tok)
		acct := zhipuAccount(tok)
		mergeCachedZhipuProfile(&acct)
		return Auth{Token: tok,
			Extra:   map[string]string{"device_id": deviceID, "source": "file"},
			Account: acct}, nil
	}

	// 3) browser cookie store
	if tok, cerr := resolveZhipuTokenExtra(); cerr == nil && strings.TrimSpace(tok) != "" {
		tok = trimBearer(tok)
		deviceID := jwtDeviceID(tok)
		acct := zhipuAccount(tok)
		mergeCachedZhipuProfile(&acct)
		return Auth{Token: tok,
			Extra:   map[string]string{"device_id": deviceID, "source": "browser"},
			Account: acct}, nil
	}

	// Nothing worked — give an actionable recommendation.
	msg := "未找到智谱登录态。推荐做法：登录智谱清言桌面端，工具会自动读取本机登录态；" +
		"也可以在浏览器登录 chatglm.cn 后，把 chatglm_token 保存到程序数据目录（Windows 默认是 " +
		zhipuTokenHint() + "），或设置环境变量 CHATGLM_TOKEN；或点击「扫码登录」用微信扫码自动获取。"
	if desktopErr != nil && ZhipuDesktopRunning() {
		msg += "\n（提示：智谱桌面端正在运行并锁定登录态，点击「扫码登录」可自动退出客户端后读取。）"
	}
	return Auth{}, fmt.Errorf("%s", msg)
}

// zhipuAccount extracts the display identity from the ChatGLM JWT.
func zhipuAccount(token string) AccountInfo {
	acct := AccountInfo{LoggedIn: true}
	claims, err := jwt.Decode(token)
	if err != nil {
		return acct
	}
	acct.Name = jwt.String(claims, "nickname", "name", "username")
	acct.UID = jwt.String(claims, "uid", "user_id", "sub")
	acct.Email = jwt.String(claims, "email")
	acct.Phone = jwt.String(claims, "phone", "phone_number", "mobile")
	if exp, ok := jwt.Int64(claims, "exp"); ok {
		acct.ExpireAt = time.Unix(exp, 0)
	}
	return acct
}

// authHeaders builds the signed request headers used by every ChatGLM call.
//
// Besides the signature headers (X-Timestamp / X-Nonce / X-Sign) the ChatGLM
// gateway rejects requests that miss the browser client-hint headers
// (X-App-*, X-Exp-Groups, Sec-Ch-Ua*) with "400 bad request" - the desktop
// client sends the same set.
func (z *ZhipuAdapter) authHeaders(token, deviceID string) map[string]string {
	ts := xTimestamp()
	nonce := randomHex(16)
	// 签名必须是 md5("{ts}-{nonce}-{secret}") —— secret 前面那个 "-" 不能少，
	// 少了会被服务端判成 bad request(40014)。
	sign := md5Hex(ts + "-" + nonce + "-" + zhipuSignSecret)
	return map[string]string{
		"Accept":         "application/json, text/plain, */*",
		"Content-Type":   "application/json;charset=utf-8",
		"App-Name":       "chatglm",
		"X-Device-Id":    deviceID,
		"X-App-Platform": "pc",
		"X-App-Version":  "2.0.7",
		"X-Exp-Groups":   "mainchat_rm_fc:exp:add",
		"X-Timestamp":    ts,
		"X-Nonce":        nonce,
		"X-Sign":         sign,
		"Origin":         z.base,
		"Referer":        z.base + "/",
		"Authorization":  "Bearer " + strings.TrimPrefix(token, "Bearer "),
		"User-Agent":     "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",

		"Sec-Ch-Ua":                  `"Chromium";v="126", "Not.A/Brand";v="8", "Google Chrome";v="126"`,
		"Sec-Ch-Ua-Mobile":           "?0",
		"Sec-Ch-Ua-Platform":         `"Windows"`,
		"Sec-Ch-Ua-Platform-Version": `"15.0.0"`,
		"Sec-Ch-Ua-Full-Version":     "126.0.6478.127",
		"Sec-Ch-Ua-Arch":             `"x86"`,
		"Sec-Ch-Ua-Bitness":          `"64"`,
		"Sec-Ch-Ua-Wow64":            "?0",
	}
}

// MemberInfo is the account profile returned by the member_info endpoint.
type MemberInfo struct {
	Nickname string
	Avatar   string
	UID      string
	Phone    string
	Email    string
	Balance  string // 积分余额（已换算为「分」→字符串，避免浮点误差）
	Guest    bool
}

// FetchMemberInfo queries the ChatGLM member_info endpoint for the account
// profile behind the given token. It performs exactly one request.
func FetchMemberInfo(ctx context.Context, token string) (*MemberInfo, error) {
	token = strings.TrimPrefix(strings.TrimSpace(token), "Bearer ")
	if token == "" {
		return nil, fmt.Errorf("空令牌")
	}
	deviceID := jwtDeviceID(token)
	if deviceID == "" {
		deviceID = randomHex(16)
	}
	z := NewZhipuAdapter()
	headers := z.authHeaders(token, deviceID)
	_, data, err := DoRequest(ctx, "GET", z.base+"/chatglm/member-api/member/member_info", headers, nil, 2)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	code := statusCodeOf(Dig(m, "status"))
	if code != 0 && code != 200 {
		return nil, fmt.Errorf("member_info 返回状态 %d: %s", code, truncateJSON(data))
	}
	result, _ := Dig(m, "result").(map[string]any)
	if result == nil {
		result = m
	}
	info := &MemberInfo{
		Nickname: firstString(result, "nickname", "name", "nick_name", "user_name"),
		Avatar:   firstString(result, "avatar", "avatar_url", "head_img", "avatarUrl"),
		UID:      firstString(result, "user_id", "uid", "id"),
		Phone:    firstString(result, "phone", "mobile"),
		Email:    firstString(result, "email"),
	}
	if raw, ok := result["left_score"]; ok {
		if f, ok := raw.(float64); ok {
			info.Balance = fmt.Sprintf("%.2f", f/100.0)
		}
	} else if raw, ok := result["true_left_score"]; ok {
		if f, ok := raw.(float64); ok {
			info.Balance = fmt.Sprintf("%.2f", f/100.0)
		}
	}
	if claims, err := jwt.Decode(token); err == nil {
		if g, ok := claims["is_guest"].(bool); ok {
			info.Guest = g
		}
		if info.UID == "" {
			info.UID = jwt.String(claims, "uid", "user_id", "sub")
		}
	}
	return info, nil
}

// firstString returns the first non-empty string value for the given keys.
func firstString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

// Checkin 使用签名令牌领取智谱清言今日签到奖励。
func (z *ZhipuAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	if !z.verified && !allowUnverified() {
		return Result{Product: z.name, Status: StatusSkipped,
			Message: "签到接口待验证（设 ALLOW_UNVERIFIED=1 可试运行）"}, nil
	}
	token := strings.TrimPrefix(auth.Token, "Bearer ")
	if token == "" {
		t, err := resolveZhipuToken()
		if err != nil {
			return Result{Product: z.name, Status: StatusSkipped, Message: err.Error()}, nil
		}
		token = t
	}
	token = strings.TrimPrefix(token, "Bearer ")

	deviceID := auth.Extra["device_id"]
	if deviceID == "" {
		if d := jwtDeviceID(token); d != "" {
			deviceID = d
		}
	}
	if deviceID == "" {
		deviceID = randomHex(16)
	}

	headers := z.authHeaders(token, deviceID)

	// access token 只有 ~24 小时有效期。先看是否已过期，过期就地续期。
	token, headers, rerr := z.ensureUsableToken(ctx, token, deviceID)
	if rerr != nil {
		return Result{Product: z.name, Status: StatusError,
			Message: rerr.Error(), NeedsAttention: true}, nil
	}

	resp, data, err := DoRequest(ctx, "POST", z.base+"/chatglm/member-api/member/daily_login_score", headers, []byte("{}"), 3)
	if err != nil {
		return Result{Product: z.name, Status: StatusError,
			Message: err.Error(), NeedsAttention: true}, err
	}
	_ = resp

	// 智谱的「令牌过期」是 HTTP 200 + 业务码 40101，不是 HTTP 401，
	// 所以只能按业务码判断（只看 HTTP 状态会漏掉这种最常见的失败）。
	if zhipuTokenExpiredBody(data) {
		token, headers, rerr = z.ensureUsableToken(ctx, token, deviceID)
		if rerr != nil {
			return Result{Product: z.name, Status: StatusError,
				Message: rerr.Error(), NeedsAttention: true}, nil
		}
		resp, data, err = DoRequest(ctx, "POST", z.base+"/chatglm/member-api/member/daily_login_score", headers, []byte("{}"), 2)
		if err != nil {
			return Result{Product: z.name, Status: StatusError,
				Message: err.Error(), NeedsAttention: true}, err
		}
		_ = resp
	}

	var m map[string]any
	_ = json.Unmarshal(data, &m)
	status := Dig(m, "status")
	switch code := statusCodeOf(status); code {
	case 10001:
		// 已领取：记一条日志即可，不算失败。
		return Result{Product: z.name, Status: StatusAlready, Message: "今日已领取"}, nil
	case 0:
		// success; read score (1/100 precision → credits)
		var points int
		if sc := Dig(m, "score"); sc != nil {
			if f, ok := sc.(float64); ok {
				points = int(f/100.0 + 0.5)
			}
		}
		return Result{Product: z.name, Status: StatusSuccess, Points: points,
			Message: fmt.Sprintf("签到成功%s", scoreText(points))}, nil
	case 40101, 40102:
		return Result{Product: z.name, Status: StatusError,
			Message:        fmt.Sprintf("登录态已失效（%d），请在智谱清言客户端重新登录后重试", code),
			NeedsAttention: true}, nil
	default:
		// 用服务端给的文案，别把整段 JSON（含 rid）甩给用户。
		msg, _ := Dig(m, "message").(string)
		if msg == "" {
			msg = truncateJSON(data)
		}
		return Result{Product: z.name, Status: StatusError,
			Message: fmt.Sprintf("签到未成功（%d）：%s", code, msg), NeedsAttention: true}, nil
	}
}

// ----- signing & helpers (mirrors ChatGLM-Daily) -----

// xTimestamp builds the millisecond timestamp with the checksum digit.
func xTimestamp() string {
	text := strconv.FormatInt(time.Now().UnixMilli(), 10)
	if len(text) < 2 {
		return text
	}
	sum := 0
	for _, c := range text {
		sum += int(c - '0')
	}
	secondLast := int(text[len(text)-2] - '0')
	check := (sum - secondLast) % 10
	if check < 0 {
		check += 10
	}
	return text[:len(text)-2] + strconv.Itoa(check) + text[len(text)-1:]
}

// md5Hex 计算字符串的 MD5 并返回小写十六进制摘要。
func md5Hex(s string) string {
	h := md5.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

// randomHex 生成 n 个随机字节并返回小写十六进制字符串，长度为 2n。
func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// jwtDeviceID decodes the device_id claim from an (unverified) JWT payload.
func jwtDeviceID(token string) string {
	claims, err := jwt.Decode(token)
	if err != nil {
		return ""
	}
	return jwt.String(claims, "device_id")
}

// zhipuTokenHint returns a machine-independent description of the default
// token location. Never put the expanded path in a user-facing message: the
// Windows username differs on every machine, and a screenshot copied to
// another person would point them at the wrong directory.
func zhipuTokenHint() string {
	switch runtime.GOOS {
	case "windows":
		return `%LOCALAPPDATA%\AICheckin\chatglm_token.txt`
	case "darwin":
		return `~/Library/Application Support/AICheckin/chatglm_token.txt`
	default:
		return `~/.local/share/aicheckin/chatglm_token.txt`
	}
}

// resolveZhipuToken looks up the bearer token from env or a local file.
func resolveZhipuToken() (string, error) {
	if v := strings.TrimSpace(os.Getenv("CHATGLM_TOKEN")); v != "" {
		return strings.TrimPrefix(v, "Bearer "), nil
	}
	for _, p := range zhipuTokenPaths() {
		if data, err := os.ReadFile(p); err == nil {
			s := strings.TrimSpace(string(data))
			if s = strings.TrimPrefix(s, "Bearer "); s != "" {
				return s, nil
			}
		}
	}
	return "", fmt.Errorf("未找到智谱登录令牌：设置环境变量 CHATGLM_TOKEN，或把 chatglm_token 保存到程序数据目录（Windows 默认是 %s）", zhipuTokenHint())
}

// statusCodeOf normalizes the response "status" field to an int (best effort).
func statusCodeOf(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case string:
		if n, err := strconv.Atoi(x); err == nil {
			return n
		}
	}
	return -1
}

// scoreText 把积分格式化为日志用的 +N 片段，零分返回空串。
func scoreText(points int) string {
	if points == 0 {
		return ""
	}
	return fmt.Sprintf(" +%d", points)
}

// truncateJSON 截断 JSON 响应文本用于日志，最多保留 300 个字符。
func truncateJSON(b []byte) string {
	s := string(b)
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}
