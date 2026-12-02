package adapter

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestWorkBuddyWebHeadersUseCookie(t *testing.T) {
	h := WorkBuddyHeaders("session=a; token=b", map[string]string{"source": "website", "uid": "u-1"})
	if got := h["Cookie"]; got != "session=a; token=b" {
		t.Fatalf("Cookie header = %q", got)
	}
	if _, ok := h["Authorization"]; ok {
		t.Fatal("web session must not send Bearer Authorization")
	}
	if h["X-User-Id"] != "u-1" {
		t.Fatalf("X-User-Id = %q", h["X-User-Id"])
	}
	if got := LoginSource(nil, Auth{Extra: map[string]string{"source": "website"}}); got != LoginViaWeb {
		t.Fatalf("LoginSource = %q, want %q", got, LoginViaWeb)
	}

	dh := WorkBuddyHeaders("jwt-token", map[string]string{"uid": "u-1"})
	if dh["Authorization"] != "Bearer jwt-token" {
		t.Fatalf("desktop Authorization = %q", dh["Authorization"])
	}
	if _, ok := dh["Cookie"]; ok {
		t.Fatal("desktop token must not send Cookie header")
	}
}

func TestWorkBuddyResolveCredNoWebSessionFallsBack(t *testing.T) {
	t.Setenv("CHECKIN_DATA_DIR", t.TempDir())
	w := NewWorkBuddyAdapter(nil)
	_, err := w.ResolveCred(context.Background())
	if err == nil {
		t.Fatal("expected ErrNoCredential without a web session")
	}
	if !errors.Is(err, ErrNoCredential) {
		t.Fatalf("err = %v, want ErrNoCredential", err)
	}
	if !strings.Contains(err.Error(), "WorkBuddy") {
		t.Fatalf("err = %q, want a WorkBuddy-specific message", err)
	}
}
