// Package adapter defines the contract for a single AI-product check-in.
package adapter

import (
	"context"
	"time"
)

// CredKind is how an adapter authenticates.
type CredKind int

const (
	CredCookie       CredKind = iota // browser cookies for a domain
	CredDesktopToken                 // desktop client local session token
	CredSignToken                    // bearer token + locally-computed signature headers
)

// Status is the outcome of a single product's check-in.
type Status string

const (
	StatusSuccess  Status = "success"  // claimed today's points
	StatusAlready  Status = "already"  // already claimed today (idempotent)
	StatusInactive Status = "inactive" // no active check-in season/activity
	StatusSkipped  Status = "skipped"  // missing credential / not configured
	StatusError    Status = "error"
)

// Result is the one-line report for a product.
type Result struct {
	Product        string `json:"product"`
	Status         Status `json:"status"`
	Points         int    `json:"points,omitempty"`
	Streak         int    `json:"streak,omitempty"`
	Message        string `json:"message,omitempty"`
	NeedsAttention bool   `json:"needs_attention,omitempty"`
}

// Cookie is a minimal HTTP cookie needed to authenticate a check-in request.
type Cookie struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Domain string `json:"domain,omitempty"`
	Path   string `json:"path,omitempty"`
}

// AccountInfo describes the account identity detected on this machine. It is
// display-only information (nickname, phone, uid…) used to show the user which
// account is currently logged in for each product.
type AccountInfo struct {
	LoggedIn bool      `json:"logged_in"`
	Name     string    `json:"name,omitempty"`
	UID      string    `json:"uid,omitempty"`
	Phone    string    `json:"phone,omitempty"`
	Email    string    `json:"email,omitempty"`
	Avatar   string    `json:"avatar,omitempty"`
	Note     string    `json:"note,omitempty"`
	ExpireAt time.Time `json:"expire_at,omitempty"`
}

// Summary renders a one-line human readable description of the account.
func (a AccountInfo) Summary() string {
	if !a.LoggedIn {
		return "未登录"
	}
	if a.Name != "" {
		return a.Name
	}
	if a.Email != "" {
		return a.Email
	}
	if a.Phone != "" {
		return a.Phone
	}
	if a.UID != "" {
		return a.UID
	}
	return "已登录"
}

// Auth is whatever an adapter needs to authenticate a check-in.
type Auth struct {
	Cookies []Cookie          `json:"-"`
	Token   string            `json:"-"`
	Extra   map[string]string `json:"-"`
	Account AccountInfo       `json:"account,omitempty"`
}

// Empty reports whether auth has nothing usable for the given credential kind.
func (a Auth) Empty(kind CredKind) bool {
	if kind == CredCookie {
		return len(a.Cookies) == 0
	}
	return a.Token == ""
}

// Adapter signs in one AI product.
type Adapter interface {
	// Name returns the product's display name.
	Name() string
	// Kind returns the credential model this adapter uses.
	Kind() CredKind
	// Domain is the cookie domain used to locate credentials (CredCookie only).
	Domain() string
	// Checkin performs the product-specific query-then-claim flow.
	Checkin(ctx context.Context, auth Auth) (Result, error)
}

// CredentialResolver is an optional interface an Adapter may implement to supply
// its own credentials (e.g. read a token from env/file/browser). The provider
// calls it when the adapter's Kind cannot be resolved by the shared resolvers.
type CredentialResolver interface {
	ResolveCred(ctx context.Context) (Auth, error)
}
