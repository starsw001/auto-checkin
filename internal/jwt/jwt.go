// Package jwt provides minimal JWT payload decoding for reading account
// identity claims out of locally stored access tokens.
//
// It deliberately does NOT verify signatures: the tokens are read from the
// user's own machine and are only used to display account information, never
// to authorize requests (the real API call still uses the opaque token).
package jwt

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

// Decode parses the payload claims of a JWT without verifying its signature.
func Decode(token string) (map[string]any, error) {
	token = strings.TrimSpace(token)
	token = strings.TrimPrefix(token, "Bearer ")
	if token == "" {
		return nil, errors.New("空令牌")
	}
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return nil, errors.New("不是 JWT 格式")
	}
	raw, err := decodeSegment(parts[1])
	if err != nil {
		return nil, err
	}
	var claims map[string]any
	if err := json.Unmarshal(raw, &claims); err != nil {
		return nil, err
	}
	return claims, nil
}

// decodeSegment handles both padded standard base64 and raw base64url.
func decodeSegment(seg string) ([]byte, error) {
	if raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(seg, "=")); err == nil {
		return raw, nil
	}
	if raw, err := base64.URLEncoding.DecodeString(seg); err == nil {
		return raw, nil
	}
	if raw, err := base64.StdEncoding.DecodeString(seg); err == nil {
		return raw, nil
	}
	return nil, errors.New("无法解码 JWT 负载")
}

// String returns the first non-empty string claim among the given keys.
func String(claims map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := claims[k]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

// Int64 returns the first numeric claim among the given keys.
func Int64(claims map[string]any, keys ...string) (int64, bool) {
	for _, k := range keys {
		v, ok := claims[k]
		if !ok {
			continue
		}
		switch x := v.(type) {
		case float64:
			return int64(x), true
		case int64:
			return x, true
		case int:
			return int64(x), true
		case json.Number:
			if n, err := x.Int64(); err == nil {
				return n, true
			}
		}
	}
	return 0, false
}
