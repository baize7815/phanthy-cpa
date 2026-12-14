package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const setupURL = "https://github.com/baize7815/phanthy-cpa#在-cpa-网页里授权"

var managedID = regexp.MustCompile(`^[a-f0-9]{32}$`)

type login struct {
	mu         sync.Mutex
	id         string
	expires    time.Time
	stdin      io.WriteCloser
	done       chan error
	cancel     context.CancelFunc
	message    string
	submitted  bool
	credential *credential
	auth       any
}

type launcher struct {
	pcl, stateDir, bin string
}

func launcherConfig() (launcher, error) {
	l := launcher{stateDir: os.Getenv("PHANTHY_CPA_STATE_DIR")}
	root := os.Getenv("PHANTHY_CPA_BRIDGE_DIR")
	if goruntime.GOOS != "linux" || !filepath.IsAbs(root) || !filepath.IsAbs(l.stateDir) {
		return l, errors.New("网页授权需要 Linux 上的 PCL，以及 PHANTHY_CPA_BRIDGE_DIR 和 PHANTHY_CPA_STATE_DIR。请从 Phanthy Bridge 侧栏打开部署说明。")
	}
	l.bin = filepath.Join(root, "bin")
	shim, err := os.Stat(filepath.Join(l.bin, "opencode"))
	if err != nil || !shim.Mode().IsRegular() || shim.Mode().Perm()&0111 == 0 {
		return l, errors.New("PHANTHY_CPA_BRIDGE_DIR 下找不到可执行的 bin/opencode。")
	}
	l.pcl, err = exec.LookPath("pcl")
	if err != nil {
		return l, errors.New("CPA 服务的 PATH 缺少 PCL。安装 phanthy-code-launcher@0.4.4 后重启 CPA。")
	}
	return l, nil
}

func randomHex(size int) (string, error) {
	b := make([]byte, size)
	_, err := rand.Read(b)
	return hex.EncodeToString(b), err
}

func (l launcher) command(ctx context.Context, id, operation string, c *credential) *exec.Cmd {
	cmd := exec.CommandContext(ctx, l.pcl, operation)
	isolateProcess(cmd)
	cmd.Env = append(os.Environ(),
		"DISPLAY=", "WAYLAND_DISPLAY=",
		"PATH="+l.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"PHANTHY_LAUNCHER_HOME="+filepath.Join(l.stateDir, id),
	)
	if c != nil {
		cmd.Env = append(cmd.Env, "PHANTHY_CPA_PORT="+strconv.Itoa(c.Port), "PHANTHY_CPA_KEY="+c.Key)
	}
	return cmd
}

func (r *runtime) startLogin() (any, error) {
	id, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	l, setupErr := launcherConfig()
	s := &login{id: id, expires: time.Now().Add(5 * time.Minute)}
	startResponse := func(state, link string) any {
		return map[string]any{"Provider": provider, "State": state, "URL": link, "ExpiresAt": s.expires}
	}
	if setupErr != nil {
		s.message = setupErr.Error()
		if err := r.addLogin(id, s); err != nil {
			return nil, err
		}
		return startResponse(id, setupURL), nil
	}
	if err := os.MkdirAll(filepath.Join(l.stateDir, id), 0700); err != nil {
		return nil, errors.New("无法创建 PCL 登录目录，请检查 CPA 服务的目录权限。")
	}
	ctx, cancel := context.WithDeadline(r.ctx, s.expires)
	s.cancel = cancel
	cmd := l.command(ctx, id, "login", nil)
	s.stdin, err = cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		s.stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cancel()
		s.stdin.Close()
		return nil, errors.New("启动 PCL 失败，请检查 CPA 服务的 Node.js 和 PCL 安装。")
	}
	s.done = make(chan error, 1)
	links := make(chan *url.URL, 1)
	r.active.Add(1)
	go func() {
		defer r.active.Done()
		scanner := bufio.NewScanner(out)
		for scanner.Scan() {
			if _, link, found := strings.Cut(scanner.Text(), "Open this URL to sign in: "); found {
				u, err := url.Parse(strings.TrimSpace(link))
				if err == nil && u.Scheme == "https" && u.Host == "code.phanthy.com" &&
					u.Path == "/oauth/authorize" && managedID.MatchString(u.Query().Get("state")) {
					select {
					case links <- u:
					default:
					}
				}
			}
		}
		s.done <- cmd.Wait()
	}()
	select {
	case u := <-links:
		state := u.Query().Get("state")
		if err := r.addLogin(state, s); err != nil {
			cancel()
			return nil, err
		}
		return startResponse(state, u.String()), nil
	case <-s.done:
	case <-ctx.Done():
	case <-time.After(10 * time.Second):
	}
	cancel()
	s.message = "PCL 启动后没有返回授权链接。请检查 CPA 服务的安装环境和 Phanthy 网络连通性。"
	if err := r.addLogin(id, s); err != nil {
		return nil, err
	}
	return startResponse(id, setupURL), nil
}

func (r *runtime) addLogin(state string, s *login) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.logins == nil {
		r.logins = make(map[string]*login)
	}
	for key, old := range r.logins {
		if time.Now().After(old.expires) {
			delete(r.logins, key)
		}
	}
	if len(r.logins) >= 20 {
		return errors.New("Too many active Phanthy login sessions")
	}
	r.logins[state] = s
	return nil
}

func (r *runtime) pollLogin(raw []byte) (any, error) {
	var req struct {
		State string
		Host  struct{ AuthDir string }
	}
	if json.Unmarshal(raw, &req) != nil || !managedID.MatchString(req.State) {
		return nil, errors.New("Invalid Phanthy login state")
	}
	r.mu.Lock()
	s := r.logins[req.State]
	r.mu.Unlock()
	result := func(status, message string, auth any) any {
		return map[string]any{"Status": status, "Message": message, "Auth": auth}
	}
	if s == nil || time.Now().After(s.expires) {
		return result("error", "Phanthy 登录已过期，请重新发起授权。", nil), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.auth != nil {
		return result("success", "Phanthy 账号已授权。", s.auth), nil
	}
	if s.message != "" {
		return result("error", s.message, nil), nil
	}
	if !s.submitted && req.Host.AuthDir != "" {
		cb := filepath.Join(req.Host.AuthDir, ".oauth-"+provider+"-"+req.State+".oauth")
		if data, err := os.ReadFile(cb); err == nil {
			var reply struct{ Code, State, Error string }
			if json.Unmarshal(data, &reply) != nil || reply.State != req.State ||
				reply.Code == "" || strings.ContainsAny(reply.Code, "\r\n#") || reply.Error != "" {
				s.message = "授权回填无效。请复制 Phanthy 成功页给出的完整授权结果。"
				s.cancel()
				return result("error", s.message, nil), nil
			}
			_ = os.Remove(cb)
			_, err := fmt.Fprintln(s.stdin, reply.Code+"#"+req.State)
			s.stdin.Close()
			if err != nil {
				s.message = "PCL 登录进程已关闭，请重新发起授权。"
				return result("error", s.message, nil), nil
			}
			s.submitted = true
		}
	}
	if s.credential == nil {
		select {
		case err := <-s.done:
			s.cancel()
			if err != nil || !s.submitted {
				s.message = "PCL 未能完成授权。请检查 Phanthy 套餐权限、网络和回填结果。"
				return result("error", s.message, nil), nil
			}
			c, err := createManagedCredential(s.id)
			if err != nil {
				return nil, err
			}
			s.credential = &c
		default:
			return result("pending", "在 Phanthy 网页完成授权后，将结果回填到 CPA 或 Phanthy Bridge 面板。", nil), nil
		}
	}
	c := *s.credential
	ctx, cancel := context.WithTimeout(r.ctx, 2*time.Second)
	defer cancel()
	if err := r.ensureBridge(ctx, c); err != nil {
		return result("pending", "已完成网页授权，正在等待 PCL 模型目录。", nil), nil
	}
	models, err := bridgeModels(ctx, c)
	if err != nil {
		return result("pending", "正在等待 PCL 返回模型目录。", nil), nil
	}
	c.Models = models
	storage, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	name := "phanthy-" + s.id + ".json"
	s.auth = map[string]any{
		"Provider": provider, "ID": name, "FileName": name, "Label": c.Label, "StorageJSON": storage,
		"Attributes":       map[string]string{"auth_provider": provider},
		"NextRefreshAfter": time.Now().Add(24 * time.Hour),
	}
	return result("success", "Phanthy 账号已授权。", s.auth), nil
}

func createManagedCredential(id string) (credential, error) {
	// Choose an available port. The bridge reports whether it can bind it.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return credential{}, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	key, err := randomHex(32)
	return credential{Type: provider, ManagedID: id, Label: "Phanthy " + id[:8], Port: port, Key: key}, err
}

func (r *runtime) ensureBridge(ctx context.Context, c credential) error {
	if !managedID.MatchString(c.ManagedID) {
		return errors.New("Phanthy managed account ID is invalid.")
	}
	r.mu.Lock()
	if !r.bridges[c.ManagedID] {
		l, err := launcherConfig()
		if err != nil {
			r.mu.Unlock()
			return err
		}
		cmd := l.command(r.ctx, c.ManagedID, "opencode", &c)
		if err := cmd.Start(); err != nil {
			r.mu.Unlock()
			return errors.New("PCL sidecar could not start.")
		}
		if r.bridges == nil {
			r.bridges = make(map[string]bool)
		}
		r.bridges[c.ManagedID] = true
		r.active.Add(1)
		go func() {
			defer r.active.Done()
			_ = cmd.Wait()
			r.mu.Lock()
			delete(r.bridges, c.ManagedID)
			r.mu.Unlock()
		}()
	}
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	for {
		if _, err := bridgeModels(ctx, c); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("PCL sidecar did not become ready. Check the account's CLI rights and the CPA server's PCL installation.")
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func bridgeModels(ctx context.Context, c credential) (map[string]string, error) {
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/v1/models", c.Port)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Key)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errors.New("PCL sidecar is unavailable")
	}
	var body struct{ Data []struct{ ID string } }
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return nil, err
	}
	models := make(map[string]string, len(body.Data))
	for _, m := range body.Data {
		if m.ID != "" {
			models["phanthy/"+m.ID] = m.ID
		}
	}
	if len(models) == 0 {
		return nil, errors.New("PCL sidecar has no compatible models")
	}
	return models, nil
}
