// Package cdp drives a Chromium browser through the Chrome DevTools Protocol.
//
// Why not read the Cookies SQLite file directly?
//
//  1. Chromium holds "Network\Cookies" with a persistent EXCLUSIVE lock while
//     the browser runs, so the file cannot be copied (Copy-Item, esentutl and
//     raw file reads all fail with a sharing violation).
//  2. Since Chrome 127 the cookie values are encrypted with an "app bound" key
//     that only the browser itself can unwrap; a standalone process would
//     need administrator rights AND its binary placed inside Chrome's install
//     directory.
//
// Letting the browser hand us its own decrypted cookies over CDP solves both
// problems, needs no elevation, and doubles as the "scan QR code to log in"
// flow: we open the real login page in a dedicated profile, the user scans
// with WeChat, and we then read the resulting session cookie.
package cdp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// Cookie is a browser cookie as returned by Storage.getCookies.
type Cookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Expires  float64 `json:"expires"`
	HTTPOnly bool    `json:"httpOnly"`
	Secure   bool    `json:"secure"`
	Session  bool    `json:"session"`
}

// Instance is a running browser instance exposed over CDP.
type Instance struct {
	cmd        *exec.Cmd
	ProfileDir string
	port       int
	wsURL      string
}

// browserCandidates lists the Chromium browsers we know how to drive.
func browserCandidates() []string {
	var out []string
	switch runtime.GOOS {
	case "windows":
		programFiles := []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)")}
		for _, pf := range programFiles {
			if pf == "" {
				continue
			}
			out = append(out,
				filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(pf, "Microsoft", "Edge", "Application", "msedge.exe"),
			)
		}
		local := os.Getenv("LOCALAPPDATA")
		if local != "" {
			out = append(out,
				filepath.Join(local, "Google", "Chrome", "Application", "chrome.exe"),
				filepath.Join(local, "Microsoft", "Edge", "Application", "msedge.exe"),
			)
		}
	case "darwin":
		out = append(out,
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		)
	default:
		out = append(out,
			"/usr/bin/google-chrome", "/usr/bin/google-chrome-stable",
			"/usr/bin/microsoft-edge", "/usr/bin/chromium", "/usr/bin/chromium-browser",
		)
	}
	return out
}

// FindBrowser locates an installed Chromium browser.
func FindBrowser() (string, error) {
	for _, c := range browserCandidates() {
		if fi, err := os.Stat(c); err == nil && !fi.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("未找到 Chrome / Edge 可执行文件")
}

// Launch starts a browser with remote debugging enabled on a dedicated
// profile directory and opens the given URL.
//
// A dedicated profile is mandatory: Chrome 136+ ignores --remote-debugging-port
// when the default user data directory is used. Using our own profile also
// means we never disturb the user's normal browser session.
func Launch(profileDir, url string) (*Instance, error) {
	exe, err := FindBrowser()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(profileDir, 0755); err != nil {
		return nil, err
	}
	// Remove a stale port file so we never read a previous run's port.
	_ = os.Remove(filepath.Join(profileDir, "DevToolsActivePort"))

	args := []string{
		"--remote-debugging-port=0",
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-features=Translate,MediaRouter",
	}
	if url != "" {
		args = append(args, url)
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdout = nil
	// Keep the browser's stderr: it reports profile problems (e.g. a profile
	// reset because Secure Preferences did not match) that are otherwise silent.
	if f, err := os.Create(filepath.Join(profileDir, "chrome-stderr.log")); err == nil {
		cmd.Stderr = f
		defer f.Close()
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动浏览器失败: %w", err)
	}
	return &Instance{cmd: cmd, ProfileDir: profileDir}, nil
}

// portFile returns the path of the DevToolsActivePort file.
func (i *Instance) portFile() string {
	return filepath.Join(i.ProfileDir, "DevToolsActivePort")
}

// WaitReady blocks until the DevTools endpoint answers, then caches the
// browser's WebSocket URL.
func (i *Instance) WaitReady(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(i.portFile()); err == nil {
			lines := strings.Split(strings.TrimSpace(string(data)), "\n")
			if len(lines) >= 1 {
				var port int
				if _, err := fmt.Sscanf(strings.TrimSpace(lines[0]), "%d", &port); err == nil && port > 0 {
					i.port = port
					if ws, err := i.fetchWSURL(); err == nil && ws != "" {
						i.wsURL = ws
						return nil
					}
				}
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("等待浏览器调试端口超时")
}

// fetchWSURL asks the DevTools HTTP endpoint for the browser WebSocket URL.
func (i *Instance) fetchWSURL() (string, error) {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", i.port))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var v struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		return "", err
	}
	return v.WebSocketDebuggerURL, nil
}

// Cookies asks the browser for all cookies (the browser decrypts them for us).
func (i *Instance) Cookies() ([]Cookie, error) {
	if i.wsURL == "" {
		return nil, fmt.Errorf("浏览器尚未就绪")
	}
	conn, _, err := websocket.DefaultDialer.Dial(i.wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("连接 DevTools 失败: %w", err)
	}
	defer conn.Close()

	req := map[string]any{"id": 1, "method": "Storage.getCookies", "params": map[string]any{}}
	if err := conn.WriteJSON(req); err != nil {
		return nil, err
	}
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	for {
		var msg struct {
			ID     int `json:"id"`
			Result struct {
				Cookies []Cookie `json:"cookies"`
			} `json:"result"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := conn.ReadJSON(&msg); err != nil {
			return nil, fmt.Errorf("读取 cookie 失败: %w", err)
		}
		if msg.ID != 1 {
			continue
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("DevTools 错误: %s", msg.Error.Message)
		}
		return msg.Result.Cookies, nil
	}
}

// FindCookie returns the first cookie matching name whose domain contains the
// given domain fragment.
func FindCookie(cookies []Cookie, domain, name string) (Cookie, bool) {
	for _, c := range cookies {
		if c.Name == name && strings.Contains(c.Domain, domain) {
			return c, true
		}
	}
	return Cookie{}, false
}

// PageTargets lists the open page targets of the browser instance.
func (i *Instance) PageTargets() ([]PageTarget, error) {
	if i.port == 0 {
		return nil, fmt.Errorf("浏览器尚未就绪")
	}
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/json/list", i.port))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var list []PageTarget
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, err
	}
	return list, nil
}

// PageTarget describes an open browser tab.
type PageTarget struct {
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// EvaluateOnPage runs a JavaScript expression in the first open page whose
// URL contains urlPart and returns the result as a string. It is used to
// verify that the login page really shows a QR code.
func (i *Instance) EvaluateOnPage(urlPart, expression string) (string, error) {
	targets, err := i.PageTargets()
	if err != nil {
		return "", err
	}
	var wsURL string
	for _, t := range targets {
		if t.Type == "page" && t.WebSocketDebuggerURL != "" &&
			(urlPart == "" || strings.Contains(t.URL, urlPart)) {
			wsURL = t.WebSocketDebuggerURL
			break
		}
	}
	if wsURL == "" {
		return "", fmt.Errorf("未找到匹配的页面 (urlPart=%q)", urlPart)
	}
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		return "", fmt.Errorf("连接页面失败: %w", err)
	}
	defer conn.Close()

	if err := conn.WriteJSON(map[string]any{
		"id": 1, "method": "Runtime.evaluate",
		"params": map[string]any{
			"expression":    expression,
			"returnByValue": true,
			"awaitPromise":  true,
		},
	}); err != nil {
		return "", err
	}
	_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
	for {
		var msg struct {
			ID     int `json:"id"`
			Result struct {
				Result struct {
					Value any `json:"value"`
				} `json:"result"`
				ExceptionDetails *struct {
					Text string `json:"text"`
				} `json:"exceptionDetails"`
			} `json:"result"`
		}
		if err := conn.ReadJSON(&msg); err != nil {
			return "", err
		}
		if msg.ID != 1 {
			continue
		}
		if msg.Result.ExceptionDetails != nil {
			return "", fmt.Errorf("JS 执行出错: %s", msg.Result.ExceptionDetails.Text)
		}
		if v, ok := msg.Result.Result.Value.(string); ok {
			return v, nil
		}
		return fmt.Sprintf("%v", msg.Result.Result.Value), nil
	}
}

// Close terminates the browser process started by Launch.
func (i *Instance) Close() {
	if i.cmd == nil || i.cmd.Process == nil {
		return
	}
	_ = i.cmd.Process.Kill()
	_, _ = i.cmd.Process.Wait()
}

// WaitForCookie polls the browser for a cookie matching domain/name until it
// appears or the timeout expires. This is how the QR-code login flow works:
// the user scans in the visible browser window and we pick up the session.
func (i *Instance) WaitForCookie(domain, name string, timeout time.Duration) (Cookie, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		cookies, err := i.Cookies()
		if err != nil {
			lastErr = err
			time.Sleep(2 * time.Second)
			continue
		}
		if c, ok := FindCookie(cookies, domain, name); ok && c.Value != "" {
			return c, nil
		}
		time.Sleep(2 * time.Second)
	}
	if lastErr != nil {
		return Cookie{}, fmt.Errorf("等待 cookie %s 超时（%v）", name, lastErr)
	}
	return Cookie{}, fmt.Errorf("等待 cookie %s 超时", name)
}
