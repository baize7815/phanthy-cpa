package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestManagedLoginWithLauncher(t *testing.T) {
	const oauthState = "0123456789abcdef0123456789abcdef"
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	authDir := filepath.Join(root, "auths")
	for _, dir := range []string{bin, authDir} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, contents := range map[string]string{
		"opencode": "#!/bin/sh\nexit 0\n",
		"pcl": `#!/bin/sh
set -eu
case "$1" in
  login)
    echo 'Open this URL to sign in: https://code.phanthy.com/oauth/authorize?state=0123456789abcdef0123456789abcdef'
    read -r result
    test "$result" = 'fixture-code#0123456789abcdef0123456789abcdef'
    ;;
  opencode)
    exec python3 - <<'PY'
import http.server, os
class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.headers.get("Authorization") != "Bearer " + os.environ["PHANTHY_CPA_KEY"]:
            self.send_error(401)
            return
        self.send_response(200)
        self.end_headers()
        self.wfile.write(b'{"data":[{"id":"test-model"}]}')
http.server.HTTPServer(("127.0.0.1", int(os.environ["PHANTHY_CPA_PORT"])), Handler).serve_forever()
PY
    ;;
esac
`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(contents), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("PHANTHY_CPA_BRIDGE_DIR", root)
	t.Setenv("PHANTHY_CPA_STATE_DIR", filepath.Join(root, "state"))
	ctx, cancel := context.WithCancel(context.Background())
	r := &runtime{ctx: ctx, cancel: cancel}
	defer func() { cancel(); r.active.Wait() }()
	start, err := r.startLogin()
	if err != nil {
		t.Fatal(err)
	}
	if start.(map[string]any)["State"] != oauthState {
		t.Fatalf("unexpected OAuth start response: %v", start)
	}
	callback := filepath.Join(authDir, ".oauth-"+provider+"-"+oauthState+".oauth")
	data, _ := json.Marshal(map[string]string{"code": "fixture-code", "state": oauthState})
	if err := os.WriteFile(callback, data, 0600); err != nil {
		t.Fatal(err)
	}
	poll, _ := json.Marshal(map[string]any{"State": oauthState, "Host": map[string]string{"AuthDir": authDir}})
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		response, err := r.pollLogin(poll)
		if err != nil {
			t.Fatal(err)
		}
		result := response.(map[string]any)
		if result["Status"] == "error" {
			t.Fatal(result["Message"])
		}
		if result["Status"] == "success" {
			storage := result["Auth"].(map[string]any)["StorageJSON"].([]byte)
			var c credential
			if err := json.Unmarshal(storage, &c); err != nil || c.Models["phanthy/test-model"] != "test-model" {
				t.Fatal("model was not saved in the new auth record")
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("PCL authorization did not complete")
}
