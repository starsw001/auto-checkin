package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Client is a shared HTTP client with a sane timeout.
var Client = &http.Client{Timeout: 30 * time.Second}

// CookieHeader builds a Cookie request header from cookies.
func CookieHeader(cookies []Cookie) string {
	var b strings.Builder
	for i, c := range cookies {
		if c.Name == "" {
			continue
		}
		if i > 0 {
			b.WriteString("; ")
		}
		b.WriteString(c.Name)
		b.WriteString("=")
		b.WriteString(c.Value)
	}
	return b.String()
}

// DoRequest performs an HTTP request with the given headers and JSON body.
// It retries on network errors / 5xx with a simple backoff, bounded by attempts.
func DoRequest(ctx context.Context, method, url string, headers map[string]string, body []byte, attempts int) (*http.Response, []byte, error) {
	if attempts < 1 {
		attempts = 1
	}
	delays := []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			d := delays[min(i-1, len(delays)-1)]
			select {
			case <-time.After(d):
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(body))
		if err != nil {
			return nil, nil, err
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := Client.Do(req)
		if err != nil {
			lastErr = err // network error -> retry
			continue
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode >= 500 {
			lastErr = &HTTPError{Code: resp.StatusCode, Body: string(data)}
			continue // 5xx -> retry
		}
		return resp, data, nil
	}
	if lastErr == nil {
		lastErr = context.DeadlineExceeded
	}
	return nil, nil, lastErr
}

// HTTPError carries a non-2xx status code.
type HTTPError struct {
	Code int
	Body string
}

// Error 返回 HTTP 状态码的错误描述，实现 error 接口。
func (e *HTTPError) Error() string { return "http " + strconv.Itoa(e.Code) }

// JSONDecode is a small helper.
func JSONDecode(data []byte, v any) error { return json.Unmarshal(data, v) }

// Dig searches for key in a decoded JSON object, also looking inside common
// envelope wrappers (data/result/resp/response). Mirrors the reference `dig`.
func Dig(obj any, key string) any {
	switch v := obj.(type) {
	case map[string]any:
		if val, ok := v[key]; ok && val != nil {
			return val
		}
		for _, k := range []string{"data", "result", "resp", "response"} {
			if sub, ok := v[k]; ok {
				if r := Dig(sub, key); r != nil {
					return r
				}
			}
		}
	}
	return nil
}
