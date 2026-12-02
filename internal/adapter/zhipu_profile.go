package adapter

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"auto-checkin/internal/datadir"
)

// zhipuProfile is the cached account profile fetched from the member_info
// endpoint. It is cached on disk so that displaying the account information
// never triggers a network request (ChatGLM applies rate limiting, so we
// only ask once after a login and let the user refresh explicitly).
type zhipuProfile struct {
	Nickname string    `json:"nickname"`
	Avatar   string    `json:"avatar"`
	UID      string    `json:"uid"`
	Phone    string    `json:"phone"`
	Email    string    `json:"email"`
	Balance  string    `json:"balance"`
	Guest    bool      `json:"guest"`
	Fetched  time.Time `json:"fetched"`
}

// zhipuProfilePath returns the cache file location.
func zhipuProfilePath() string {
	return datadir.Path("zhipu_profile.json")
}

// SaveZhipuProfile stores the profile fetched after a login.
func SaveZhipuProfile(info *MemberInfo) error {
	if info == nil {
		return nil
	}
	p := zhipuProfile{
		Nickname: info.Nickname,
		Avatar:   info.Avatar,
		UID:      info.UID,
		Phone:    info.Phone,
		Email:    info.Email,
		Balance:  info.Balance,
		Guest:    info.Guest,
		Fetched:  time.Now(),
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	path := zhipuProfilePath()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// CachedZhipuProfile reads the cached profile (nil when there is none).
func CachedZhipuProfile() *zhipuProfile {
	data, err := os.ReadFile(zhipuProfilePath())
	if err != nil {
		return nil
	}
	var p zhipuProfile
	if err := json.Unmarshal(data, &p); err != nil {
		return nil
	}
	return &p
}

// mergeCachedZhipuProfile enriches the account info with the cached profile.
func mergeCachedZhipuProfile(acct *AccountInfo) {
	p := CachedZhipuProfile()
	if p == nil {
		return
	}
	if acct.Name == "" {
		acct.Name = p.Nickname
	}
	if acct.UID == "" {
		acct.UID = p.UID
	}
	if acct.Phone == "" {
		acct.Phone = p.Phone
	}
	if acct.Email == "" {
		acct.Email = p.Email
	}
	if acct.Avatar == "" {
		acct.Avatar = p.Avatar
	}
	if p.Balance != "" {
		acct.Note = joinNote(acct.Note, "积分余额 "+p.Balance)
	}
	if p.Guest {
		acct.Note = joinNote(acct.Note, "访客账号（无积分）")
	}
}

// joinNote joins two note fragments.
func joinNote(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	default:
		return a + " · " + b
	}
}

// RefreshZhipuProfile fetches the account profile once and caches it.
func RefreshZhipuProfile(token string) (*MemberInfo, error) {
	info, err := FetchMemberInfo(context.Background(), token)
	if err != nil {
		return nil, err
	}
	_ = SaveZhipuProfile(info)
	return info, nil
}
