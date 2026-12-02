//go:build windows

package credential

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"auto-checkin/internal/adapter"
	"auto-checkin/internal/jwt"
)

// ResolveDesktop resolves a desktop-client token on Windows.
func ResolveDesktop(ctx context.Context, name string) (adapter.Auth, error) {
	switch name {
	case "WorkBuddy/CodeBuddy":
		return resolveWorkBuddy()
	case "Qoder CN":
		return resolveQoder()
	case adapter.TraeProductName:
		return resolveTrae()
	default:
		return adapter.Auth{}, fmt.Errorf("未知桌面端产品: %s", name)
	}
}

// ---------------------------------------------------------------- DPAPI (stdlib)

var (
	crypt32       = syscall.NewLazyDLL("crypt32.dll")
	kernel32      = syscall.NewLazyDLL("kernel32.dll")
	procUnprotect = crypt32.NewProc("CryptUnprotectData")
	procLocalFree = kernel32.NewProc("LocalFree")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

// dpapiUnprotect 调用 Windows DPAPI 解密字节数据（当前用户上下文）。
func dpapiUnprotect(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("dpapi: 空输入")
	}
	var out dataBlob
	in := dataBlob{cbData: uint32(len(data)), pbData: &data[0]}
	r, _, err := procUnprotect.Call(
		uintptr(unsafe.Pointer(&in)),
		0, 0, 0, 0,
		uintptr(0x01), // CRYPTPROTECT_UI_FORBIDDEN
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, fmt.Errorf("dpapi: CryptUnprotectData 失败: %v", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	raw := unsafe.Slice(out.pbData, int(out.cbData))
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return cp, nil
}

// aesGCMDecrypt decrypts ciphertext||tag with the given nonce (AES-256-GCM).
func aesGCMDecrypt(key, nonce, ctAndTag []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return aesgcm.Open(nil, nonce, ctAndTag, nil)
}

// ---------------------------------------------------------------- Trae CN

// resolveTrae 读取 Trae CN 桌面端的加密登录态并解密出 token。
//
// 登录态位于 %APPDATA%\Trae CN\User\globalStorage\storage.json：
//   - iCubeAuthInfo://icube.cloudide      —— 加密的 userInfo JSON（含 token/account）
//   - iCubeAuthInfo://icube-dc:<16位数字> —— 服务端注册过的真实设备号（键名）
//
// 注意：x-device-id 必须用 icube-dc 键名里的数字设备号。遥测字段
// telemetry.devDeviceId 是 UUID，服务端不认，会稳定返回 code 9074
// 「当前参与用户太多，请稍后再试」（文案具有误导性，并非限流）。
//
// 加密信封由 adapter.TraeDecrypt 解密（逆向客户端 byteCrypto）。
func resolveTrae() (adapter.Auth, error) {
	appdata := os.Getenv("APPDATA")
	if appdata == "" {
		return adapter.Auth{}, fmt.Errorf("未设置 APPDATA 环境变量")
	}
	// 优先 Trae CN（国内版，scope=marscode），再退到 Trae（国际版）。
	roots := []string{
		filepath.Join(appdata, "Trae CN"),
		filepath.Join(appdata, "Trae"),
	}
	for _, root := range roots {
		auth, err := resolveTraeFromRoot(root)
		if err == nil {
			return auth, nil
		}
	}
	return adapter.Auth{}, fmt.Errorf("未找到 Trae CN 登录态（请先打开 Trae CN 桌面端并登录）")
}

// resolveTraeFromRoot 从指定 Trae 客户端根目录读取并解密登录态，构造 Auth。
func resolveTraeFromRoot(root string) (adapter.Auth, error) {
	storagePath := filepath.Join(root, "User", "globalStorage", "storage.json")
	raw, err := os.ReadFile(storagePath)
	if err != nil {
		return adapter.Auth{}, err
	}
	var store map[string]any
	if err := json.Unmarshal(raw, &store); err != nil {
		return adapter.Auth{}, err
	}

	// 登录态键：优先固定键名，否则遍历所有 iCubeAuthInfo:// 键找出含 token 的。
	encKeys := []string{"iCubeAuthInfo://icube.cloudide"}
	for k := range store {
		if strings.HasPrefix(k, "iCubeAuthInfo://") && !containsStr(encKeys, k) {
			encKeys = append(encKeys, k)
		}
	}
	var plain []byte
	for _, key := range encKeys {
		s, ok := store[key].(string)
		if !ok || s == "" {
			continue
		}
		p, e := adapter.TraeDecrypt(s)
		if e == nil && len(p) > 0 {
			plain = p
			break
		}
	}
	if len(plain) == 0 {
		return adapter.Auth{}, fmt.Errorf("未找到可解密的 Trae 登录态")
	}

	var sess struct {
		Token        string `json:"token"`
		RefreshToken string `json:"refreshToken"`
		ExpiredAt    string `json:"expiredAt"`
		UserID       string `json:"userId"`
		Host         string `json:"host"`
		UserRegion   struct {
			Region string `json:"region"`
		} `json:"userRegion"`
		Account struct {
			Username  string `json:"username"`
			Email     string `json:"email"`
			AvatarURL string `json:"avatar_url"`
			Mobile    string `json:"nonPlainTextMobile"`
			Scope     string `json:"scope"`
		} `json:"account"`
	}
	if err := json.Unmarshal(plain, &sess); err != nil {
		return adapter.Auth{}, err
	}
	if sess.Token == "" {
		return adapter.Auth{}, fmt.Errorf("解密成功但会话中没有 token")
	}

	acct := adapter.AccountInfo{
		LoggedIn: true,
		Name:     sess.Account.Username,
		UID:      sess.UserID,
		Email:    sess.Account.Email,
		Phone:    sess.Account.Mobile,
		Avatar:   sess.Account.AvatarURL,
	}
	if sess.Account.Scope == "marscode" {
		acct.Note = "Trae CN 个人版"
	}
	if sess.ExpiredAt != "" {
		if t, err := time.Parse(time.RFC3339, sess.ExpiredAt); err == nil {
			acct.ExpireAt = t
		}
	}

	// x-device-id 只认服务端注册过的数字设备号（键名 icube-dc 后面的部分）。
	// telemetry.devDeviceId 是遥测 UUID，用它签到会稳定返回 9074。
	deviceID := traeRegisteredDeviceID(store)
	if deviceID == "" {
		deviceID, _ = store["telemetry.devDeviceId"].(string)
	}
	endpoint := sess.Host
	if endpoint == "" {
		endpoint = "https://api.trae.cn"
	}
	region := sess.UserRegion.Region
	if region == "" {
		region = "CN"
	}
	extra := map[string]string{
		"trae_device_id": deviceID,
		"trae_endpoint":  endpoint,
		"trae_region":    region,
	}
	return adapter.Auth{Token: sess.Token, Extra: extra, Account: acct}, nil
}

// traeRegisteredDeviceID 从 storage.json 的键名取 Trae 服务端注册过的设备号。
// 客户端把它写在键名上：iCubeAuthInfo://icube-dc:1276992117801024。
// 只有 12~20 位纯数字才是有效设备号；UUID 形式的 telemetry.devDeviceId 不算。
func traeRegisteredDeviceID(store map[string]any) string {
	const prefix = "iCubeAuthInfo://icube-dc:"
	for key := range store {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		id := strings.TrimPrefix(key, prefix)
		if len(id) < 12 || len(id) > 20 {
			continue
		}
		valid := true
		for _, c := range id {
			if c < '0' || c > '9' {
				valid = false
				break
			}
		}
		if valid {
			return id
		}
	}
	return ""
}

// containsStr 判断字符串切片中是否包含目标值。
func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- Qoder CN

// resolveQoder 读取 Qoder CN 桌面端登录态并返回 Auth。
func resolveQoder() (adapter.Auth, error) {
	appdata := os.Getenv("APPDATA")
	if appdata == "" {
		return adapter.Auth{}, fmt.Errorf("未设置 APPDATA 环境变量")
	}
	roots, err := filepath.Glob(filepath.Join(appdata, "com.qodercn.app*"))
	if err != nil || len(roots) == 0 {
		return adapter.Auth{}, fmt.Errorf("未找到 Qoder CN 登录态目录（请先登录 Qoder CN 桌面端）")
	}
	// pick the most recently modified root
	root := roots[0]
	var bestMod int64 = -1
	for _, r := range roots {
		if fi, e := os.Stat(r); e == nil && fi.ModTime().Unix() > bestMod {
			bestMod = fi.ModTime().Unix()
			root = r
		}
	}

	raw, err := os.ReadFile(filepath.Join(root, "auth.v1.dat"))
	if err != nil {
		return adapter.Auth{}, fmt.Errorf("读取 auth.v1.dat 失败: %w", err)
	}
	if len(raw) < 3+12+16+2 || string(raw[:3]) != "v10" {
		return adapter.Auth{}, fmt.Errorf("auth.v1.dat 格式未知（%q）", string(raw[:3]))
	}
	ls, err := os.ReadFile(filepath.Join(root, "Local State"))
	if err != nil {
		return adapter.Auth{}, fmt.Errorf("读取 Local State 失败: %w", err)
	}
	var state struct {
		OSCrypt struct {
			EncryptedKey string `json:"encrypted_key"`
		} `json:"os_crypt"`
	}
	if err := json.Unmarshal(ls, &state); err != nil {
		return adapter.Auth{}, err
	}
	keyBlob, err := base64.StdEncoding.DecodeString(state.OSCrypt.EncryptedKey)
	if err != nil {
		return adapter.Auth{}, fmt.Errorf("解码加密密钥失败: %w", err)
	}
	if len(keyBlob) < 5 || string(keyBlob[:5]) != "DPAPI" {
		return adapter.Auth{}, fmt.Errorf("Local State 的 os_crypt 结构变化")
	}
	key, err := dpapiUnprotect(keyBlob[5:])
	if err != nil {
		return adapter.Auth{}, fmt.Errorf("DPAPI 解密钥失败: %w", err)
	}
	plain, err := aesGCMDecrypt(key, raw[3:15], raw[15:])
	if err != nil {
		return adapter.Auth{}, fmt.Errorf("AES-GCM 解密失败: %w", err)
	}
	var sess struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expiresAt"`
		User      struct {
			ID        string `json:"id"`
			Name      string `json:"name"`
			Email     string `json:"email"`
			Phone     string `json:"phone"`
			AvatarURL string `json:"avatarUrl"`
		} `json:"user"`
	}
	if err := json.Unmarshal(plain, &sess); err != nil {
		return adapter.Auth{}, err
	}
	if sess.Token == "" {
		return adapter.Auth{}, fmt.Errorf("解密成功但会话中没有 token")
	}
	acct := adapter.AccountInfo{
		LoggedIn: true,
		Name:     firstNonEmpty(sess.User.Name, sess.User.Email),
		UID:      sess.User.ID,
		Phone:    sess.User.Phone,
		Email:    sess.User.Email,
		Avatar:   sess.User.AvatarURL,
	}
	if sess.ExpiresAt != "" {
		if t, err := time.Parse(time.RFC3339, sess.ExpiresAt); err == nil {
			acct.ExpireAt = t
			acct.Note = "令牌到期 " + t.Local().Format("2006-01-02")
		}
	}
	// 活动接口对设备指纹头敏感：机器 ID / 客户端版本都取真实值。
	extra := map[string]string{"product": "Qoder"}
	if mid := adapter.QoderMachineID(root); mid != "" {
		extra["qoder_machine_id"] = mid
	}
	if v := adapter.QoderVersion(""); v != "" {
		extra["qoder_version"] = v
	}
	extra["qoder_client_version"] = "10"
	if tok := adapter.QoderMachineToken(""); tok["Cosy-MachineToken"] != "" {
		extra["qoder_machine_token"] = tok["Cosy-MachineToken"]
	}

	return adapter.Auth{
		Token:   sess.Token,
		Extra:   extra,
		Account: acct,
	}, nil
}

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// ---------------------------------------------------------------- WorkBuddy / CodeBuddy

// workbuddyAuthHelperJS is the credential helper borrowed from the reference
// implementation. It runs inside the client's Electron runtime to decrypt the
// sym-v1 envelope using the app's native secure-storage binding.
const workbuddyAuthHelperJS = `'use strict';
const crypto = require('crypto');
const inputLimit = 65536;
const failure = reason => { throw {reason}; };
const object = x => x !== null && typeof x === 'object' && !Array.isArray(x);
function base64(value, length) {
  if (typeof value !== 'string' || value.length > inputLimit) failure('INVALID_FORMAT');
  const bytes = Buffer.from(value, 'base64');
  if (bytes.toString('base64') !== value || (length !== undefined && bytes.length !== length))
    failure('INVALID_FORMAT');
  return bytes;
}
function utf8(bytes) {
  const text = bytes.toString('utf8');
  if (!Buffer.from(text, 'utf8').equals(bytes)) failure('INVALID_FORMAT');
  return text;
}
function decode(value) {
  if (!object(value) || Object.keys(value).sort().join(',') !== '$wbEncrypted,envelope' || value.$wbEncrypted !== 1)
    failure('UNSUPPORTED_ENVELOPE');
  let envelope;
  try { envelope = JSON.parse(utf8(base64(value.envelope))); }
  catch (e) { failure(e.reason || 'INVALID_FORMAT'); }
  if (!object(envelope) || !Number.isInteger(envelope.suite)) failure('INVALID_FORMAT');
  if (envelope.suite !== 1) failure('UNSUPPORTED_ENVELOPE');
  if (Object.keys(envelope).sort().join(',') !== 'authTag,ciphertext,keyId,nonce,suite' ||
      typeof envelope.keyId !== 'string' || !/^[0-9a-f]{16}$/.test(envelope.keyId)) failure('INVALID_FORMAT');
  return {keyId: envelope.keyId, nonce: base64(envelope.nonce, 12),
    tag: base64(envelope.authTag, 16), ciphertext: base64(envelope.ciphertext)};
}
function nativeStorage() {
  try {
    const storage = process._linkedBinding('electron_browser_workbuddy_storage');
    if (typeof storage.loggerGet !== 'function') failure('RUNTIME_UNAVAILABLE');
    return storage;
  } catch (_) { failure('RUNTIME_UNAVAILABLE'); }
}
function decrypt(envelope) {
  let payload;
  try { payload = JSON.parse(nativeStorage().loggerGet()); }
  catch (_) { failure('RUNTIME_UNAVAILABLE'); }
  let key;
  let plaintext;
  try {
    if (!object(payload) || payload.version !== 1) failure('RUNTIME_UNAVAILABLE');
    let secret;
    try { secret = base64(payload.atRestSecretKey, 32); }
    catch (_) { failure('RUNTIME_UNAVAILABLE'); }
    const empty = secret.every(b => b === 0);
    secret.fill(0);
    if (empty) failure('RUNTIME_UNAVAILABLE');
    key = crypto.createHash('sha256').update(payload.atRestSecretKey, 'utf8').digest();
    payload = null;
    if (crypto.createHash('sha256').update(key).digest('hex').slice(0, 16) !== envelope.keyId)
      failure('KEY_MISMATCH');
    const lp = s => {
      const bytes = Buffer.from(s, 'utf8');
      const length = Buffer.alloc(4); length.writeUInt32BE(bytes.length);
      return Buffer.concat([length, bytes]);
    };
    const aad = Buffer.concat([Buffer.from('WB-AAD\0', 'ascii'), Buffer.from([1]),
      lp('WBEV1'), lp('sym-v1'), Buffer.from([0, 0, 0, 1]), lp(envelope.keyId), Buffer.from([2, 0, 0])]);
    try {
      const cipher = crypto.createDecipheriv('aes-256-gcm', key, envelope.nonce, {authTagLength: 16});
      cipher.setAAD(aad); cipher.setAuthTag(envelope.tag);
      plaintext = Buffer.concat([cipher.update(envelope.ciphertext), cipher.final()]);
    } catch (_) { failure('DECRYPT_FAILED'); }
    const token = utf8(plaintext);
    if (!token.length || token.length > 32768 || !/^[A-Za-z0-9._~+\/-]+=*$/.test(token))
      failure('INVALID_FORMAT');
    return token;
  } finally {
    if (key) key.fill(0);
    if (plaintext) plaintext.fill(0);
  }
}
let chunks = [], size = 0;
function reply(value) {
  process.stdout.write(JSON.stringify({version: 1, ...value}), () => process.exit(value.ok ? 0 : 1));
}
process.stdin.on('data', chunk => {
  size += chunk.length;
  if (size > inputLimit) reply({ok: false, reason: 'INVALID_FORMAT'});
  else chunks.push(chunk);
});
process.stdin.on('error', () => reply({ok: false, reason: 'HELPER_PROTOCOL'}));
process.stdin.on('end', () => {
  try {
    const request = JSON.parse(utf8(Buffer.concat(chunks))); chunks = [];
    if (!object(request) || request.version !== 1) failure('HELPER_PROTOCOL');
    if (request.operation === 'probe') {
      nativeStorage();
      if (!crypto.getCiphers().includes('aes-256-gcm')) failure('RUNTIME_UNAVAILABLE');
      reply({ok: true, electron: process.versions.electron || 'unknown'});
    } else if (request.operation === 'decrypt') {
      reply({ok: true, accessToken: decrypt(decode(request.value))});
    } else failure('HELPER_PROTOCOL');
  } catch (e) {
    const reasons = ['INVALID_FORMAT','UNSUPPORTED_ENVELOPE','RUNTIME_UNAVAILABLE',
      'KEY_MISMATCH','DECRYPT_FAILED','HELPER_PROTOCOL'];
    reply({ok: false, reason: reasons.includes(e.reason) ? e.reason : 'HELPER_PROTOCOL'});
  }
});
`

// resolveWorkBuddy 读取 workbuddy-desktop.info 并通过 Electron 运行时解密得到 Auth。
func resolveWorkBuddy() (adapter.Auth, error) {
	infoPath := findWorkBuddyAuthFile()
	if infoPath == "" {
		return adapter.Auth{}, fmt.Errorf("未找到 workbuddy-desktop.info（请先登录 WorkBuddy/CodeBuddy 桌面端，或用 WORKBUDDY_AUTH_FILE 指定）")
	}
	raw, err := os.ReadFile(infoPath)
	if err != nil {
		return adapter.Auth{}, fmt.Errorf("读取 workbuddy-desktop.info 失败: %w", err)
	}
	var info struct {
		Auth struct {
			AccessToken json.RawMessage `json:"accessToken"`
			Domain      string          `json:"domain"`
			Endpoint    string          `json:"endpoint"`
		} `json:"auth"`
		Account struct {
			UID          string `json:"uid"`
			EnterpriseID string `json:"enterpriseId"`
			UIN          string `json:"uin"`
			AccountType  string `json:"type"`
			AvatarURL    string `json:"avatarUrl"`
			UniqueUserID string `json:"uniqueUserId"`
		} `json:"account"`
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		return adapter.Auth{}, err
	}
	if len(info.Auth.AccessToken) == 0 || info.Account.UID == "" {
		return adapter.Auth{}, fmt.Errorf("登录态不完整（缺 accessToken 或 uid）")
	}

	extra := map[string]string{
		"uid":           info.Account.UID,
		"enterprise_id": info.Account.EnterpriseID,
		"domain":        info.Auth.Domain,
	}
	endpoint := info.Auth.Endpoint
	if endpoint == "" {
		endpoint = "https://copilot.tencent.com"
	}
	extra["endpoint"] = endpoint

	// accessToken 可能是明文字符串，也可能是 sym-v1 加密信封对象。
	var token string
	var plain string
	if err := json.Unmarshal(info.Auth.AccessToken, &plain); err == nil && plain != "" {
		token = plain
	} else {
		var env struct {
			WbEncrypted int    `json:"$wbEncrypted"`
			Envelope    string `json:"envelope"`
		}
		if e2 := json.Unmarshal(info.Auth.AccessToken, &env); e2 != nil || env.WbEncrypted != 1 || env.Envelope == "" {
			return adapter.Auth{}, fmt.Errorf("accessToken 既不是明文也不是有效信封: %v", e2)
		}
		runtime, rerr := findWorkBuddyRuntime()
		if rerr != nil {
			return adapter.Auth{}, rerr
		}
		// 传入完整信封对象 { "$wbEncrypted": 1, "envelope": "..." }
		token, rerr = decryptEnvelope(runtime, info.Auth.AccessToken)
		if rerr != nil {
			return adapter.Auth{}, rerr
		}
	}
	if token == "" {
		return adapter.Auth{}, fmt.Errorf("登录态中无有效 accessToken")
	}
	return adapter.Auth{
		Token:   token,
		Extra:   extra,
		Account: workBuddyAccount(info.Account, token),
	}, nil
}

// workBuddyAccount builds the display account info for WorkBuddy/CodeBuddy.
// The access token is a JWT carrying the identity claims (nickname / email /
// phone), while the local info file adds the stable uid, uin and avatar.
func workBuddyAccount(acct struct {
	UID          string `json:"uid"`
	EnterpriseID string `json:"enterpriseId"`
	UIN          string `json:"uin"`
	AccountType  string `json:"type"`
	AvatarURL    string `json:"avatarUrl"`
	UniqueUserID string `json:"uniqueUserId"`
}, token string) adapter.AccountInfo {
	out := adapter.AccountInfo{
		LoggedIn: true,
		UID:      acct.UID,
		Avatar:   acct.AvatarURL,
	}
	if acct.AccountType == "enterprise" || acct.EnterpriseID != "" {
		out.Note = "企业账号"
	} else if acct.AccountType != "" {
		out.Note = "个人账号"
	}
	if claims, err := jwt.Decode(token); err == nil {
		out.Name = jwt.String(claims, "nickname", "preferred_username", "name")
		out.Email = jwt.String(claims, "email")
		out.Phone = jwt.String(claims, "preferred_username")
		if sub := jwt.String(claims, "sub"); sub != "" && out.UID == "" {
			out.UID = sub
		}
		if exp, ok := jwt.Int64(claims, "exp"); ok {
			out.ExpireAt = time.Unix(exp, 0)
		}
	}
	if out.Name == "" {
		out.Name = firstNonEmpty(acct.UniqueUserID, acct.UIN, acct.UID)
	}
	return out
}

// findWorkBuddyAuthFile searches the known locations for the desktop client's
// credential file, honoring WORKBUDDY_AUTH_FILE. Mirrors the reference
// find_auth_file() (LOCALAPPDATA first, then macOS/Linux, then fallback).
func findWorkBuddyAuthFile() string {
	if override := os.Getenv("WORKBUDDY_AUTH_FILE"); override != "" {
		if _, err := os.Stat(override); err == nil {
			return override
		}
		return ""
	}
	home, _ := os.UserHomeDir()
	local := os.Getenv("LOCALAPPDATA")
	if local == "" && home != "" {
		local = filepath.Join(home, "AppData", "Local")
	}
	xdg := os.Getenv("XDG_DATA_HOME")
	if xdg == "" && home != "" {
		xdg = filepath.Join(home, ".local", "share")
	}
	cands := []string{}
	if local != "" {
		cands = append(cands, filepath.Join(local, "CodeBuddyExtension", "Data", "Public", "auth", "workbuddy-desktop.info"))
	}
	if home != "" {
		cands = append(cands,
			filepath.Join(home, "Library", "Application Support", "CodeBuddyExtension", "Data", "Public", "auth", "workbuddy-desktop.info"),
			filepath.Join(home, ".workbuddy", "auth", "workbuddy-desktop.info"),
		)
	}
	if xdg != "" {
		cands = append(cands, filepath.Join(xdg, "CodeBuddyExtension", "Data", "Public", "auth", "workbuddy-desktop.info"))
	}
	for _, c := range cands {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return ""
}

// findWorkBuddyRuntime 定位本机 WorkBuddy Electron 可执行文件，可用 WORKBUDDY_EXE 覆盖。
func findWorkBuddyRuntime() (string, error) {
	if e := os.Getenv("WORKBUDDY_EXE"); e != "" {
		if _, err := os.Stat(e); err == nil {
			return e, nil
		}
	}
	for _, c := range workbuddyRuntimeCandidates() {
		if _, err := os.Stat(c); err == nil {
			return c, nil
		}
	}
	return "", fmt.Errorf("未找到 WorkBuddy 客户端（可用 WORKBUDDY_EXE 指定其路径）")
}

// workbuddyRuntimeCandidates lists the known install layouts for the WorkBuddy
// Electron runtime. Both "WorkBuddy" and "WorkBuddyAI" folder names are tried
// because the product has shipped under both.
//
// 重要（5.12.x 起）：安装根目录的 WorkBuddy.exe 只是**启动器**，运行时会打印
// "activation-log launch ..." 并拉起 versions\<ver>\WorkBuddy-app.exe 子进程，
// 自身不产出 helper 的 JSON。真正的 Electron 运行时是 WorkBuddy-app.exe，必须优先。
func workbuddyRuntimeCandidates() []string {
	var roots []string
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		roots = append(roots,
			filepath.Join(local, "Programs", "WorkBuddy"),
			filepath.Join(local, "Programs", "WorkBuddyAI"))
	}
	for _, ev := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		if p := os.Getenv(ev); p != "" {
			roots = append(roots,
				filepath.Join(p, "WorkBuddy"),
				filepath.Join(p, "WorkBuddyAI"))
		}
	}
	roots = append(roots, `D:\Program Files\WorkBuddyAI`)

	var cands []string
	// 1) 现代化布局：<root>\WorkBuddy-app.exe 与 <root>\versions\<ver>\WorkBuddy-app.exe
	for _, root := range roots {
		cands = append(cands, filepath.Join(root, "WorkBuddy-app.exe"))
		matches, _ := filepath.Glob(filepath.Join(root, "versions", "*", "WorkBuddy-app.exe"))
		if len(matches) > 1 {
			// 版本号字典序倒排，优先最新版本
			sort.Sort(sort.Reverse(sort.StringSlice(matches)))
		}
		cands = append(cands, matches...)
	}
	// 2) 兜底：旧布局的 WorkBuddy.exe（可能是启动器，仅在找不到 app 时使用）
	for _, root := range roots {
		cands = append(cands, filepath.Join(root, "WorkBuddy.exe"))
	}
	return cands
}

// decryptEnvelope 调用 WorkBuddy 客户端的 Electron 运行时解密凭据信封。
func decryptEnvelope(runtime string, value json.RawMessage) (string, error) {
	req := map[string]any{"version": 1, "operation": "decrypt", "value": value}
	data, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	if len(data) > 65536 {
		return "", fmt.Errorf("请求数据过大")
	}
	// 关键：Node/Electron 的 -e 参数是「脚本源码」而非文件路径，
	// 参考实现即把 helper JS 源码直接作为 -e 参数传入。
	cmd := exec.Command(runtime, "-e", workbuddyAuthHelperJS)
	cmd.Env = filteredEnv()
	cmd.Env = append(cmd.Env, "ELECTRON_RUN_AS_NODE=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.Stdin = bytes.NewReader(data)
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("凭据助手运行失败: %v: %s", err, stderr.String())
	}
	var reply struct {
		Version     int    `json:"version"`
		Ok          bool   `json:"ok"`
		Reason      string `json:"reason"`
		AccessToken string `json:"accessToken"`
	}
	// 运行时可能往 stdout 打日志（例如 activation-log launch ...），
	// 因此先整体解析，失败后再从输出里提取最后一个 JSON 对象。
	out := stdout.Bytes()
	if err := json.Unmarshal(out, &reply); err != nil {
		if obj := lastJSONObject(out); obj != nil {
			if e2 := json.Unmarshal(obj, &reply); e2 != nil {
				return "", fmt.Errorf("凭据助手返回无法解析（runtime=%s）: %s", runtime, truncateOutput(stdout.String()))
			}
		} else {
			return "", fmt.Errorf("凭据助手未返回 JSON（runtime=%s）: %s", runtime, truncateOutput(stdout.String()))
		}
	}
	if !reply.Ok || reply.AccessToken == "" {
		return "", fmt.Errorf("解密失败: %s", reply.Reason)
	}
	return reply.AccessToken, nil
}

// lastJSONObject 从混合输出中提取最后一个完整的 JSON 对象（字符串感知的括号匹配）。
// 运行时日志会出现在 JSON 前后，直接 Unmarshal 整段输出会失败。
func lastJSONObject(b []byte) []byte {
	var last []byte
	depth := 0
	start := -1
	inStr := false
	esc := false
	for i, c := range b {
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			if depth > 0 {
				inStr = true
			}
		case '{':
			if depth == 0 {
				start = i
			}
			depth++
		case '}':
			if depth > 0 {
				depth--
				if depth == 0 && start >= 0 {
					last = b[start : i+1]
					start = -1
				}
			}
		}
	}
	return last
}

// truncateOutput 截断过长输出，避免错误信息刷屏。
func truncateOutput(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}

// filteredEnv strips NODE_/ELECTRON_/WORKBUDDY_ vars that could confuse the child.
func filteredEnv() []string {
	out := []string{}
	for _, e := range os.Environ() {
		k := strings.SplitN(e, "=", 2)[0]
		up := strings.ToUpper(k)
		if strings.HasPrefix(up, "NODE_") || strings.HasPrefix(up, "ELECTRON_") || strings.HasPrefix(up, "WORKBUDDY_") {
			continue
		}
		out = append(out, e)
	}
	return out
}
