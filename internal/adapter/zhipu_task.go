package adapter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// 智谱任务中心接口（来自客户端 TaskCenterDialog 逆向）：
//
//	GET /chatglm/agent-api/task/center
//	status=0，result.categories[] = {code,name,subtitle,progress,tasks[]}
//	tasks[] = {task_id,title,description,status,daily_quota,reward:{points,expire_at}}
//	status: 1=未开始 2=已点击 3=已完成（Vb 枚举）
//
// 「每日任务」category.code == "daily"，每天 00:00 (UTC+8) 刷新。
const zhipuTaskCenterPath = "/chatglm/agent-api/task/center"

// ZhipuDailyTask 是一个每日任务的完成状态。
type ZhipuDailyTask struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Desc   string `json:"desc,omitempty"`
	Points int    `json:"points"`
	Done   bool   `json:"done"`
}

// ZhipuTaskStatus 是智谱任务中心的快照（只保留每日任务）。
type ZhipuTaskStatus struct {
	Product string           `json:"product"`
	Done    int              `json:"done"`
	Total   int              `json:"total"`
	Pending []ZhipuDailyTask `json:"pending,omitempty"`
	Updated string           `json:"updated,omitempty"`
	Error   string           `json:"error,omitempty"`
}

// FetchZhipuTaskStatus 查询智谱每日任务状态。只读取，不代替用户做任务。
func FetchZhipuTaskStatus(ctx context.Context, auth Auth) (ZhipuTaskStatus, error) {
	out := ZhipuTaskStatus{Product: "智谱清言", Updated: time.Now().Format("2006-01-02 15:04:05")}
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
	_, raw, err := DoRequest(ctx, "GET", z.base+zhipuTaskCenterPath, headers, nil, 2)
	if err != nil {
		return out, err
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return out, fmt.Errorf("任务中心响应解析失败")
	}
	if code := statusCodeOf(Dig(m, "status")); code != 0 {
		msg, _ := Dig(m, "message").(string)
		if msg == "" {
			msg = truncateJSON(raw)
		}
		return out, fmt.Errorf("任务中心查询失败：%s", msg)
	}
	result, _ := Dig(m, "result").(map[string]any)
	for _, cat := range asSlice(result["categories"]) {
		cm, ok := cat.(map[string]any)
		if !ok || stringOf(cm["code"]) != "daily" {
			continue
		}
		for _, item := range asSlice(cm["tasks"]) {
			tm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			out.Total++
			done := numberOf(tm["status"]) >= 3
			if done {
				out.Done++
				continue
			}
			points := 0
			if rw, ok := tm["reward"].(map[string]any); ok {
				points = int(numberOf(rw["points"]))
			}
			out.Pending = append(out.Pending, ZhipuDailyTask{
				ID: stringOf(tm["task_id"]), Title: stringOf(tm["title"]),
				Desc: stringOf(tm["description"]), Points: points,
			})
		}
	}
	return out, nil
}

func asSlice(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return nil
}
