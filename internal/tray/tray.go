//go:build windows

// Package tray implements the shell of the desktop application: a system-tray
// icon plus the main account window. Together they let the user see which
// account is signed in for every product and trigger a check-in.
package tray

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/getlantern/systray"

	"auto-checkin/adapters"
	"auto-checkin/internal/adapter"
	"auto-checkin/internal/app"
	"auto-checkin/internal/config"
	"auto-checkin/internal/notify"
	"auto-checkin/internal/ui"
)

// Run registers all products and starts the application shell (tray icon +
// account window). It blocks until the user quits from the tray menu.
func Run() {
	adapters.RegisterAll()
	systray.Run(onReady, onExit)
}

// lastResults holds the most recent check-in results, shown in the window.
var lastResults []adapter.Result

// onReady 是系统托盘就绪回调：创建菜单、加载配置并启动定时与首轮签到。
func onReady() {
	systray.SetIcon(makeIcon())
	systray.SetTitle("AI 签到")
	systray.SetTooltip("国内 AI 产品每日自动签到")

	miRun := systray.AddMenuItem("立即签到", "现在执行一次签到")
	miWindow := systray.AddMenuItem("账号窗口", "显示各产品的登录账号")
	miLogin := systray.AddMenuItem("智谱扫码登录", "打开浏览器用微信扫码登录智谱清言")
	systray.AddSeparator()
	miDoctor := systray.AddMenuItem("检查凭据", "检测本机各产品登录态")
	miList := systray.AddMenuItem("产品列表", "查看已支持的产品")
	miLog := systray.AddMenuItem("打开日志", "打开 checkin.log")
	systray.AddSeparator()
	miAbout := systray.AddMenuItem("关于", "关于本工具")
	miQuit := systray.AddMenuItem("退出", "退出程序")

	cfg := app.LoadConfig()

	// Guard so a scheduled run and a manual run never overlap.
	var running int32
	runOnce := func() {
		if !atomic.CompareAndSwapInt32(&running, 0, 1) {
			notifyBalloon("AI 签到", "签到正在进行中，请稍候…")
			return
		}
		go func() {
			defer atomic.StoreInt32(&running, 0)
			results, err := app.RunCheckin(context.Background(), cfg)
			if err != nil {
				ui.Errorf("签到失败: %v", err)
				return
			}
			lastResults = results
			refreshWindow()
			body := app.Summary(results) + "\n" + app.FormatResults(results)
			notifyBalloon("AI 签到完成", clip(body, 240))
		}()
	}

	// Show the account window straight away: this is the app's main view.
	refreshWindow()
	ui.Show(uiItems(), ui.Actions{
		OnCheckin: func(string) { runOnce() },
		OnLogin:   func(product string) { go doProductLogin(product) },
		OnRefresh: func(product string) { go doRefresh(product) },
		OnOpenLog: func() { openLog(cfg.LogPath) },
		OnSelect: func(product string) string {
			detail := detailFor(product)
			// 智谱清言尚未登录时，选中它就直接打开网页登录地址，
			// 用户用微信扫码即可完成登录。
			if product == "智谱清言" && !productLoggedIn(product) {
				go doProductLogin(product)
			}
			return detail
		},
	})
	logStartupState(cfg.LogPath, uiItems())

	// 启动 5 秒后自动跑一轮签到 + 成长中心（界面的按钮只是手动补做）。
	go func() {
		time.Sleep(5 * time.Second)
		runOnce()
	}()

	// Daily scheduler (optional).
	if cfg.ScheduleEnabled {
		go scheduleLoop(cfg, runOnce)
	}

	// Growth-center watch: Buddy travel takes 1-4 hours (random), so scanning
	// every hour lets us claim the gift right after Buddy gets back and send
	// him out again.
	if cfg.GrowthWatchMinutes > 0 {
		go growthWatchLoop(cfg)
	}

	go func() {
		for {
			select {
			case <-miRun.ClickedCh:
				runOnce()
			case <-miWindow.ClickedCh:
				refreshWindow()
				ui.Show(uiItems(), ui.Actions{})
			case <-miLogin.ClickedCh:
				go doProductLogin("智谱清言")
			case <-miDoctor.ClickedCh:
				go func() {
					var b bytes.Buffer
					for _, r := range app.Doctor() {
						b.WriteString("- ")
						b.WriteString(r.Name)
						b.WriteString(": ")
						b.WriteString(r.State)
						b.WriteString("\n")
					}
					ui.MessageBox("本机登录态检测", b.String())
				}()
			case <-miList.ClickedCh:
				go func() {
					txt := "已支持的产品：\n"
					for i, n := range app.ListProducts() {
						txt += fmt.Sprintf("%d. %s\n", i+1, n)
					}
					ui.MessageBox("产品列表", txt)
				}()
			case <-miLog.ClickedCh:
				go openLog(cfg.LogPath)
			case <-miAbout.ClickedCh:
				go ui.MessageBox("关于 AI 签到",
					"国内主流 AI 产品每日自动签到小工具。\n\n"+
						"· 自动读取本机桌面端登录态\n"+
						"  （WorkBuddy/CodeBuddy、Qoder CN、智谱清言）\n"+
						"· 每台机器各自使用自己的账号，不内置任何密钥\n\n"+
						"关闭窗口后程序仍在系统托盘运行，右键托盘图标可签到或退出。")
			case <-miQuit.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()
}

// uiItems converts the product state into the window's item list.
func uiItems() []ui.Item {
	rows := app.ProductItems()
	items := make([]ui.Item, 0, len(rows))
	for _, r := range rows {
		items = append(items, ui.Item{
			Name:        r.Product,
			Detail:      r.Detail(),
			ActionLabel: r.ActionLabel,
		})
	}
	return items
}

// detailFor returns the detail text of one product (including the last result).
func detailFor(product string) string {
	for _, r := range app.ProductItems() {
		if r.Product != product {
			continue
		}
		for _, res := range lastResults {
			if res.Product == product {
				r.LastResult = fmt.Sprintf("%s%s %s", res.Status, pointsSuffix(res), res.Message)
			}
		}
		return r.Detail()
	}
	return ""
}

// pointsSuffix 把签到结果中的积分格式化为日志后缀。
func pointsSuffix(r adapter.Result) string {
	if r.Points > 0 {
		return fmt.Sprintf(" +%d", r.Points)
	}
	return ""
}

// refreshWindow rebuilds the window content from the current state.
func refreshWindow() {
	ui.Update(uiItems())
}

// productLoggedIn reports whether a product currently has a usable login.
func productLoggedIn(product string) bool {
	for _, r := range app.ProductItems() {
		if r.Product == product {
			return r.State == "已登录"
		}
	}
	return false
}

// doRefresh re-reads the local login state of a product.
func doRefresh(product string) {
	refreshWindow()
	notifyBalloon("AI 签到", product+" 登录态已刷新")
}

// doProductLogin performs the login flow of a product.
//
// For 智谱清言 the desktop client's session is read directly (the client is
// closed and relaunched because it keeps its cookie store locked); if that is
// not possible the browser is opened at the ChatGLM login page so the user can
// scan the QR code.
func doProductLogin(product string) {
	if product != "智谱清言" {
		refreshWindow()
		return
	}
	// 1) desktop client session
	token, acct, err := adapter.ZhipuDesktopSessionInfo(true)
	if err == nil && token != "" {
		refreshWindow()
		notifyBalloon("AI 签到", "已读取智谱清言桌面端登录态："+acct.Summary())
		return
	}
	// 2) fall back to the web QR-code login
	ui.MessageBox("AI 签到",
		"即将打开浏览器，请在弹出的页面中用微信扫码登录智谱清言。\n"+
			"登录成功后会话会自动保存，并自动获取账号信息。\n\n"+
			"提示：首次在新浏览器环境中打开可能需要先完成一次滑块验证，\n"+
			"该验证只针对浏览器环境，与本工具无关。", false)
	tok, info, lerr := adapter.LoginZhipu(context.Background())
	if lerr != nil {
		ui.Errorf("扫码登录失败: %v", lerr)
		return
	}
	refreshWindow()
	msg := "智谱清言登录成功"
	if info != nil && info.Nickname != "" {
		msg += "：" + info.Nickname
	} else if tok != "" {
		msg += "，账号信息已更新"
	}
	notifyBalloon("AI 签到", msg)
}

// onExit 是托盘退出回调，记录退出日志。
func onExit() {
	log.Println("tray exit")
}

// logStartupState records the account view at startup so the log always
// documents which account the tool was operating with.
func logStartupState(logPath string, items []ui.Item) {
	l, err := notify.New(logPath)
	if err != nil {
		return
	}
	defer l.Close()
	var b strings.Builder
	for _, it := range items {
		b.WriteString(it.Detail)
		b.WriteString("\n")
	}
	l.Note("程序启动，当前登录账号：\n%s", b.String())
}

// scheduleLoop runs check-in once per day at the configured local time.
func scheduleLoop(cfg *config.Config, run func()) {
	for {
		next := nextRunTime(cfg.ScheduleHour, cfg.ScheduleMinute)
		wait := time.Until(next)
		if wait <= 0 {
			wait = time.Hour
		}
		time.Sleep(wait)
		run()
	}
}

// growthWatchLoop scans the growth center every N minutes: when Buddy comes
// back from his trip the gift is claimed and he is sent out again.
func growthWatchLoop(cfg *config.Config) {
	period := time.Duration(cfg.GrowthWatchMinutes) * time.Minute
	if period <= 0 {
		return
	}
	for {
		var wait time.Duration
		if period >= time.Hour {
			// 每小时：对齐整点，和旅行时长（1~4 小时随机）对得上。
			now := time.Now()
			wait = now.Truncate(time.Hour).Add(time.Hour).Sub(now)
			if wait <= 0 {
				wait = time.Hour
			}
		} else {
			wait = period
		}
		time.Sleep(wait)
		state, err := app.RunGrowth(context.Background())
		if err == nil && state != nil {
			refreshWindow()
			if strings.Contains(state.Report, "领旅行礼物") {
				notifyBalloon("AI 签到", "Buddy 旅行回来了，已领取旅行礼物并继续出发")
			}
		}
	}
}

// nextRunTime 计算下一次每日定时签到时间，已过则顺延到明天。
func nextRunTime(hour, minute int) time.Time {
	now := time.Now()
	target := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if !target.After(now) {
		target = target.Add(24 * time.Hour)
	}
	return target
}

// openLog opens the log file with the system default viewer.
func openLog(logPath string) {
	abs, err := filepath.Abs(logPath)
	if err != nil {
		abs = logPath
	}
	cmd := exec.Command("cmd", "/c", "start", "", abs)
	_ = cmd.Run()
}

// makeIcon draws a simple blue square with a white check mark, encodes it as
// PNG, and wraps it in an ICO container so Windows LoadImage can load it
// (systray writes the bytes to a temp file and loads it via LR_LOADFROMFILE,
// which requires a real .ico; Windows ICO supports an embedded PNG payload).
func makeIcon() []byte {
	const s = 64
	img := image.NewRGBA(image.Rect(0, 0, s, s))
	// background gradient
	for y := 0; y < s; y++ {
		for x := 0; x < s; x++ {
			img.Set(x, y, color.RGBA{
				R: uint8(40 + x*2),
				G: uint8(110 + y),
				B: 240, A: 255,
			})
		}
	}
	// white check mark (thick L-shape)
	white := color.RGBA{255, 255, 255, 255}
	drawLine(img, 18, 34, 28, 46, white) // short leg
	drawLine(img, 28, 46, 48, 22, white) // long leg

	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, img)
	pngBytes := pngBuf.Bytes()

	// ICONDIR (6) + ICONDIRENTRY (16) + PNG payload.
	const (
		iconDirSize   = 6
		iconEntrySize = 16
	)
	ico := make([]byte, iconDirSize+iconEntrySize+len(pngBytes))
	// ICONDIR: reserved(0), type(1=icon), count(1)
	ico[2] = 1
	ico[4] = 1
	// ICONDIRENTRY
	e := iconDirSize
	ico[e+0] = byte(s) // bWidth
	ico[e+1] = byte(s) // bHeight
	ico[e+3] = 0       // bReserved
	ico[e+4] = 1       // wPlanes (little-endian: low byte)
	ico[e+6] = 32      // wBitCount
	binary.LittleEndian.PutUint32(ico[e+8:], uint32(len(pngBytes)))
	binary.LittleEndian.PutUint32(ico[e+12:], uint32(iconDirSize+iconEntrySize))
	copy(ico[iconDirSize+iconEntrySize:], pngBytes)
	return ico
}

// drawLine 用 Bresenham 算法在图标上绘制加粗线段。
func drawLine(img *image.RGBA, x0, y0, x1, y1 int, c color.Color) {
	dx := abs(x1 - x0)
	dy := abs(y1 - y0)
	sx, sy := 1, 1
	if x0 > x1 {
		sx = -1
	}
	if y0 > y1 {
		sy = -1
	}
	err := dx - dy
	for {
		for ox := -1; ox <= 1; ox++ {
			for oy := -1; oy <= 1; oy++ {
				img.Set(x0+ox, y0+oy, c)
			}
		}
		if x0 == x1 && y0 == y1 {
			break
		}
		e2 := 2 * err
		if e2 > -dy {
			err -= dy
			x0 += sx
		}
		if e2 < dx {
			err += dx
			y0 += sy
		}
	}
}

// abs 返回整数的绝对值。
func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// clip truncates a multi-line string to at most maxLen characters.
func clip(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "…"
}
