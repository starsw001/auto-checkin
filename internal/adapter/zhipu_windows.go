//go:build windows

package adapter

import "auto-checkin/internal/crypto"

// resolveZhipuTokenExtra tries to read the chatglm_token cookie from the user's
// Chrome/Edge browser (automatic, per-machine credential extraction).
func resolveZhipuTokenExtra() (string, error) {
	return crypto.BrowserCookie("chatglm.cn", "chatglm_token")
}
