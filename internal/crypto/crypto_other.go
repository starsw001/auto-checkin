//go:build !windows

package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"errors"
)

// BrowserCookie is only implemented on Windows (DPAPI). On other platforms it
// returns an error; the adapter falls back to env/file token sources.
func BrowserCookie(domain, name string) (string, error) {
	return "", errors.New("浏览器 Cookie 提取仅支持 Windows")
}

// DPAPIUnprotect 在非 Windows 平台不可用：DPAPI 是 Windows 的凭据保护机制。
// 上层（如 AStudio/MiniMax 的桌面端令牌）会回退到文件或网页登录态。
func DPAPIUnprotect(data []byte) ([]byte, error) {
	return nil, errors.New("DPAPI 解密仅支持 Windows")
}

// AESGCMDecrypt 是标准 AES-GCM 解密，与平台无关（供百度搭子的本地 cookie 使用）。
func AESGCMDecrypt(key, nonce, ctAndTag []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, errors.New("nonce 长度不正确")
	}
	return gcm.Open(nil, nonce, ctAndTag, nil)
}
