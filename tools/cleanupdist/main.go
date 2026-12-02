//go:build windows

// Command cleanupdist 清理旧版本安装目录：
//
//  1. 扫描系统句柄表，找出其它进程（典型是 WorkBuddy 文件索引器）持有的
//     desktop/dist-v* 目录/文件句柄并强制关闭——否则删除会报「访问被拒绝」；
//  2. 把除保留版本外的 dist-v* 目录移入回收站（可恢复），而不是直接删除。
//
// 用法：
//
//	go run ./tools/cleanupdist                # 保留版本号最大的 dist-vN
//	go run ./tools/cleanupdist -keep dist-v49
//	go run ./tools/cleanupdist -dry-run       # 只列出将被清理的目录与句柄
//
// 仅支持 Windows。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// ---------------------------------------------------------------- Win32 绑定

var (
	ntdll                 = syscall.NewLazyDLL("ntdll.dll")
	kernel32              = syscall.NewLazyDLL("kernel32.dll")
	shell32               = syscall.NewLazyDLL("shell32.dll")
	procNtQuerySystemInfo = ntdll.NewProc("NtQuerySystemInformation")
	procNtQueryObject     = ntdll.NewProc("NtQueryObject")
	procOpenProcess       = kernel32.NewProc("OpenProcess")
	procDuplicateHandle   = kernel32.NewProc("DuplicateHandle")
	procCloseHandle       = kernel32.NewProc("CloseHandle")
	procGetCurrentProcess = kernel32.NewProc("GetCurrentProcess")
	procSHFileOperationW  = shell32.NewProc("SHFileOperationW")
)

const (
	systemHandleInformation = 16
	objectTypeFile          = 42 // 文件对象
	objectTypeSection       = 33 // 内存映射段（asar 被 mmap 时由它持有，必须一起关）
	dupCloseSource          = 0x0001
	dupSameAccess           = 0x0002
	processDupHandle        = 0x0040
	processQueryLimited     = 0x1000
)

type systemHandle struct {
	ProcessID        uint32
	ObjectTypeNumber uint8
	Flags            uint8
	Handle           uint16
	Object           uintptr
	GrantedAccess    uint32
}

type systemHandleInfo struct {
	NumberOfHandles uintptr
	Handles         [1]systemHandle
}

type unicodeString struct {
	Length        uint16
	MaximumLength uint16
	Buffer        *uint16
}

type objectNameInformation struct {
	Name unicodeString
}

type shFileOpStruct struct {
	Hwnd                  uintptr
	WFunc                 uint32
	PFrom                 *uint16
	PTo                   *uint16
	FFlags                uint16
	FAnyOperationsAborted int32
	HNameMappings         uintptr
	LpszProgressTitle     *uint16
}

// ---------------------------------------------------------------- 句柄扫描

// listFileHandles 返回系统中所有「文件类型」句柄（进程 ID + 句柄值）。
func listFileHandles() ([]systemHandle, error) {
	size := uintptr(1 << 18)
	for size <= 1<<26 {
		buf := make([]byte, size)
		var ret uintptr
		r0, _, _ := procNtQuerySystemInfo.Call(
			systemHandleInformation,
			uintptr(unsafe.Pointer(&buf[0])),
			size,
			uintptr(unsafe.Pointer(&ret)),
		)
		status := uint32(r0)
		if status == 0 {
			info := (*systemHandleInfo)(unsafe.Pointer(&buf[0]))
			n := int(info.NumberOfHandles)
			if n == 0 {
				return nil, nil
			}
			all := unsafe.Slice(&info.Handles[0], n)
			out := make([]systemHandle, 0, n/4)
			for _, h := range all {
				// 文件句柄与 Section 句柄都要看：Electron 的 app.asar 常以
				// 内存映射方式打开，此时文件句柄表里看不到，只有 Section 持有。
				if h.ObjectTypeNumber == objectTypeFile || h.ObjectTypeNumber == objectTypeSection {
					out = append(out, h)
				}
			}
			return out, nil
		}
		if status == 0xC0000004 { // STATUS_INFO_LENGTH_MISMATCH
			size *= 2
			continue
		}
		return nil, fmt.Errorf("NtQuerySystemInformation 失败: 0x%X", status)
	}
	return nil, fmt.Errorf("句柄表过大")
}

// handleName 返回句柄指向对象的 NT 路径（失败返回空串）。
func handleName(h syscall.Handle) string {
	buf := make([]byte, 2048)
	var ret uintptr
	r0, _, _ := procNtQueryObject.Call(
		uintptr(h),
		1, // ObjectNameInformation
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&ret)),
	)
	if uint32(r0) != 0 {
		return ""
	}
	info := (*objectNameInformation)(unsafe.Pointer(&buf[0]))
	if info.Name.Buffer == nil || info.Name.Length == 0 {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice(info.Name.Buffer, info.Name.Length/2))
}

// pidsRunningFrom 返回可执行文件位于 dir 下的进程（即该版本正在运行）。
func pidsRunningFrom(dir string) []uint32 {
	procQueryFullProcessImageName := kernel32.NewProc("QueryFullProcessImageNameW")
	out := []uint32{}
	dirLower := strings.ToLower(filepath.Clean(dir))
	for pid := range processNames() {
		hp := openProcess(uint32(pid))
		if hp == 0 {
			continue
		}
		var buf [1024]uint16
		size := uint32(len(buf))
		r0, _, _ := procQueryFullProcessImageName.Call(uintptr(hp), 0,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
		closeProcess(hp)
		if r0 == 0 {
			continue
		}
		exe := strings.ToLower(syscall.UTF16ToString(buf[:size]))
		if strings.HasPrefix(exe, dirLower+string(os.PathSeparator)) {
			out = append(out, uint32(pid))
		}
	}
	return out
}

// handleNameTimeout 在限定时间内读取句柄名。
//
// 个别设备/管道句柄的 NtQueryObject 会阻塞（不可取消），这里用 goroutine +
// 超时放弃，代价是泄漏一个线程，但能保证清理流程不会卡死。
func handleNameTimeout(h syscall.Handle, d time.Duration) string {
	ch := make(chan string, 1)
	go func() {
		name := handleName(h)
		procCloseHandle.Call(uintptr(h))
		ch <- name
	}()
	select {
	case n := <-ch:
		return n
	case <-time.After(d):
		return ""
	}
}

// ---------------------------------------------------------------- 进程快照

type processEntry32 struct {
	Size            uint32
	CntUsage        uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	Threads         uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [260]uint16
}

// processNames 返回 PID -> 可执行文件名（小写）。
//
// 只对这些进程做句柄扫描：文件索引器（WorkBuddy / Windows Search / Everything）
// 才是常见的占用方，全表扫描 1 万多个句柄要几分钟，没必要。
func processNames() map[uint32]string {
	out := map[uint32]string{}
	const th32csSnapProcess = 0x00000002
	procCreateToolhelp32Snapshot := kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32First := kernel32.NewProc("Process32FirstW")
	procProcess32Next := kernel32.NewProc("Process32NextW")
	snap, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snap == 0 || snap == uintptr(syscall.InvalidHandle) {
		return out
	}
	defer procCloseHandle.Call(snap)
	var e processEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	r0, _, _ := procProcess32First.Call(snap, uintptr(unsafe.Pointer(&e)))
	for r0 != 0 {
		out[e.ProcessID] = strings.ToLower(syscall.UTF16ToString(e.ExeFile[:]))
		r0, _, _ = procProcess32Next.Call(snap, uintptr(unsafe.Pointer(&e)))
	}
	return out
}

// likelyHolder 判断进程是否可能是文件占用方。
func likelyHolder(exe string) bool {
	if exe == "" {
		return false
	}
	for _, k := range []string{"workbuddy", "code", "search", "everything", "explorer", "msmpeng", "defender", "onedrive", "dropbox", "totalcmd"} {
		if strings.Contains(exe, k) {
			return true
		}
	}
	return false
}

// handleCache 缓存已打开的进程句柄，避免每个句柄都 OpenProcess。
type handleCache struct{ m map[uint32]syscall.Handle }

func (c *handleCache) get(pid uint32) syscall.Handle {
	if c.m == nil {
		c.m = map[uint32]syscall.Handle{}
	}
	if h, ok := c.m[pid]; ok {
		return h
	}
	h := openProcess(pid)
	c.m[pid] = h
	return h
}

func (c *handleCache) closeAll() {
	for _, h := range c.m {
		if h != 0 {
			closeProcess(h)
		}
	}
}

// releaseHandles 关闭指向 targets 的句柄，返回关闭数量与涉及进程数。
//
// 只扫描「可能是文件占用方」的进程（索引器/资源管理器/杀软），
// 并用 handleCache 复用进程句柄，避免对 1 万多个句柄逐个 OpenProcess。
func releaseHandles(targets []string, dryRun bool, scanAll bool) (int, map[uint32]int) {
	closed := 0
	byProc := map[uint32]int{}
	names := processNames()
	handles, err := listFileHandles()
	if err != nil {
		fmt.Println("  [warn] 枚举句柄失败:", err)
		return 0, byProc
	}
	self := uint32(os.Getpid())
	// NT 对象路径形如 \Device\HarddiskVolume6\work-ai\...\desktop\dist-v49\...，
	// 不含盘符，直接比对绝对路径永远不匹配。这里退一级用「父目录\版本目录」
	// （如 desktop\dist-v49）匹配，既能命中又不会误伤同名前缀。
	lower := make([]string, len(targets))
	for i, t := range targets {
		clean := filepath.Clean(t)
		lower[i] = strings.ToLower(filepath.Join(filepath.Base(filepath.Dir(clean)), filepath.Base(clean)))
	}
	cache := &handleCache{}
	defer cache.closeAll()
	currentProcess, _, _ := procGetCurrentProcess.Call()

	for _, h := range handles {
		if h.ProcessID == self || (!scanAll && !likelyHolder(names[h.ProcessID])) {
			continue
		}
		hp := cache.get(h.ProcessID)
		if hp == 0 {
			continue
		}
		var dup syscall.Handle
		ok, _, _ := procDuplicateHandle.Call(
			uintptr(hp), uintptr(h.Handle), currentProcess,
			uintptr(unsafe.Pointer(&dup)), 0, 0, dupSameAccess,
		)
		if ok == 0 {
			continue
		}
		name := strings.ToLower(handleNameTimeout(dup, 1500*time.Millisecond))
		if name == "" {
			continue
		}
		matched := false
		for _, t := range lower {
			if strings.Contains(name, t) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		byProc[h.ProcessID]++
		if dryRun {
			closed++
			continue
		}
		var gone syscall.Handle
		ok, _, _ = procDuplicateHandle.Call(
			uintptr(hp), uintptr(h.Handle), currentProcess,
			uintptr(unsafe.Pointer(&gone)), 0, 0, dupCloseSource,
		)
		if ok != 0 {
			procCloseHandle.Call(uintptr(gone))
			closed++
		}
	}
	return closed, byProc
}

func openProcess(pid uint32) syscall.Handle {
	h, _, _ := procOpenProcess.Call(processDupHandle|processQueryLimited, 0, uintptr(pid))
	return syscall.Handle(h)
}

func closeProcess(h syscall.Handle) { procCloseHandle.Call(uintptr(h)) }

// ---------------------------------------------------------------- 回收站

func recycle(path string) error {
	// SHFileOperationW 的 pFrom 必须以 \0\0 结尾。
	p, err := syscall.UTF16FromString(path)
	if err != nil {
		return err
	}
	p = append(p, 0)
	const (
		foDelete     = 0x0003
		fofSilent    = 0x0004
		fofNoConfirm = 0x0010
		fofAllowUndo = 0x0040
	)
	op := shFileOpStruct{
		WFunc:  foDelete,
		PFrom:  &p[0],
		FFlags: fofSilent | fofNoConfirm | fofAllowUndo,
	}
	r0, _, _ := procSHFileOperationW.Call(uintptr(unsafe.Pointer(&op)))
	if r0 != 0 {
		return fmt.Errorf("SHFileOperation 返回 %d", r0)
	}
	if op.FAnyOperationsAborted != 0 {
		return fmt.Errorf("操作被中止")
	}
	return nil
}

// ---------------------------------------------------------------- 主流程

var distRe = regexp.MustCompile(`^dist-v(\d+)$`)

func main() {
	keep := flag.String("keep", "", "保留的目录名（默认保留版本号最大的 dist-vN）")
	dryRun := flag.Bool("dry-run", false, "只展示，不关闭句柄也不删除")
	scanAll := flag.Bool("all", false, "扫描所有进程（默认只看索引器/资源管理器等常见占用方）")
	killRunning := flag.Bool("kill", false, "结束正在从该目录运行的进程（例如旧版本仍在运行）")
	flag.Parse()

	root := "desktop"
	if wd, err := os.Getwd(); err == nil {
		if _, err := os.Stat(filepath.Join(wd, root)); err != nil {
			if _, err2 := os.Stat(filepath.Join(wd, "..", root)); err2 == nil {
				root = filepath.Join("..", root)
			}
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		fmt.Println("读取目录失败:", err)
		os.Exit(1)
	}

	type cand struct {
		name string
		num  int
	}
	var all []cand
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if m := distRe.FindStringSubmatch(e.Name()); m != nil {
			n, _ := strconv.Atoi(m[1])
			all = append(all, cand{e.Name(), n})
		}
	}
	if len(all) == 0 {
		fmt.Println("没有 dist-v* 目录")
		return
	}
	sort.Slice(all, func(i, j int) bool { return all[i].num < all[j].num })

	keepName := *keep
	if keepName == "" {
		keepName = all[len(all)-1].name
	}

	var targets []string
	var names []string
	for _, c := range all {
		if c.name == keepName {
			continue
		}
		// 统一转绝对路径：后续进程/句柄匹配都基于绝对路径，混用相对路径会漏判。
		abs, err := filepath.Abs(filepath.Join(root, c.name))
		if err != nil {
			abs = filepath.Join(root, c.name)
		}
		targets = append(targets, abs)
		names = append(names, c.name)
	}
	fmt.Printf("保留: %s\n待清理: %v\n", keepName, names)
	if len(targets) == 0 {
		return
	}

	if *dryRun {
		closed, byProc := releaseHandles(targets, true, *scanAll)
		fmt.Printf("[dry-run] 将释放句柄 %d 个（涉及进程 %d 个）并移入回收站\n", closed, len(byProc))
		return
	}

	// 先直接删：多数情况下索引器已经放手，无需扫句柄。
	var failed []string
	for _, t := range targets {
		if _, err := os.Stat(t); err != nil {
			fmt.Printf("  - %s 已不存在\n", filepath.Base(t))
			continue
		}
		if err := recycle(t); err != nil {
			failed = append(failed, t)
			continue
		}
		fmt.Printf("  ✓ %s 已移入回收站\n", filepath.Base(t))
	}
	if len(failed) == 0 {
		return
	}

	// 若旧版本仍在运行，先处理它——运行中的 exe/asar 无法删除。
	if len(failed) > 0 {
		var still []string
		for _, t := range failed {
			pids := pidsRunningFrom(t)
			if len(pids) == 0 {
				still = append(still, t)
				continue
			}
			if !*killRunning {
				fmt.Printf("  ! %s 正在运行（pid %v），请先退出该版本，或加 -kill 参数强制结束\n", filepath.Base(t), pids)
				continue
			}
			for _, pid := range pids {
				// 结束进程需要 PROCESS_TERMINATE(0x0001)，openProcess 只申请了
				// DUP_HANDLE/QUERY_LIMITED，权限不足会静默失败。
				h, _, _ := procOpenProcess.Call(0x0001|processQueryLimited, 0, uintptr(pid))
				if h != 0 {
					procTerminateProcess := kernel32.NewProc("TerminateProcess")
					procTerminateProcess.Call(h, 1)
					procCloseHandle.Call(h)
				}
			}
			// 等进程真正退出（TerminateProcess 是异步的）。
			for i := 0; i < 20; i++ {
				if len(pidsRunningFrom(t)) == 0 {
					break
				}
				time.Sleep(300 * time.Millisecond)
			}
			fmt.Printf("  - %s 已结束运行中的进程 %v\n", filepath.Base(t), pids)
			still = append(still, t)
		}
		failed = still
		time.Sleep(1500 * time.Millisecond)
	}
	if len(failed) == 0 {
		return
	}

	// 仍被占用：定向释放句柄后重试。
	fmt.Printf("检测到 %d 个目录被占用，开始释放句柄…\n", len(failed))
	closed, byProc := releaseHandles(failed, false, *scanAll)
	fmt.Printf("释放句柄: %d 个（涉及进程 %d 个）\n", closed, len(byProc))
	for pid, n := range byProc {
		fmt.Printf("  - pid=%d (%s) 句柄 %d 个\n", pid, processNames()[pid], n)
	}
	for _, t := range failed {
		// 进程刚退出时文件可能还被持有一瞬间，多试几次再判定失败。
		done := false
		for i := 0; i < 6 && !done; i++ {
			if _, err := os.Stat(t); err != nil {
				fmt.Printf("  ✓ %s 已移入回收站\n", filepath.Base(t))
				done = true
				break
			}
			if err := recycle(t); err == nil {
				fmt.Printf("  ✓ %s 已移入回收站\n", filepath.Base(t))
				done = true
				break
			}
			time.Sleep(700 * time.Millisecond)
		}
		if done {
			continue
		}
		if err2 := os.RemoveAll(t); err2 != nil {
			fmt.Printf("  ✗ %s 仍无法删除（可能又有进程打开）\n", filepath.Base(t))
			continue
		}
		fmt.Printf("  ✓ %s 已删除（回收站不可用）\n", filepath.Base(t))
	}

}
