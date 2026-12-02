package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// 智谱「积分明细」接口（来自客户端 ScoreDetailDialog 的逆向）：
//
//	GET /chatglm/member-api/member/score_record?page=<n>&page_size=30&record_type=<consume|get|">
//	status=0，result.list[] = {id,title,score,remark,created_at,expired_at}
//	created_at / expired_at 是 Unix 秒；score 是带符号的字符串（"-1.06"/"500.00"）。
//	result.has_more 决定是否继续翻页；next_send_time 是下次积分到账日。
//
// 鉴权沿用智谱签名头（与签到接口一致），access token 过期时自动续期。
const zhipuScoreRecordPath = "/chatglm/member-api/member/score_record"

// ZhipuScorePage 是一页积分明细及分页信息。
type ZhipuScorePage struct {
	Records      []ZhipuScoreRecord
	HasMore      bool
	NextSendDate string // 下次积分到账日期 yyyy-MM-dd
}

// ZhipuScoreRecord 是智谱的一笔积分流水。
type ZhipuScoreRecord struct {
	ID        string
	Title     string
	Amount    string // "-1.06" / "+500.00"
	Remark    string // "来自 群聊-搜索规划师"
	CreatedAt time.Time
	ExpiredAt time.Time // 零表示不过期（消耗记录通常 expired_at=0）
	Income    bool
}

// FetchZhipuScoreRecords 拉取智谱积分明细（最多 maxPages 页）。
// recordType 取 "" / "consume" / "get"，对应客户端「全部/消耗/获得」。
func FetchZhipuScoreRecords(ctx context.Context, auth Auth, recordType string, maxPages int) (ZhipuScorePage, error) {
	out := ZhipuScorePage{}
	z := NewZhipuAdapter()
	token := strings.TrimPrefix(auth.Token, "Bearer ")
	if token == "" {
		return out, fmt.Errorf("智谱登录态为空")
	}
	deviceID := auth.Extra["device_id"]
	if deviceID == "" {
		deviceID = jwtDeviceID(token)
	}
	if deviceID == "" {
		deviceID = randomHex(16)
	}
	token, headers, err := z.ensureUsableToken(ctx, token, deviceID)
	if err != nil {
		return out, err
	}
	if maxPages < 1 {
		maxPages = 1
	}
	for page := 1; page <= maxPages; page++ {
		q := url.Values{}
		q.Set("page", strconv.Itoa(page))
		q.Set("page_size", "30")
		q.Set("record_type", recordType)
		_, raw, err := DoRequest(ctx, "GET", z.base+zhipuScoreRecordPath+"?"+q.Encode(), headers, nil, 2)
		if err != nil {
			return out, err
		}
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			return out, fmt.Errorf("积分明细响应解析失败")
		}
		if statusCodeOf(Dig(m, "status")) != 0 {
			if zhipuTokenExpiredBody(raw) {
				token, headers, err = z.ensureUsableToken(ctx, token, deviceID)
				if err != nil {
					return out, err
				}
				continue
			}
			msg, _ := Dig(m, "message").(string)
			if msg == "" {
				msg = truncateJSON(raw)
			}
			return out, fmt.Errorf("积分明细查询失败：%s", msg)
		}
		result, _ := Dig(m, "result").(map[string]any)
		if page == 1 {
			out.HasMore = boolOf(result["has_more"])
			if sec := int64(numberOf(result["next_send_time"])); sec > 0 {
				out.NextSendDate = time.Unix(sec, 0).Format("2006-01-02")
			}
		}
		list, _ := result["list"].([]any)
		for _, item := range list {
			rm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			out.Records = append(out.Records, ZhipuScoreRecord{
				ID:        stringOf(rm["id"]),
				Title:     CleanDetailTitle(stringOf(rm["title"])),
				Amount:    zhipuAmount(stringOf(rm["score"])),
				Remark:    stringOf(rm["remark"]),
				CreatedAt: time.Unix(int64(numberOf(rm["created_at"])), 0),
				ExpiredAt: zhipuExpiry(int64(numberOf(rm["expired_at"]))),
				Income:    numberOf(rm["score"]) > 0,
			})
		}
		if !out.HasMore || len(list) == 0 {
			break
		}
	}
	return out, nil
}

// zhipuAmount 把接口字符串 "-1.06" / "500.00" 规范成 "-1.06" / "+500.00"。
func zhipuAmount(s string) string {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return s
	}
	return strconv.FormatFloat(f, 'f', 2, 64)
}

// zhipuExpiry 把 Unix 秒转成时间；0 表示不过期。
func zhipuExpiry(sec int64) time.Time {
	if sec <= 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

func stringOf(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func numberOf(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case json.Number:
		f, _ := x.Float64()
		return f
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}

func boolOf(v any) bool {
	b, _ := v.(bool)
	return b
}
