//go:build windows

// Package crypto holds Windows credential helpers: DPAPI unprotect, AES-GCM, and
// Chrome/Edge browser cookie decryption (Local State key + Cookies SQLite).
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	_ "modernc.org/sqlite"
)

var (
	crypt32       = syscall.NewLazyDLL("crypt32.dll")
	kernel32      = syscall.NewLazyDLL("kernel32.dll")
	procUnprotect = crypt32.NewProc("CryptUnprotectData")
	procLocalFree = kernel32.NewProc("LocalFree")
)

type dataBlob struct {
	cbData uint32
	pbData *byte
}

// DPAPIUnprotect decrypts a DPAPI blob using the current user's credentials.
func DPAPIUnprotect(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, errors.New("dpapi: 空输入")
	}
	var out dataBlob
	in := dataBlob{cbData: uint32(len(data)), pbData: &data[0]}
	r, _, err := procUnprotect.Call(
		uintptr(unsafe.Pointer(&in)),
		0, 0, 0, 0,
		uintptr(0x01), // CRYPTPROTECT_UI_FORBIDDEN
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, fmt.Errorf("dpapi: CryptUnprotectData 失败: %v", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.pbData)))
	raw := unsafe.Slice(out.pbData, int(out.cbData))
	cp := make([]byte, len(raw))
	copy(cp, raw)
	return cp, nil
}

// AESGCMDecrypt decrypts ciphertext||tag with the given nonce (AES-256-GCM).
func AESGCMDecrypt(key, nonce, ctAndTag []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return aesgcm.Open(nil, nonce, ctAndTag, nil)
}

// localState is the subset of Chrome's "Local State" file we care about.
type localState struct {
	OSCrypt struct {
		AppBoundEncryptedKey string `json:"app_bound_encrypted_key"`
		EncryptedKey         string `json:"encrypted_key"`
	} `json:"os_crypt"`
}

// readLocalState 读取并解析浏览器 Local State 文件，提取 os_crypt 密钥字段。
func readLocalState(path string) (*localState, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var ls localState
	if err := json.Unmarshal(raw, &ls); err != nil {
		return nil, err
	}
	return &ls, nil
}

// decryptKeyBlob base64-decodes a Local State key blob and unwraps it with DPAPI.
func decryptKeyBlob(b64 string) ([]byte, error) {
	if b64 == "" {
		return nil, errors.New("空密钥")
	}
	blob, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("解码密钥失败: %w", err)
	}
	// Some builds prefix the DPAPI blob with the ASCII "DPAPI" marker.
	if len(blob) > 5 && string(blob[:5]) == "DPAPI" {
		blob = blob[5:]
	}
	return DPAPIUnprotect(blob)
}

// ChromeAESKey derives the AES key used to encrypt cookies by DPAPI-decrypting
// the Local State "os_crypt" key (app_bound_encrypted_key / encrypted_key).
func ChromeAESKey(localStatePath string) ([]byte, error) {
	ls, err := readLocalState(localStatePath)
	if err != nil {
		return nil, err
	}
	if ls.OSCrypt.AppBoundEncryptedKey != "" {
		if k, err := decryptKeyBlob(ls.OSCrypt.AppBoundEncryptedKey); err == nil {
			return k, nil
		}
	}
	if ls.OSCrypt.EncryptedKey != "" {
		return decryptKeyBlob(ls.OSCrypt.EncryptedKey)
	}
	return nil, errors.New("Local State 中无加密密钥")
}

// ChromeAESKeyRegular returns the classic (non app-bound) DPAPI-wrapped AES
// key. Cookies prefixed v10/v11 are encrypted with this key even on browsers
// that also expose an app-bound key, so it must be tried as well.
func ChromeAESKeyRegular(localStatePath string) ([]byte, error) {
	ls, err := readLocalState(localStatePath)
	if err != nil {
		return nil, err
	}
	if ls.OSCrypt.EncryptedKey == "" {
		return nil, errors.New("Local State 中无 encrypted_key")
	}
	return decryptKeyBlob(ls.OSCrypt.EncryptedKey)
}

// DecryptCookie decrypts a Chrome/Edge cookie value. Modern cookies use an
// AES-256-GCM envelope ("v10"/"v11" prefix); legacy values are raw DPAPI.
func DecryptCookie(enc, key []byte) ([]byte, error) {
	// Chrome/Edge use an AES-256-GCM envelope for cookie values. The prefix
	// marks the scheme: v10/v11 (regular DPAPI-wrapped AES key) and v20
	// (app-bound-encrypted AES key) all share the same [nonce 12][ct||tag 16]
	// layout, so they decrypt identically once we hold the right AES key.
	if len(enc) >= 3 {
		switch string(enc[:3]) {
		case "v10", "v11", "v20":
			if len(enc) < 3+12+16 {
				return nil, errors.New("cookie 密文过短")
			}
			nonce := enc[3:15]
			ct := enc[15:]
			return AESGCMDecrypt(key, nonce, ct)
		}
	}
	return DPAPIUnprotect(enc)
}

// ProfileCookie finds a cookie value by name for a domain inside a
// Chromium/Electron profile directory.
//
// It works for any Chromium-based client (Chrome, Edge) and for Electron apps
// such as the 智谱清言 desktop client, whose cookies are encrypted with the
// regular DPAPI-wrapped AES key rather than Chrome's app-bound key.
func ProfileCookie(userDataDir, profileDir, domain, name string) (string, error) {
	ls := filepath.Join(userDataDir, "Local State")
	key, err := ChromeAESKey(ls)
	if err != nil {
		return "", err
	}
	for _, rel := range profileCookiePaths(profileDir) {
		cookiesPath := filepath.Join(userDataDir, rel)
		if _, err := os.Stat(cookiesPath); err != nil {
			continue
		}
		val, err := queryCookie(cookiesPath, key, domain, name)
		if err == nil && val != "" {
			return val, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", fmt.Errorf("未找到 cookie %s", name)
}

// profileCookiePaths lists the candidate cookie-database locations inside a
// user-data directory. Chromium browsers keep them under a profile sub-
// directory ("Default"), while Electron apps often use the root directory.
func profileCookiePaths(profileDir string) []string {
	paths := []string{
		filepath.Join("Network", "Cookies"),
		"Cookies",
	}
	if profileDir != "" && profileDir != "." {
		paths = append(paths,
			filepath.Join(profileDir, "Network", "Cookies"),
			filepath.Join(profileDir, "Cookies"),
		)
	}
	return paths
}

// ProfileCookies returns all cookies of a domain inside a Chromium/Electron
// profile directory (used to read several cookies in one pass).
func ProfileCookies(userDataDir, profileDir, domain string) (map[string]string, error) {
	// The AES key is optional: clients that store cookies unencrypted (like
	// the 智谱清言 desktop client) have no usable os_crypt key.
	key, _ := ChromeAESKey(filepath.Join(userDataDir, "Local State"))
	for _, rel := range profileCookiePaths(profileDir) {
		cookiesPath := filepath.Join(userDataDir, rel)
		if _, err := os.Stat(cookiesPath); err != nil {
			continue
		}
		out, err := queryCookies(cookiesPath, key, domain)
		if err == nil {
			return out, nil
		}
		return nil, err
	}
	return nil, fmt.Errorf("未找到 cookie 数据库")
}

// BrowserCookie finds a cookie value by name for a domain across Chrome/Edge
// profiles. It copies the (possibly locked) Cookies DB to a temp file first to
// avoid "file in use" errors while the browser is running.
func BrowserCookie(domain, name string) (string, error) {
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" {
		return "", errors.New("未设置 LOCALAPPDATA")
	}
	candidates := []struct {
		root       string // User Data root (relative to LOCALAPPDATA)
		localState string // Local State file (relative to LOCALAPPDATA)
	}{
		{`Google\Chrome\User Data`, `Google\Chrome\User Data\Local State`},
		{`Microsoft\Edge\User Data`, `Microsoft\Edge\User Data\Local State`},
		{`Google\Chrome Beta\User Data`, `Google\Chrome Beta\User Data\Local State`},
	}
	var lastErr error
	for _, c := range candidates {
		base := filepath.Join(localAppData, filepath.FromSlash(c.root))
		ls := filepath.Join(localAppData, filepath.FromSlash(c.localState))
		if _, err := os.Stat(base); err != nil {
			continue
		}
		key, err := ChromeAESKey(ls)
		if err != nil {
			lastErr = err
			continue
		}
		for _, profile := range []string{"Default", "Profile 1", "Profile 2", "Profile 3"} {
			for _, rel := range []string{"Cookies", filepath.Join("Network", "Cookies")} {
				cookiesPath := filepath.Join(base, profile, rel)
				if _, err := os.Stat(cookiesPath); err != nil {
					continue
				}
				val, err := queryCookie(cookiesPath, key, domain, name)
				if err == nil && val != "" {
					return val, nil
				}
				lastErr = err
			}
		}
	}
	if lastErr != nil {
		return "", fmt.Errorf("未找到 %s 的 cookie %s: %w", domain, name, lastErr)
	}
	return "", fmt.Errorf("未找到 %s 的 cookie %s", domain, name)
}

// queryCookies returns every cookie of a domain, decrypted.
func queryCookies(cookiesPath string, key []byte, domain string) (map[string]string, error) {
	dbPath, cleanup, err := copyCookieDB(cookiesPath)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	rows, err := db.Query(
		"SELECT name, encrypted_value, value FROM cookies WHERE host_key LIKE ?",
		"%"+domain+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name string
		var enc, plain []byte
		if err := rows.Scan(&name, &enc, &plain); err != nil {
			return nil, err
		}
		if v := decodeCookieValue(enc, plain, key); v != "" {
			out[name] = v
		}
	}
	return out, nil
}

// decodeCookieValue returns the plaintext of a cookie row. Some clients (for
// example the 智谱清言 desktop client) store the value unencrypted in the
// "value" column, while Chromium clients use "encrypted_value".
func decodeCookieValue(enc, plain []byte, key []byte) string {
	if len(enc) > 0 {
		if dec, err := DecryptCookie(enc, key); err == nil && len(dec) > 0 {
			return string(dec)
		}
	}
	if len(plain) > 0 {
		return string(plain)
	}
	return ""
}

// copyCookieDB copies a (possibly locked) Cookies database to a temp file so
// it can be read while the owning application is running.
func copyCookieDB(cookiesPath string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "ck-*")
	if err != nil {
		return "", func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	tmp := filepath.Join(dir, "Cookies")
	if err := copyLockedFile(cookiesPath, tmp); err != nil {
		cleanup()
		return "", func() {}, err
	}
	// Chromium may keep recent writes in a WAL sidecar; copy it too so the
	// rows are visible.
	for _, ext := range []string{"-wal", "-shm"} {
		_ = copyLockedFile(cookiesPath+ext, tmp+ext)
	}
	return tmp, cleanup, nil
}

// copyLockedFile copies a file even when another process holds it with an
// exclusive lock.
//
// Chromium/Electron clients keep their cookie database open exclusively, so a
// plain read fails with a sharing violation. Falling back to robocopy's
// backup mode (/B) reads the file through the NT backup stream, which
// bypasses the sharing check - it requires an elevated process, and is
// skipped when it is not available.
func copyLockedFile(src, dst string) error {
	if err := copyFilePath(dst, src); err == nil {
		return nil
	}
	// Locked: try robocopy backup mode.
	srcDir := filepath.Dir(src)
	dstDir := filepath.Dir(dst)
	base := filepath.Base(src)
	if _, err := os.Stat(src); err != nil {
		return err
	}
	cmd := exec.Command("robocopy", srcDir, dstDir, base, "/B", "/R:0", "/W:0", "/NFL", "/NDL", "/NJH", "/NJS", "/NP")
	cmd.Stdout = nil
	cmd.Stderr = nil
	runErr := cmd.Run()
	if runErr == nil {
		return nil
	}
	// robocopy uses exit codes 0-7 for success; anything above 7 is a failure.
	if exitErr, ok := runErr.(*exec.ExitError); ok {
		if code := exitErr.ExitCode(); code >= 0 && code <= 7 {
			return nil
		}
	}
	// Give up: report the original sharing error.
	return copyFilePath(dst, src)
}

// copyFilePath copies a file, ignoring "not found" errors.
func copyFilePath(dst, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = ioCopy(out, in)
	return err
}

// queryCookie 从 Chromium Cookie 数据库查询指定域和名称的 Cookie 并解密。
func queryCookie(cookiesPath string, key []byte, domain, name string) (string, error) {
	dbPath, cleanup, err := copyCookieDB(cookiesPath)
	if err != nil {
		return "", err
	}
	defer cleanup()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return "", err
	}
	defer db.Close()
	rows, err := db.Query(
		"SELECT encrypted_value, value FROM cookies WHERE host_key LIKE ? AND name = ?",
		"%"+domain+"%", name)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var enc, plain []byte
		if err := rows.Scan(&enc, &plain); err != nil {
			return "", err
		}
		if v := decodeCookieValue(enc, plain, key); v != "" {
			return v, nil
		}
	}
	return "", errors.New("无匹配 cookie 行")
}

// ioCopy 按固定缓冲区把源文件内容复制到目标文件，返回复制字节数。
func ioCopy(dst, src *os.File) (int64, error) {
	buf := make([]byte, 1<<16)
	var total int64
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return total, werr
			}
			total += int64(n)
		}
		if err != nil {
			if err.Error() == "EOF" {
				return total, nil
			}
			return total, err
		}
	}
}
