package adapter

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// TraeAdapter implements the Trae CN daily check-in.
//
// 协议来源：逆向 Trae CN 客户端（D:\Program Files\Trae CN\resources\app\out\main.js）
// 并用本机登录态实测（2026-11-19）。
//
//	POST https://api.trae.cn/trae/api/v2/ug/checkin_credits/status   {req_source:1}
//	POST https://api.trae.cn/trae/api/v2/ug/checkin_credits/claim    {req_source:1}
//
// 关键点：
//   - 鉴权头是 "Authorization: Cloud-IDE-JWT <token>"（不是 Bearer！用 Bearer 会
//     返回 code 1001 认证失败）。token 来自本地加密登录态，见 TraeDecrypt。
//   - 必须带 x-device-id，且只能是客户端注册过的数字设备号：storage.json 的
//     键名 iCubeAuthInfo://icube-dc:<16位数字>。遥测字段 telemetry.devDeviceId
//     是 UUID，服务端会稳定返回 code 9074「当前参与用户太多，请稍后再试」，
//     这个文案是设备号无效的误导提示，并非限流，重试没用。
//   - status 响应：{code:0, enable:true, checked_in:bool, credits:100}。
//     checked_in=true 表示今日已签（幂等），false 才调 claim。
//   - claim 幂等：已签时同样返回 {code:0, message:"success"}。
//   - 账户积分余额：POST /trae/api/v2/pay/ide_user_ent_usage 的 total_balance，
//     套餐名取 user_entitlement_pack_list[].display_desc（如"免费"）。
type TraeAdapter struct {
	name     string
	base     string
	verified bool
}

// TraeProductName 是 Trae CN 在产品列表里的展示名。
const TraeProductName = "Trae CN"

// NewTraeAdapter builds the Trae CN adapter.
func NewTraeAdapter() *TraeAdapter {
	return &TraeAdapter{name: TraeProductName, base: "https://api.trae.cn", verified: true}
}

// Name 返回产品展示名「Trae CN」。
func (t *TraeAdapter) Name() string { return t.name }

// Kind 返回所需凭据类型（桌面端令牌）。
func (t *TraeAdapter) Kind() CredKind { return CredDesktopToken }

// Domain 返回空字符串，桌面端令牌不绑定浏览器域。
func (t *TraeAdapter) Domain() string { return "" }

// traeHeaders 构造 Trae CN 的请求头。
func traeHeaders(token, deviceID string) map[string]string {
	h := map[string]string{
		"Accept":        "application/json",
		"Content-Type":  "application/json",
		"Authorization": "Cloud-IDE-JWT " + strings.TrimSpace(token),
		"User-Agent":    "Trae CN",
		"X-User-Region": "CN",
	}
	if deviceID != "" {
		h["x-device-id"] = deviceID
	}
	return h
}

// TraeCheckinStatus 是签到状态接口的解析结果。
type TraeCheckinStatus struct {
	Code      int
	Enable    bool
	CheckedIn bool
	Credits   float64
	Extra     float64
	Message   string
}

// QueryTraeCheckinStatus 查询 Trae 今日签到状态。
func QueryTraeCheckinStatus(ctx context.Context, token, deviceID string) (TraeCheckinStatus, error) {
	var out TraeCheckinStatus
	headers := traeHeaders(token, deviceID)
	resp, body, err := DoRequest(ctx, "POST",
		"https://api.trae.cn/trae/api/v2/ug/checkin_credits/status", headers, []byte(`{"req_source":1}`), 3)
	if err != nil {
		return out, err
	}
	if resp != nil && (resp.StatusCode == 401 || resp.StatusCode == 403) {
		return out, fmt.Errorf("登录态被拒绝（HTTP %d），请打开 Trae CN 重新登录", resp.StatusCode)
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return out, fmt.Errorf("解析签到状态失败: %w", err)
	}
	out.Code = int(numVal(Dig(m, "code")))
	out.Enable = boolVal(Dig(m, "enable"))
	out.CheckedIn = boolVal(Dig(m, "checked_in"))
	out.Credits = numVal(Dig(m, "credits"))
	out.Extra = numVal(Dig(m, "extra_credits"))
	out.Message, _ = Dig(m, "message").(string)
	if out.Code != 0 {
		return out, fmt.Errorf("签到状态异常 code=%d: %s", out.Code, out.Message)
	}
	return out, nil
}

// TraeBalance 是账户积分余额查询结果。
type TraeBalance struct {
	Total float64
	Plan  string
}

// QueryTraeBalance 查询 Trae 账户积分余额与套餐名。
func QueryTraeBalance(ctx context.Context, token, deviceID string) (TraeBalance, error) {
	var out TraeBalance
	headers := traeHeaders(token, deviceID)
	_, body, err := DoRequest(ctx, "POST",
		"https://api.trae.cn/trae/api/v2/pay/ide_user_ent_usage", headers, []byte(`{}`), 3)
	if err != nil {
		return out, err
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return out, err
	}
	out.Total = numVal(Dig(m, "total_balance"))
	// 套餐名取第一个权益包的 display_desc。
	if packs, ok := Dig(m, "user_entitlement_pack_list").([]any); ok {
		for _, it := range packs {
			if p, ok := it.(map[string]any); ok {
				if d, ok := p["display_desc"].(string); ok && d != "" {
					out.Plan = d
					break
				}
			}
		}
	}
	return out, nil
}

// Checkin 查询今日签到状态，未签时领取 Trae CN 积分。
func (t *TraeAdapter) Checkin(ctx context.Context, auth Auth) (Result, error) {
	if !t.verified && !allowUnverified() {
		return Result{Product: t.name, Status: StatusSkipped,
			Message: "签到接口待验证（设 ALLOW_UNVERIFIED=1 可试运行）"}, nil
	}
	token := auth.Token
	if token == "" {
		return Result{Product: t.name, Status: StatusSkipped, Message: "未找到桌面端登录态"}, nil
	}
	deviceID := auth.Extra["trae_device_id"]

	st, err := QueryTraeCheckinStatus(ctx, token, deviceID)
	if err != nil {
		return Result{Product: t.name, Status: StatusError, Message: err.Error(), NeedsAttention: true}, err
	}
	if !st.Enable {
		return Result{Product: t.name, Status: StatusInactive, Message: "当前无签到活动"}, nil
	}
	if st.CheckedIn {
		return Result{Product: t.name, Status: StatusAlready, Message: "今日已签到"}, nil
	}

	// 领取今日积分。
	headers := traeHeaders(token, deviceID)
	_, body, err := DoRequest(ctx, "POST",
		"https://api.trae.cn/trae/api/v2/ug/checkin_credits/claim", headers, []byte(`{"req_source":1}`), 3)
	if err != nil {
		return Result{Product: t.name, Status: StatusError, Message: err.Error(), NeedsAttention: true}, err
	}
	var claim map[string]any
	if err := json.Unmarshal(body, &claim); err != nil {
		return Result{Product: t.name, Status: StatusError, Message: "解析领取响应失败", NeedsAttention: true}, err
	}
	code := int(numVal(Dig(claim, "code")))
	if code != 0 {
		return Result{Product: t.name, Status: StatusError,
			Message: fmt.Sprintf("领取失败 code=%d: %s", code, claimMessage(claim)), NeedsAttention: true}, nil
	}
	// 奖励数额：优先用 status 接口下发的 credits。
	points := int(st.Credits)
	if points <= 0 {
		points = int(numVal(Dig(claim, "credits")))
	}
	return Result{Product: t.name, Status: StatusSuccess, Points: points,
		Message: fmt.Sprintf("签到成功，获得 %d 积分", points)}, nil
}

// claimMessage 从领取响应中提取 message 字段，缺失时返回未知错误。
func claimMessage(m map[string]any) string {
	if s, ok := Dig(m, "message").(string); ok {
		return s
	}
	return "未知错误"
}

// ---------------------------------------------------------------- 辅助数值转换

// numVal 把 JSON 解码后的数字字段统一转换为 float64，兼容字符串与 json.Number。
func numVal(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case json.Number:
		f, _ := x.Float64()
		return f
	case int:
		return float64(x)
	case string:
		var f float64
		fmt.Sscanf(x, "%f", &f)
		return f
	}
	return 0
}

// boolVal 把 JSON 解码后的布尔字段统一转换为 bool，兼容 0/1 与字符串。
func boolVal(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x != 0
	case string:
		return x == "true" || x == "1"
	}
	return false
}

// ---------------------------------------------------------------- 登录态解密
//
// Trae 把登录态存在 %APPDATA%/Trae CN/User/globalStorage/storage.json 的
// iCubeAuthInfo://icube.cloudide 键里，值是自定义加密信封的 base64：
//
//	[6字节 magic][32字节随机 key][AES-CBC 密文]
//	magic = 74 63 05 10 00 00 (AES) 或 12 39 20 20 02 03 (AES_PRIVATE)
//
// 解密算法（逆向 main.js 的 CYe/Spe/vYe/hC）：
//   mask = Ppe^XOR Npe（AES）或 Ipe^XOR xpe（AES_PRIVATE），各 64 字节常量
//   o = SHA512(key)
//   n = o(64) || mask(64)；c = SHA512(n)；n[0:64] = c
//   aesKey = n[0:16]，iv = n[16:32]
//   plain = AES-CBC-Decrypt(aesKey, iv, ciphertext)
//   plain = [64字节 hash][JSON][PKCS7 padding]
//
// 这里返回解密出的 JSON 字节（去掉前 64 字节 hash 与尾部 padding）。

var traeIpe = []byte{191, 192, 216, 250, 122, 246, 220, 97, 31, 254, 98, 27, 8, 72, 71, 176, 135, 99, 96, 18, 127, 101, 203, 104, 211, 102, 191, 125, 37, 72, 150, 156, 51, 229, 121, 35, 17, 153, 141, 177, 110, 131, 150, 128, 172, 255, 254, 6, 18, 140, 55, 62, 236, 249, 135, 64, 135, 12, 117, 4, 89, 149, 168, 209}
var traexpe = []byte{246, 204, 26, 232, 232, 70, 129, 109, 223, 146, 169, 242, 23, 241, 105, 145, 50, 196, 165, 42, 254, 120, 3, 54, 244, 207, 209, 85, 53, 6, 138, 106, 175, 148, 31, 204, 186, 186, 165, 182, 87, 142, 49, 10, 39, 110, 26, 154, 86, 56, 173, 125, 18, 64, 198, 225, 99, 99, 83, 82, 191, 134, 76, 170}
var traePpe = []byte{82, 9, 106, 213, 48, 54, 165, 56, 191, 64, 163, 158, 129, 243, 215, 251, 124, 227, 57, 130, 155, 47, 255, 135, 52, 142, 67, 68, 196, 222, 233, 203, 84, 123, 148, 50, 166, 194, 35, 61, 238, 76, 149, 11, 66, 250, 195, 78, 8, 46, 161, 102, 40, 217, 36, 178, 118, 91, 162, 73, 109, 139, 209, 37}
var traeNpe = []byte{31, 221, 168, 51, 136, 7, 199, 49, 177, 18, 16, 89, 39, 128, 236, 95, 96, 81, 127, 169, 25, 181, 74, 13, 45, 229, 122, 159, 147, 201, 156, 239, 160, 224, 59, 77, 174, 42, 245, 176, 200, 235, 187, 60, 131, 83, 153, 97, 23, 43, 4, 126, 186, 119, 214, 38, 225, 105, 20, 99, 85, 33, 12, 125}

// traeXor 对两个等长字节切片逐位异或，用于还原 Trae 解密密钥的掩码。
func traeXor(a, b []byte) []byte {
	out := make([]byte, len(a))
	for i := range a {
		out[i] = a[i] ^ b[i]
	}
	return out
}

// TraeDecrypt 解密 Trae 登录态信封，返回其中的 JSON 字节（已去 hash 与 padding）。
func TraeDecrypt(encB64 string) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encB64))
	if err != nil {
		return nil, fmt.Errorf("base64 解码失败: %w", err)
	}
	if len(data) < 6+32 {
		return nil, fmt.Errorf("登录态信封过短（%d 字节）", len(data))
	}
	// magic 判断版本：AES_PRIVATE = [18,57,32,32,2,3]，其余按 AES。
	private := data[2] == 18 && data[3] == 57 && data[4] == 32 && data[5] == 32
	mask := traeXor(traePpe, traeNpe)
	if private {
		mask = traeXor(traeIpe, traexpe)
	}
	key := data[6 : 6+32]
	o := sha512.Sum512(key)

	n := make([]byte, 128)
	copy(n[0:64], o[:])
	copy(n[64:128], mask[:64])
	c := sha512.Sum512(n)
	copy(n[0:64], c[:])

	block, err := aes.NewCipher(n[0:16])
	if err != nil {
		return nil, err
	}
	ct := data[6+32:]
	if len(ct)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("密文长度 %d 不是块大小的整数倍", len(ct))
	}
	plain := make([]byte, len(ct))
	cipher.NewCBCDecrypter(block, n[16:32]).CryptBlocks(plain, ct)
	// 前 64 字节是内容 hash，之后是 JSON（尾部带 PKCS7 padding）。
	if len(plain) <= 64 {
		return nil, fmt.Errorf("解密结果过短")
	}
	body := plain[64:]
	// 用 json.Decoder 读取第一个完整 JSON 对象，天然忽略尾部 padding。
	var probe json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(body))
	if err := dec.Decode(&probe); err != nil {
		return nil, fmt.Errorf("解密内容不是有效 JSON: %w", err)
	}
	return probe, nil
}
