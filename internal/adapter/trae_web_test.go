package adapter

import (
	"strings"
	"testing"
)

func TestTraeWebSite(t *testing.T) {
	a := NewTraeWebAdapter(NewTraeAdapter())
	if a.WebSessionSite() != TraeWebSite {
		t.Fatalf("站点标识应为 %q，实际 %q", TraeWebSite, a.WebSessionSite())
	}
	if a.Name() != TraeProductName {
		t.Fatalf("产品名应保持 %q，实际 %q", TraeProductName, a.Name())
	}
}

func TestTraeWebAuthHeaders(t *testing.T) {
	h := traeWebAuthHeaders("abc.def")
	if got := h["authorization"]; got != "Cloud-IDE-JWT abc.def" {
		t.Fatalf("authorization = %q", got)
	}
	// 网页链路不需要设备号；误带旧设备号会让服务端按桌面端校验而失败。
	if _, ok := h["x-device-id"]; ok {
		t.Fatal("网页链路不应携带 x-device-id")
	}
}

func TestParseTraeCheckLoginBody(t *testing.T) {
	body := []byte(`{"ResponseMetadata":{"WID":"7500000000000000000"},"Result":{"IsLogin":true,"UserID":"123","Region":"CN","AIPayHost":"https://api.trae.cn"}}`)
	got, err := parseTraeCheckLoginBody(body)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if !got.IsLogin || got.UserID != "123" || got.WID == "" || got.AIPayHost == "" {
		t.Fatalf("解析结果不正确: %+v", got)
	}

	if _, err := parseTraeCheckLoginBody([]byte(`{"Result":{"IsLogin":false}}`)); err == nil {
		t.Fatal("未登录时应返回错误")
	} else if !strings.Contains(err.Error(), "未登录") {
		t.Fatalf("错误文案应说明未登录，实际 %v", err)
	}
}

func TestParseTraeUserTokenBody(t *testing.T) {
	token, exp, err := parseTraeUserTokenBody([]byte(`{"Result":{"Token":"jwt-token","ExpiredAt":1893456000000}}`))
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if token != "jwt-token" || exp.IsZero() {
		t.Fatalf("token=%q exp=%v", token, exp)
	}

	// 网页端实测：ExpiredAt 是 RFC3339 字符串，必须能解析（否则登录窗口永远不关）。
	_, exp2, err := parseTraeUserTokenBody([]byte(`{"Result":{"Token":"jwt","ExpiredAt":"2026-11-28T21:50:06.4757857+08:00"}}`))
	if err != nil {
		t.Fatalf("字符串过期时间解析失败: %v", err)
	}
	if exp2.Year() != 2026 || exp2.Month() != 11 {
		t.Fatalf("过期时间解析不正确: %v", exp2)
	}

	if _, _, err := parseTraeUserTokenBody([]byte(`{"Result":{"Token":""}}`)); err == nil {
		t.Fatal("空令牌应返回错误")
	}
}

func TestParseTraeExpiry(t *testing.T) {
	cases := []any{
		"2026-11-28T21:50:06.4757857+08:00",
		"2026-11-28T21:50:06+08:00",
		"2026-11-28 21:50:06",
		float64(1893456000000),
		float64(1893456000),
		int64(1893456000),
	}
	for _, c := range cases {
		if _, ok := parseTraeExpiry(c); !ok {
			t.Fatalf("应能解析: %#v", c)
		}
	}
	for _, bad := range []any{"", nil, float64(0), int64(-1), "not-a-time"} {
		if _, ok := parseTraeExpiry(bad); ok {
			t.Fatalf("不应解析: %#v", bad)
		}
	}
}

func TestTraeWebResolveFallsBackToDesktop(t *testing.T) {
	// 无网页会话时应回退桌面端；这里只验证错误不再是「未知桌面端产品」，
	// 且返回的是 ErrNoCredential 之外的明确信息。
	a := NewTraeWebAdapter(NewTraeAdapter())
	_, err := a.ResolveCred(t.Context())
	if err == nil {
		t.Skip("本机存在可用登录态，跳过回退断言")
	}
	if strings.Contains(err.Error(), "未知桌面端产品") {
		t.Fatalf("回退链路不应报未知桌面端产品: %v", err)
	}
}
