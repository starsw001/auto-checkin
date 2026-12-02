package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"auto-checkin/internal/datadir"
	"auto-checkin/internal/jwt"
)

// zhipuSession is the persisted ChatGLM session. The access token is only
// valid for ~24 hours, so the refresh token is kept alongside it and used to
// renew the session without any user interaction.
type zhipuSession struct {
	Access  string    `json:"access"`
	Refresh string    `json:"refresh"`
	Updated time.Time `json:"updated"`
}

// zhipuSessionPath returns the session file location.
func zhipuSessionPath() string {
	return datadir.Path("zhipu_session.json")
}

// SaveZhipuSession persists the access and refresh tokens.
func SaveZhipuSession(access, refresh string) error {
	if access == "" && refresh == "" {
		return nil
	}
	s := zhipuSession{
		Access:  trimBearer(access),
		Refresh: trimBearer(refresh),
		Updated: time.Now(),
	}
	if old := LoadZhipuSession(); old != nil {
		if s.Access == "" {
			s.Access = old.Access
		}
		if s.Refresh == "" {
			s.Refresh = old.Refresh
		}
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	path := zhipuSessionPath()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// LoadZhipuSession reads the persisted session (nil when there is none).
func LoadZhipuSession() *zhipuSession {
	data, err := os.ReadFile(zhipuSessionPath())
	if err != nil {
		return nil
	}
	var s zhipuSession
	if err := json.Unmarshal(data, &s); err != nil {
		return nil
	}
	return &s
}

// tokenExpired reports whether the token is expired (or about to be).
func tokenExpired(token string, skew time.Duration) bool {
	claims, err := jwt.Decode(token)
	if err != nil {
		return false
	}
	exp, ok := jwt.Int64(claims, "exp")
	if !ok {
		return false
	}
	return time.Now().Add(skew).After(time.Unix(exp, 0))
}

// ensureUsableToken 保证手里的 access token 可用，返回可用的 token 与请求头。
//
// 过期时的恢复链路：
//  1. 用 refresh token 续期（并保存服务端**轮换后**的新 refresh token ——
//     旧的下次就用不了了，这是之前续期一直失败的根本原因）；
//  2. 续期失败则回落到桌面端：退出客户端读一次它的会话（客户端自己会在
//     登录态失效时刷新），读完再把客户端启动回来；
//  3. 都不行才报错，提示用户重新登录。
func (z *ZhipuAdapter) ensureUsableToken(ctx context.Context, token, deviceID string) (string, map[string]string, error) {
	headers := z.authHeaders(token, deviceID)
	if !tokenExpired(token, 5*time.Minute) {
		return token, headers, nil
	}
	// 1) refresh token 续期
	sess := LoadZhipuSession()
	if sess != nil && sess.Refresh != "" {
		newToken, newRefresh, _, err := z.refreshAccessToken(ctx, sess.Refresh, deviceID)
		if err == nil && newToken != "" {
			// refresh token 是轮换的：必须把服务端返回的新值一起存下来。
			if newRefresh == "" {
				newRefresh = sess.Refresh
			}
			_ = SaveZhipuSession(newToken, newRefresh)
			return newToken, z.authHeaders(newToken, deviceID), nil
		}
	}
	// 2) 回落到桌面端会话（需要退出客户端才能读它的 cookie 库）
	if ds, err := readZhipuDesktopSession(true); err == nil && ds.Token != "" {
		newToken := trimBearer(ds.Token)
		_ = SaveZhipuSession(newToken, ds.RefreshToken)
		return newToken, z.authHeaders(newToken, deviceID), nil
	}
	return "", nil, fmt.Errorf("智谱登录态已过期，且无法自动续期；请打开智谱清言桌面端重新登录后再试")
}

// zhipuTokenExpiredBody 判断响应体是否表示「令牌已过期」。
//
// 智谱用 HTTP 200 + 业务码表达这类失败（40101 token is expired、
// 40102 unauthorized user），只看 HTTP 状态码会完全漏掉。
func zhipuTokenExpiredBody(data []byte) bool {
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return false
	}
	switch statusCodeOf(Dig(m, "status")) {
	case 40101, 40102:
		return true
	}
	return false
}

// ensureFreshToken renews the access token when it is expired or about to
// expire, using the stored refresh token. It returns the token to use.
func (z *ZhipuAdapter) ensureFreshToken(ctx context.Context, token string) (string, error) {
	sess := LoadZhipuSession()
	refresh := ""
	if sess != nil {
		refresh = sess.Refresh
	}
	if refresh == "" {
		return token, nil
	}
	if !tokenExpired(token, 5*time.Minute) {
		return token, nil
	}
	newToken, newRefresh, _, err := z.refreshAccessToken(ctx, refresh, jwtDeviceID(token))
	if err != nil {
		return token, err
	}
	if newRefresh == "" {
		newRefresh = refresh
	}
	_ = SaveZhipuSession(newToken, newRefresh)
	return newToken, nil
}

// refreshAccessToken exchanges the refresh token for a fresh access token.
// Endpoint: POST /chatglm/user-api/user/refresh
func (z *ZhipuAdapter) refreshAccessToken(ctx context.Context, refreshToken, deviceID string) (access, newRefresh, uid string, err error) {
	refreshToken = trimBearer(refreshToken)
	if refreshToken == "" {
		return "", "", "", os.ErrNotExist
	}
	if deviceID == "" {
		deviceID = randomHex(16)
	}
	headers := z.authHeaders(refreshToken, deviceID)
	_, data, err := DoRequest(ctx, "POST", z.base+"/chatglm/user-api/user/refresh", headers, []byte("{}"), 2)
	if err != nil {
		return "", "", "", err
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		return "", "", "", err
	}
	code := statusCodeOf(Dig(m, "status"))
	if code != 0 && code != 200 {
		return "", "", "", &refreshError{code: code, body: truncateJSON(data)}
	}
	result, _ := Dig(m, "result").(map[string]any)
	if result == nil {
		result = m
	}
	access = trimBearer(firstString(result, "access_token", "accessToken", "token"))
	if access == "" {
		return "", "", "", &refreshError{code: -1, body: truncateJSON(data)}
	}
	newRefresh = trimBearer(firstString(result, "refresh_token", "refreshToken"))
	uid = firstString(result, "user_id", "uid")
	return access, newRefresh, uid, nil
}

// RefreshZhipuAccess renews the access token using the given refresh token.
// It is exported so the UI can offer a manual "renew session" action and so
// the renewal can be verified independently.
func RefreshZhipuAccess(ctx context.Context, refreshToken, deviceID string) (access, newRefresh string, err error) {
	z := NewZhipuAdapter()
	access, newRefresh, _, err = z.refreshAccessToken(ctx, refreshToken, deviceID)
	return access, newRefresh, err
}

// refreshError describes a failed token renewal.
type refreshError struct {
	code int
	body string
}

// Error 把令牌续期失败的业务码与响应体格式化为错误文本。
func (e *refreshError) Error() string {
	return "令牌续期失败（status=" + itoa(e.code) + "）：" + e.body
}

// itoa 将整数转换为十进制字符串，避免为一次格式化引入额外依赖。
func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// zhipuTokenFromSession returns the stored access token (if any).
func zhipuTokenFromSession() string {
	if s := LoadZhipuSession(); s != nil {
		return strings.TrimSpace(s.Access)
	}
	return ""
}
