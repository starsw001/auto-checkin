package adapter

import (
	"testing"
	"time"
)

func TestCleanDetailTitle(t *testing.T) {
	in := "<image_local_path>C:\\x.png</image_local_path> 再给每个平台加上积分有效期\n下一行"
	got := CleanDetailTitle(in)
	if got != "[图片] 再给每个平台加上积分有效期 下一行" {
		t.Fatalf("CleanDetailTitle = %q", got)
	}
	if s := CleanDetailTitle("你好"); s != "你好" {
		t.Fatalf("short title changed: %q", s)
	}
}

func TestRaccoonEarliestExpiry(t *testing.T) {
	now := time.Date(2026, 11, 25, 9, 0, 0, 0, time.FixedZone("CST", 8*3600))
	data := map[string]any{
		"items": []any{
			map[string]any{"points": float64(300), "expire_at": "2026-12-02T23:59:59+08:00"},
			map[string]any{"points": float64(300), "expire_at": "2026-11-30T23:59:59+08:00"},
			map[string]any{"points": float64(-17), "expire_at": "2026-12-20T23:59:59+08:00"},
			map[string]any{"points": float64(300), "expire_at": "2026-11-20T23:59:59+08:00"},
		},
	}
	got := raccoonEarliestExpiry(data, now)
	want := "2026-11-30 23:59"
	if got != want {
		t.Fatalf("raccoonEarliestExpiry = %q, want %q", got, want)
	}
}
