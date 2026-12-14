package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	phanthyOrigin  = "https://code.phanthy.com"
	oauthClientID  = "phanthy-code-cli"
	oauthScope     = "user:profile user:inference"
	catalogVersion = 2
)

type login struct {
	mu                 sync.Mutex
	verifier, redirect string
	expires            time.Time
	account            credential
	result             any
	failure            string
}

func (r *runtime) origin() string {
	if r.identityOrigin != "" {
		return r.identityOrigin
	}
	return phanthyOrigin
}

func (r *runtime) startLogin() (any, error) {
	state, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	verifier, err := randomHex(32)
	if err != nil {
		return nil, err
	}
	// Phanthy allows loopback redirects. CPA accepts the full redirect URL
	// from the user's browser, including when the host is remote.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("无法分配 Phanthy OAuth 回调端口。")
	}
	redirect := "http://" + listener.Addr().String() + "/oauth/callback"
	_ = listener.Close()
	s := &login{verifier: verifier, redirect: redirect, expires: time.Now().Add(5 * time.Minute)}
	sum := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"code": {"true"}, "client_id": {oauthClientID}, "response_type": {"code"},
		"redirect_uri": {redirect}, "scope": {oauthScope}, "state": {state},
		"code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])},
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.logins == nil {
		r.logins = make(map[string]*login)
	}
	for key, previous := range r.logins {
		if time.Now().After(previous.expires) {
			delete(r.logins, key)
		}
	}
	if len(r.logins) >= 20 {
		return nil, errors.New("当前 Phanthy 授权会话过多，请稍后重试。")
	}
	r.logins[state] = s
	return map[string]any{"Provider": provider, "URL": r.origin() + "/oauth/authorize?" + query.Encode(), "State": state, "ExpiresAt": s.expires}, nil
}

func loginResult(status, message string, auth any) any {
	return map[string]any{"Status": status, "Message": message, "Auth": auth}
}

func (r *runtime) pollLogin(raw []byte) (any, error) {
	var req struct {
		State string
		Host  struct{ AuthDir string }
	}
	if json.Unmarshal(raw, &req) != nil || !managedID.MatchString(req.State) {
		return nil, errors.New("Invalid Phanthy OAuth state")
	}
	r.mu.Lock()
	s := r.logins[req.State]
	r.mu.Unlock()
	if s == nil || time.Now().After(s.expires) {
		return loginResult("error", "Phanthy 授权会话已过期，请重新登录。", nil), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.result != nil {
		return s.result, nil
	}
	if s.failure != "" {
		return loginResult("error", s.failure, nil), nil
	}
	ctx, cancel := context.WithTimeout(r.ctx, 15*time.Second)
	defer cancel()
	if s.account.Token == "" {
		if req.Host.AuthDir == "" {
			return loginResult("error", "CPA 没有提供授权回填目录。", nil), nil
		}
		cb := filepath.Join(req.Host.AuthDir, ".oauth-"+provider+"-"+req.State+".oauth")
		raw, err := os.ReadFile(cb)
		if errors.Is(err, os.ErrNotExist) {
			return loginResult("pending", "完成 Phanthy 网页登录后，请粘贴浏览器地址栏里的完整回调 URL。", nil), nil
		}
		if err != nil {
			return nil, errors.New("CPA 无法读取 Phanthy 授权回填。")
		}
		var reply struct{ Code, State, Error string }
		if json.Unmarshal(raw, &reply) != nil || reply.State != req.State || reply.Code == "" ||
			reply.Error != "" || len(reply.Code) > 4096 || strings.ContainsAny(reply.Code, "\r\n") {
			s.failure = "授权被拒绝或回填与当前会话不匹配，请重新授权。"
			_ = os.Remove(cb)
			return loginResult("error", s.failure, nil), nil
		}
		if err := os.Remove(cb); err != nil {
			return nil, errors.New("CPA 无法消费 Phanthy 授权回填。")
		}
		token, err := r.exchange(ctx, url.Values{
			"grant_type": {"authorization_code"}, "code": {reply.Code}, "client_id": {oauthClientID},
			"redirect_uri": {s.redirect}, "code_verifier": {s.verifier}, "state": {req.State},
		})
		s.verifier = ""
		if err != nil {
			s.failure = err.Error()
			return loginResult("error", s.failure, nil), nil
		}
		s.account = credential{Type: provider}
		token.apply(&s.account)
	}
	account := s.account
	if err := r.discoverAccount(ctx, &account); err != nil {
		s.failure = err.Error()
		return loginResult("error", s.failure, nil), nil
	}
	storage, err := json.Marshal(account)
	if err != nil {
		return nil, err
	}
	name := "phanthy-" + account.AccountID + ".json"
	s.result = loginResult("success", "Phanthy 账号已授权。", authData(name, account, storage))
	s.account = credential{}
	return s.result, nil
}

type oauthToken struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	ExpiresIn int64  `json:"expires_in"`
}

func (t oauthToken) apply(c *credential) {
	c.Token = t.Access
	if t.Refresh != "" {
		c.Refresh = t.Refresh
	}
	c.ExpiresAt = time.Now().Add(time.Duration(t.ExpiresIn) * time.Second)
}

func setPhanthyHeaders(req *http.Request, token string) {
	req.Header.Set("User-Agent", "phanthy-cpa/"+version)
	req.Header.Set("X-Phanthy-Product", "phanthy_code")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
}

func (r *runtime) exchange(ctx context.Context, form url.Values) (oauthToken, error) {
	var token oauthToken
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.origin()+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		return token, err
	}
	setPhanthyHeaders(req, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := readPhanthyJSON(req, &token, "Phanthy 令牌交换"); err != nil {
		return token, err
	}
	if token.Access == "" || token.ExpiresIn <= 0 || token.ExpiresIn > 31*24*3600 ||
		strings.ContainsAny(token.Access+token.Refresh, "\r\n") {
		return token, errors.New("Phanthy 返回的 OAuth 凭证无效。")
	}
	return token, nil
}

func readPhanthyJSON(req *http.Request, dst any, operation string) error {
	response, err := client.Do(req)
	if err != nil {
		return &rpcError{"phanthy_network", operation + "未能连接 Phanthy，请检查 CPA 服务器的网络。", 502, 0}
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		retry, _ := strconv.Atoi(response.Header.Get("Retry-After"))
		status := response.StatusCode
		if status < 400 {
			status = 502
		}
		return &rpcError{"phanthy_rejected", fmt.Sprintf("%s失败（HTTP %d）。请检查 Phanthy 账号权限与 CLI 套餐。", operation, response.StatusCode), status, retry}
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(dst); err != nil {
		return &rpcError{"phanthy_invalid_response", operation + "返回异常。", 502, 0}
	}
	return nil
}

func (r *runtime) discoverAccount(ctx context.Context, c *credential) error {
	var profile struct {
		Account struct {
			UUID        string
			DisplayName string `json:"display_name"`
		}
		Organization struct{ UUID string }
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.origin()+"/api/oauth/profile", nil)
	if err != nil {
		return err
	}
	setPhanthyHeaders(req, c.Token)
	if err := readPhanthyJSON(req, &profile, "Phanthy 账号查询"); err != nil {
		return err
	}
	if profile.Account.UUID == "" {
		return errors.New("Phanthy 未返回可识别的账号，无法安全保存授权。")
	}
	sum := sha256.Sum256([]byte(profile.Account.UUID + "\x00" + profile.Organization.UUID))
	c.AccountID = hex.EncodeToString(sum[:16])
	c.Label = "Phanthy " + strings.TrimSpace(profile.Account.DisplayName)
	if c.Label == "Phanthy " {
		c.Label += c.AccountID[:8]
	}
	return r.discoverModels(ctx, c)
}

func (r *runtime) discoverModels(ctx context.Context, c *credential) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.origin()+"/api/phanthy_code/models", nil)
	if err != nil {
		return err
	}
	setPhanthyHeaders(req, c.Token)
	var catalog struct{ Models []struct{ ID string } }
	if err := readPhanthyJSON(req, &catalog, "Phanthy 模型目录"); err != nil {
		return err
	}
	models := make(map[string]string)
	for _, item := range catalog.Models {
		id := strings.TrimSpace(item.ID)
		if id != "" {
			models["phanthy/"+id] = id
		}
	}
	if len(models) == 0 {
		return errors.New("账号已授权，但 Phanthy 未返回可用模型。")
	}
	c.Models = models
	c.CatalogVersion = catalogVersion
	return nil
}

func (r *runtime) refreshAuth(raw []byte) (any, error) {
	var req struct {
		AuthID      string
		StorageJSON []byte
	}
	var c credential
	if json.Unmarshal(raw, &req) != nil || json.Unmarshal(req.StorageJSON, &c) != nil || !c.valid() {
		return nil, errors.New("Invalid Phanthy credential")
	}
	if c.Token == "" {
		return map[string]any{"NextRefreshAfter": time.Now().Add(24 * time.Hour)}, nil
	}
	if c.Refresh == "" {
		return nil, &rpcError{"login_required", "Phanthy 未提供续期令牌，请重新网页授权。", 401, 0}
	}
	ctx, cancel := context.WithTimeout(r.ctx, 15*time.Second)
	defer cancel()
	token, err := r.exchange(ctx, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {c.Refresh}, "client_id": {oauthClientID}, "scope": {oauthScope},
	})
	if err != nil {
		return nil, err
	}
	token.apply(&c)
	// Refreshing the catalog is best effort once a rotating refresh token has
	// been redeemed. Always return the new credentials to CPA for persistence.
	modelCtx, modelCancel := context.WithTimeout(r.ctx, 5*time.Second)
	_ = r.discoverModels(modelCtx, &c)
	modelCancel()
	storage, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	return map[string]any{"Auth": authData(req.AuthID, c, storage), "NextRefreshAfter": c.nextRefresh()}, nil
}
