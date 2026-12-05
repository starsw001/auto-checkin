package main

import (
	"context"
	"fmt"
	"os"

	"auto-checkin/adapters"
	"auto-checkin/internal/app"
	"auto-checkin/internal/tray"
	"auto-checkin/internal/ui"
)

// main 是程序入口，解析命令行子命令并分发到对应的 JSON/CLI 流程。
func main() {
	cmd := ""
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}

	// A GUI build has no console of its own; when the user runs it from a
	// terminal we re-attach to the parent console so the CLI sub-commands
	// still print their output.
	setupConsole(cmd != "")

	// A panic in a windowed application would otherwise terminate the process
	// silently (the user would see the app simply not start).
	defer func() {
		if r := recover(); r != nil {
			msg := fmt.Sprintf("程序遇到未处理的错误：\n\n%v", r)
			ui.MessageBox("AI 签到", msg, true)
			fmt.Fprintln(os.Stderr, msg)
			os.Exit(1)
		}
	}()

	adapters.RegisterAll()

	switch cmd {
	case "run", "auto":
		doRun()
	case "doctor":
		doDoctor()
	case "list":
		doList()
	case "account", "accounts":
		doAccount()
	case "json":
		doJSON()
	case "checkin-json":
		doCheckinJSON()
	case "checkin-one-json":
		product := ""
		if len(os.Args) > 2 {
			product = os.Args[2]
		}
		quiet := len(os.Args) > 3 && os.Args[3] == "quiet"
		doCheckinOneJSON(product, quiet)
	case "checkin-slot-json":
		slot := ""
		if len(os.Args) > 2 {
			slot = os.Args[2]
		}
		doCheckinSlotJSON(slot)
	case "growth-json":
		doGrowthJSON()
	case "login-json":
		product := ""
		if len(os.Args) > 2 {
			product = os.Args[2]
		}
		doLoginJSON(product)
	case "open-log":
		doOpenLog()
	case "history-backfill":
		doHistoryBackfill()
	case "qoder-web-save-cookie":
		doQoderWebSaveCookie()
	case "qoder-web-credits":
		doQoderWebCredits()
	case "meoo-web-save-cookie":
		doMeooWebSaveCookie()
	case "web-session-save":
		doWebSessionSave()
	case "config-json":
		doConfigJSON()
	case "session-health-json":
		doSessionHealthJSON()
	case "expiry-json":
		doExpiryJSON()
	case "credit-details-json":
		doCreditDetailsJSON()
	case "task-center-json":
		doTaskCenterJSON()
	case "tray", "gui":
		tray.Run()
	default:
		// 默认启动桌面小程序：账号窗口 + 系统托盘，无控制台黑窗口。
		tray.Run()
	}
}

// doRun performs a single headless check-in pass and prints the results.
func doRun() {
	cfg := app.LoadConfig()
	results, err := app.RunCheckin(context.Background(), cfg)
	if err != nil {
		fmt.Println("签到失败:", err)
		os.Exit(1)
	}
	fmt.Println(app.Summary(results))
	fmt.Println(app.FormatResults(results))
}

// doDoctor probes local credentials without any network calls.
func doDoctor() {
	fmt.Println("doctor: 检查凭据与运行时能力（不联网、不解密敏感内容）")
	for _, r := range app.Doctor() {
		fmt.Printf("- %s: %s\n", r.Name, r.State)
	}
}

// doList prints the registered products.
func doList() {
	for _, name := range app.ListProducts() {
		fmt.Printf("- %s\n", name)
	}
}

// doAccount prints which account is signed in for each product.
func doAccount() {
	fmt.Print(app.AccountText())
}
