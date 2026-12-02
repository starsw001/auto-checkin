package adapter

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"auto-checkin/internal/datadir"
)

// 本文件放「已从开源实现/客户端逆向并验证」的多个平台的签到适配器。
// 每个平台实现 CredentialResolver + Adapter：ResolveCred 读本机登录态，
// Checkin 先只读查状态、可领取才发写请求（幂等安全）。
// md5Hex / strOf / numVal 等通用函数复用包内已有定义（zhipu.go/qoder_web.go）。

// ---------------------------------------------------------------- 通用小工具

// uriComponent 等价于 JS encodeURIComponent（RFC3986 保留字不编码）。
func uriComponent(s string) string {
	return url.QueryEscape(s)
}

// getStr 从 map 取字符串（兼容 json 数字/字符串）。
func getStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if v, ok := m[key]; ok && v != nil {
		switch x := v.(type) {
		case string:
			return x
		case float64:
			return strconv.FormatFloat(x, 'f', -1, 64)
		}
	}
	return ""
}

// getInt 从 map 取整数值（兼容数字/字符串）。
func getInt(m map[string]any, key string) int {
	if m == nil {
		return 0
	}
	if v, ok := m[key]; ok && v != nil {
		switch x := v.(type) {
		case float64:
			return int(x)
		case int:
			return x
		case string:
			n, _ := strconv.Atoi(strings.TrimSpace(x))
			return n
		}
	}
	return 0
}

// getBool 从 map 取布尔（兼容 bool/数字）。
func getBool(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	if v, ok := m[key]; ok && v != nil {
		switch x := v.(type) {
		case bool:
			return x
		case float64:
			return x != 0
		}
	}
	return false
}

// asMap 把任意值断言为 map。
func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}

// stamp 生成当前本地时间戳文本。
func stamp() string { return time.Now().Format("2006-01-02 15:04:05") }

// respOK 兼容各平台 success 包装：code/status_code/statusInfo.code/base_resp.status_code == 0。
func respOK(m map[string]any) bool {
	if m == nil {
		return false
	}
	if v, ok := m["code"]; ok {
		if getInt(m, "code") == 0 || strOf(v) == "0" {
			return true
		}
	}
	if v, ok := m["status_code"]; ok {
		if getInt(m, "status_code") == 0 || strOf(v) == "0" {
			return true
		}
	}
	if si := asMap(m["statusInfo"]); si != nil && getInt(si, "code") == 0 {
		return true
	}
	// 火山 / MiniMax 系常用 base_resp.status_code 包装成功码。
	if br := asMap(m["base_resp"]); br != nil && getInt(br, "status_code") == 0 {
		return true
	}
	return false
}

// baseStatusCode 取出各平台错误码：优先 base_resp.status_code，其次 code / status_code。
// 用于「接口返回了非 0 码」时区分「今日已签（幂等）」与「真的失败」。
func baseStatusCode(m map[string]any) int {
	if m == nil {
		return 0
	}
	if br := asMap(m["base_resp"]); br != nil {
		if _, ok := br["status_code"]; ok {
			return getInt(br, "status_code")
		}
	}
	if _, ok := m["code"]; ok {
		return getInt(m, "code")
	}
	if _, ok := m["status_code"]; ok {
		return getInt(m, "status_code")
	}
	return 0
}

// baseStatusMsg 取出各平台的错误说明。
func baseStatusMsg(m map[string]any) string {
	if m == nil {
		return ""
	}
	if br := asMap(m["base_resp"]); br != nil {
		if s := getStr(br, "status_msg"); s != "" {
			return s
		}
	}
	return firstNonEmpty(getStr(m, "msg"), getStr(m, "message"))
}

// errNeedClient 返回统一的「需要登录客户端」提示。
func errNeedClient(name string) error {
	return fmt.Errorf("未检测到 %s 登录态，请先打开客户端并用手机号+验证码登录一次", name)
}

// saveSimpleCredit 把某产品的积分快照写入 simple_credits.json，供界面展示。
// product 为产品展示名，total/today/plan 为积分数据（可留空）。
func saveSimpleCredit(product, total, today, plan string) {
	if strings.TrimSpace(product) == "" || strings.TrimSpace(total) == "" {
		return
	}
	path := datadir.Path("simple_credits.json")
	all := map[string]map[string]string{}
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &all)
	}
	all[product] = map[string]string{"total": total, "today": today, "plan": plan}
	if data, err := json.MarshalIndent(all, "", "  "); err == nil {
		_ = os.WriteFile(path, data, 0600)
	}
}
