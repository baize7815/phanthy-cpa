package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"strconv"
	"time"
)

var managedID = regexp.MustCompile(`^[a-f0-9]{32}$`)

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
