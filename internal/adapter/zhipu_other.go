//go:build !windows

package adapter

// resolveZhipuTokenExtra is the non-Windows fallback: browser cookie extraction
// is not supported, so the user must supply CHATGLM_TOKEN (env or .token file).
func resolveZhipuTokenExtra() (string, error) {
	return "", nil
}
