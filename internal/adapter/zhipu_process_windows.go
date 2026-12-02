//go:build windows

package adapter

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// zhipuDesktopInstallDirs returns the known installation directories of the
// 智谱清言 desktop client.
func zhipuDesktopInstallDirs() []string {
	dirs := []string{
		`D:\Program Files\chatglm`,
		`D:\Program Files\智谱清言`,
	}
	for _, base := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LOCALAPPDATA")} {
		if base == "" {
			continue
		}
		if strings.Contains(base, "LOCALAPPDATA") {
			dirs = append(dirs, filepath.Join(base, "Programs", "chatglm"))
			continue
		}
		dirs = append(dirs, filepath.Join(base, "chatglm"), filepath.Join(base, "智谱清言"))
	}
	return dirs
}

// zhipuDesktopExePath returns the client executable, if it can be located.
func zhipuDesktopExePath() string {
	for _, dir := range zhipuDesktopInstallDirs() {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".exe") {
				continue
			}
			lower := strings.ToLower(e.Name())
			if strings.Contains(lower, "uninstall") {
				continue
			}
			return filepath.Join(dir, e.Name())
		}
	}
	return ""
}

// processPaths lists the executable path of every running process.
func processPaths() map[uint32]string {
	out := map[uint32]string{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return out
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return out
	}
	for {
		pid := entry.ProcessID
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
		if err == nil {
			buf := make([]uint16, windows.MAX_PATH)
			size := uint32(len(buf))
			if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err == nil {
				out[pid] = windows.UTF16ToString(buf[:size])
			}
			windows.CloseHandle(h)
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return out
}

// ZhipuDesktopRunning reports whether the 智谱清言 desktop client is running.
func ZhipuDesktopRunning() bool {
	for _, path := range processPaths() {
		if isZhipuDesktopPath(path) {
			return true
		}
	}
	return false
}

// isZhipuDesktopPath reports whether a process path belongs to the client.
func isZhipuDesktopPath(path string) bool {
	if path == "" {
		return false
	}
	lower := strings.ToLower(path)
	for _, dir := range zhipuDesktopInstallDirs() {
		if strings.HasPrefix(lower, strings.ToLower(dir)+string(os.PathSeparator)) {
			return true
		}
	}
	base := strings.ToLower(filepath.Base(path))
	return strings.Contains(base, "chatglm") || strings.Contains(base, "zhipu") ||
		strings.Contains(base, "qingyan")
}

// CloseZhipuDesktop stops the running desktop client so that its cookie store
// can be read (Chromium clients keep the database locked while running).
// It returns the number of processes that were stopped.
func CloseZhipuDesktop() (int, error) {
	stopped := 0
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return 0, err
	}
	for {
		pid := entry.ProcessID
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, pid)
		if err == nil {
			buf := make([]uint16, windows.MAX_PATH)
			size := uint32(len(buf))
			if windows.QueryFullProcessImageName(h, 0, &buf[0], &size) == nil {
				path := windows.UTF16ToString(buf[:size])
				if isZhipuDesktopPath(path) {
					if err := windows.TerminateProcess(h, 0); err == nil {
						stopped++
					}
				}
			}
			windows.CloseHandle(h)
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return stopped, nil
}

// OpenZhipuDesktop starts the desktop client again (used after reading its
// login state so the user is not left without the app).
func OpenZhipuDesktop() error {
	exe := zhipuDesktopExePath()
	if exe == "" {
		return fmt.Errorf("未找到智谱清言桌面端可执行文件")
	}
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动智谱清言桌面端失败: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// waitZhipuDesktopExit waits until the client no longer holds its cookie
// store (i.e. all its processes are gone).
func waitZhipuDesktopExit(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !ZhipuDesktopRunning() {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return !ZhipuDesktopRunning()
}
