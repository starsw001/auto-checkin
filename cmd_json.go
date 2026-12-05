package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"auto-checkin/adapters"
	"auto-checkin/internal/adapter"
	"auto-checkin/internal/app"
	"auto-checkin/internal/credential"
)

// printJSON writes a value as a single JSON line on stdout. The Electron
// shell parses this output, so it must stay machine readable.
func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		fmt.Fprintln(os.Stderr, "json encode error:", err)
		os.Exit(1)
	}
}

// doJSON prints the state of every product as JSON.
func doJSON() {
	printJSON(map[string]any{
		"products": app.ProductsJSON(),
		"now":      app.Now(),
	})
}

// doExpiryJSON prints each product's points validity and countdown as JSON.
func doExpiryJSON() {
	printJSON(map[string]any{
		"products": app.ExpiryJSON(),
		"now":      app.Now(),
	})
}

// doCreditDetailsJSON refreshes and prints the unified credit-details module.
func doCreditDetailsJSON() {
	ctx := context.Background()
	app.RefreshCreditDetails(ctx)
	printJSON(map[string]any{
		"products": app.CreditDetailsJSON(),
		"now":      app.Now(),
	})
}

// doCheckinJSON runs a check-in pass and prints the results as JSON.
// doTaskCenterJSON 返回智谱每日任务状态（只读，提醒用户手动完成）。
func doTaskCenterJSON() {
	ctx := context.Background()
	adapters.RegisterAll()
	prov := &credential.MultiProvider{CookieDir: "cookies"}
	status := adapter.ZhipuTaskStatus{Product: "智谱清言"}
	for _, a := range adapter.All() {
		if a.Name() != "智谱清言" {
			continue
		}
		auth, err := prov.Resolve(ctx, a)
		if err != nil || auth.Token == "" {
			status.Error = "未找到智谱登录态，请在智谱清言客户端登录"
			break
		}
		s, err := adapter.FetchZhipuTaskStatus(ctx, auth)
		if err != nil {
			status.Error = err.Error()
		} else {
			status = s
		}
		break
	}
	printJSON(status)
}

func doCheckinJSON() {
	cfg := app.LoadConfig()
	results, err := app.CheckinJSON(context.Background(), cfg)
	if err != nil {
		printJSON(map[string]any{"error": err.Error(), "results": results})
		os.Exit(1)
	}
	printJSON(map[string]any{"results": results})
}

// doCheckinOneJSON 只签到一个产品：checkin-one-json <产品名>。
// 登录成功后由桌面端立即调用，避免用户等下一次定时任务。
func doCheckinOneJSON(product string, quiet bool) {
	if strings.TrimSpace(product) == "" {
		printJSON(map[string]any{"error": "缺少产品名"})
		os.Exit(1)
	}
	cfg := app.LoadConfig()
	res, err := app.RunCheckinOneOpts(context.Background(), cfg, product, !quiet)
	if err != nil {
		printJSON(map[string]any{"error": err.Error(), "result": res})
		os.Exit(1)
	}
	printJSON(map[string]any{"result": res})
}

// doLoginJSON performs the login flow of a product and prints the result.
func doLoginJSON(product string) {
	switch product {
	case "智谱清言":
		source, info, err := adapter.LoginZhipuSmart(context.Background())
		if err != nil {
			printJSON(map[string]any{"error": err.Error()})
			os.Exit(1)
		}
		out := map[string]any{"source": source}
		if info != nil {
			out["nickname"] = info.Nickname
			out["avatar"] = info.Avatar
			out["uid"] = info.UID
			out["balance"] = info.Balance
		}
		printJSON(out)
	default:
		printJSON(map[string]any{"error": "不支持的登录方式: " + product})
		os.Exit(1)
	}
}

// doMeooWebSaveCookie 从 stdin 读取 Electron 登录得到的秒悟 web 会话，
// 验证用户信息并触发一次每日登录积分发放，然后落盘。
// 输入 JSON：{"cookie":"...", "cookiesByDomain":{"meoo.com":"..."}}。
func doMeooWebSaveCookie() {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		printJSON(map[string]any{"ok": false, "error": err.Error()})
		os.Exit(1)
	}
	var sess adapter.MeooWebSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		printJSON(map[string]any{"ok": false, "error": "无效会话数据: " + err.Error()})
		os.Exit(1)
	}
	if strings.TrimSpace(sess.Cookie) == "" {
		printJSON(map[string]any{"ok": false, "error": "cookie 为空"})
		os.Exit(1)
	}
	ctx := context.Background()
	// 先验证 cookie 确实能读到用户，避免把失效会话当成登录成功。
	user, err := adapter.QueryMeooUser(ctx, sess.Cookie)
	if err != nil {
		printJSON(map[string]any{"ok": false, "error": err.Error()})
		os.Exit(1)
	}
	if err := adapter.SaveMeooWebSession(sess); err != nil {
		printJSON(map[string]any{"ok": false, "error": "保存登录态失败: " + err.Error()})
		os.Exit(1)
	}

	out := map[string]any{"ok": true, "user": user}
	// 首次登录会发放当天积分；接口失败不影响「登录成功」这个事实。
	grant, gerr := adapter.QueryMeooEntitlement(ctx, sess.Cookie)
	if gerr != nil {
		out["warning"] = gerr.Error()
	} else {
		_ = adapter.SaveMeooCreditState(meooCreditStateFromGrant(grant))
		out["granted"] = grant.Granted
		out["amount"] = grant.Amount
		out["credits"] = map[string]any{"total": grant.Balance, "plan": grant.Plan}
		app.RefreshCredits(ctx)
	}
	printJSON(out)
}

// meooCreditStateFromGrant 把接口返回转成可落盘的积分快照。
func meooCreditStateFromGrant(g adapter.MeooGrant) adapter.MeooCreditState {
	return g.CreditState()
}

// doQoderWebSaveCookie 从 stdin 读取 Electron 登录得到的 web 会话并保存。
// 输入 JSON：{"cookie":"...", "csrf":"..."}。
func doQoderWebSaveCookie() {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		printJSON(map[string]any{"ok": false, "error": err.Error()})
		os.Exit(1)
	}
	var sess adapter.QoderWebSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		printJSON(map[string]any{"ok": false, "error": "无效会话数据: " + err.Error()})
		os.Exit(1)
	}
	if err := adapter.SaveQoderWebSession(sess); err != nil {
		printJSON(map[string]any{"ok": false, "error": err.Error()})
		os.Exit(1)
	}
	// 保存后立即验证一次积分接口，并缓存账户信息，让界面能马上显示结果。
	ctx := context.Background()
	credits, cerr := adapter.QueryQoderWebCredits(ctx)
	user, uerr := adapter.QueryQoderWebUser(ctx)
	out := map[string]any{"ok": true}
	var warnings []string
	if cerr != nil {
		warnings = append(warnings, cerr.Error())
	} else {
		out["credits"] = credits
	}
	if uerr != nil {
		warnings = append(warnings, "账户信息读取失败："+uerr.Error())
	} else if serr := adapter.SaveQoderWebUser(user); serr != nil {
		warnings = append(warnings, "账户信息保存失败："+serr.Error())
	} else {
		out["user"] = user
	}
	// 同步刷新积分缓存，即使本次校验失败也不影响其它平台。
	app.RefreshCredits(ctx)
	if len(warnings) > 0 {
		out["warning"] = strings.Join(warnings, "；")
	}
	printJSON(out)
}

// doQoderWebCredits 查询 Qoder web 积分（验证/调试用）。
func doQoderWebCredits() {
	credits, err := adapter.QueryQoderWebCredits(context.Background())
	if err != nil {
		printJSON(map[string]any{"error": err.Error()})
		os.Exit(1)
	}
	printJSON(map[string]any{"credits": credits})
}

// doOpenLog opens the log file with the system default viewer.
func doOpenLog() {
	cfg := app.LoadConfig()
	if err := openInShell(cfg.LogPath); err != nil {
		printJSON(map[string]any{"error": err.Error()})
		os.Exit(1)
	}
	printJSON(map[string]any{"ok": true, "log": cfg.LogPath})
}

// doHistoryBackfill 从日志文件回填最近 7 天的签到记录到界面缓存。
//
// 用途：新装 / 换机 / 界面缓存被清掉后，不用等每天签到慢慢攒，
// 直接把日志里的历史灌进 checkin_history.json，打开界面就能看到。
// 幂等：重复执行不会让积分翻倍（同一天按日志重新聚合后覆盖）。
func doHistoryBackfill() {
	cfg := app.LoadConfig()
	res, err := app.BackfillHistoryFromLog(cfg.LogPath)
	if err != nil {
		printJSON(map[string]any{"ok": false, "error": err.Error(), "log": cfg.LogPath})
		os.Exit(1)
	}
	printJSON(map[string]any{
		"ok":       true,
		"log":      cfg.LogPath,
		"entries":  res.Entries,
		"products": res.Products,
		"days":     res.Days,
	})
}

// doGrowthJSON runs one pass of the WorkBuddy growth center and prints the result.
func doGrowthJSON() {
	state, err := app.RunGrowth(context.Background())
	// 成长中心（旅行礼物等）会改变积分，刷新缓存供账户卡片展示。
	app.RefreshCredits(context.Background())
	if err != nil {
		printJSON(map[string]any{"error": err.Error(), "growth": state})
		os.Exit(1)
	}
	printJSON(map[string]any{"growth": state})
}

// doCheckinSlotJSON 供 Electron 定时时段调用：
// 晚上时段若今天已在定时时段签到成功则跳过，避免重复领取；
// 结果里带 skipped 标记，界面据此展示「今日已签到，跳过」。
// 用法：checkin-cli.exe checkin-slot-json <morning|evening>
func doCheckinSlotJSON(slot string) {
	if slot != app.SlotMorning && slot != app.SlotEvening {
		slot = app.SlotMorning
	}
	cfg := app.LoadConfig()
	if app.ShouldSkipSlot(slot) {
		printJSON(map[string]any{
			"skipped": true,
			"slot":    slot,
			"results": []any{},
			"summary": app.SlotSummary(slot, nil, true),
		})
		return
	}
	results, err := app.CheckinJSON(context.Background(), cfg)
	if err != nil {
		printJSON(map[string]any{"error": err.Error(), "results": results})
		os.Exit(1)
	}
	if app.CheckinHadSuccess(results) {
		app.MarkDailySlot(slot)
	}
	printJSON(map[string]any{
		"skipped": false,
		"slot":    slot,
		"results": results,
		"summary": app.SlotSummary(slot, results, false),
	})
}

// doWebSessionSave 保存通用 web 登录会话（B 类平台共用）。
// 输入：{"site":"qwenwork","cookie":"...","cookiesByDomain":{...}}。
func doWebSessionSave() {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		printJSON(map[string]any{"ok": false, "error": err.Error()})
		os.Exit(1)
	}
	var sess adapter.WebSession
	if err := json.Unmarshal(raw, &sess); err != nil {
		printJSON(map[string]any{"ok": false, "error": "无效会话数据: " + err.Error()})
		os.Exit(1)
	}
	if strings.TrimSpace(sess.Site) == "" ||
		(strings.TrimSpace(sess.Cookie) == "" && len(sess.LocalStorage) == 0) {
		printJSON(map[string]any{"ok": false, "error": "site 为空，且 cookie 与 localStorage 均为空"})
		os.Exit(1)
	}
	// 若该站点支持会话校验，先真正验一次再落盘。
	//
	// 必要性：登录页一加载就会写入一堆跟踪 cookie，只按「cookie 非空」保存，
	// 会把「用户还没输手机号」的会话当成登录成功——界面上显示已登录，
	// 签到还会因为 401 不触发网络错误而假报成功。
	//
	// 验证不通过时返回 needLogin（不是错误、退出码 0），前端据此让登录窗口
	// 继续等待，而不是关窗。
	// 优先校验「待保存的会话对象」：MiniMax 的登录态在 localStorage，落盘前
	// 磁盘还没有会话文件，若走旧的从磁盘读取的校验会永远失败，会话保存不下来。
	if fv := adapter.FindFullSessionValidator(sess.Site); fv != nil {
		if verr := fv.ValidateWebSession(context.Background(), sess); verr != nil {
			printJSON(map[string]any{"ok": false, "needLogin": true, "error": verr.Error()})
			return
		}
	} else if v := adapter.FindSessionValidator(sess.Site); v != nil {
		if verr := v.ValidateSession(context.Background(), sess.Cookie); verr != nil {
			printJSON(map[string]any{"ok": false, "needLogin": true, "error": verr.Error()})
			return
		}
	}
	if err := adapter.SaveWebSession(sess); err != nil {
		printJSON(map[string]any{"ok": false, "error": err.Error()})
		os.Exit(1)
	}
	// 保存后刷新积分缓存（各平台 adapter 若已注册会读取这份会话）。
	app.RefreshCredits(context.Background())
	printJSON(map[string]any{"ok": true, "site": sess.Site})
}

// doSessionHealthJSON 巡检所有支持校验的 web 会话是否仍有效。
// 主进程每小时调用一次，用于在会话失效时提前提醒用户重新登录。
func doSessionHealthJSON() {
	rows := adapter.CheckAllWebSessions(context.Background())
	printJSON(map[string]any{"sessions": rows})
}

// doConfigJSON prints the effective configuration (no secrets involved).
func doConfigJSON() {
	cfg := app.LoadConfig()
	printJSON(map[string]any{
		"scheduleEnabled":        cfg.ScheduleEnabled,
		"scheduleHour":           cfg.ScheduleHour,
		"scheduleMinute":         cfg.ScheduleMinute,
		"scheduleEveningEnabled": cfg.ScheduleEveningEnabled,
		"scheduleEveningHour":    cfg.ScheduleEveningHour,
		"scheduleEveningMinute":  cfg.ScheduleEveningMinute,
		"logPath":                cfg.LogPath,
		"budgetSeconds":          cfg.BudgetSeconds,
		"growthWatchMinutes":     cfg.GrowthWatchMinutes,
		"version":                version,
	})
}

// version is the build version reported to the UI.
const version = "1.0.0"

// openInShell opens a file with the operating system's default viewer.
func openInShell(path string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", path)
	case "darwin":
		cmd = exec.Command("open", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	return cmd.Start()
}
