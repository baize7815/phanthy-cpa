package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestNativeOAuthLifecycle(t *testing.T) {
	var authQuery url.Values
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch req.URL.Path {
		case "/oauth/token":
			_ = req.ParseForm()
			switch req.Form.Get("grant_type") {
			case "authorization_code":
				sum := sha256.Sum256([]byte(req.Form.Get("code_verifier")))
				if req.Form.Get("state") != authQuery.Get("state") || req.Form.Get("code") != "fixture" ||
					req.Form.Get("client_id") != oauthClientID || req.Form.Get("redirect_uri") != authQuery.Get("redirect_uri") ||
					base64.RawURLEncoding.EncodeToString(sum[:]) != authQuery.Get("code_challenge") {
					t.Error("incorrect OAuth exchange")
					w.WriteHeader(400)
					return
				}
				_, _ = w.Write([]byte(`{"access_token":"fixture-access","refresh_token":"fixture-refresh","expires_in":1800}`))
			case "refresh_token":
				if req.Form.Get("refresh_token") != "fixture-refresh" {
					t.Error("wrong refresh token")
				}
				_, _ = w.Write([]byte(`{"access_token":"renewed-access","refresh_token":"rotated-refresh","expires_in":1800}`))
			default:
				w.WriteHeader(400)
			}
		case "/api/oauth/profile":
			_, _ = w.Write([]byte(`{"account":{"uuid":"uid","display_name":"Fixture"},"organization":{"uuid":"org"}}`))
		case "/api/phanthy_code/models":
			_, _ = w.Write([]byte(`{"models":[{"id":"fixture-model"},{"id":"claude-fixture"}]}`))
		case "/v1/chat/completions":
			var data struct{ Model string }
			if json.NewDecoder(req.Body).Decode(&data) != nil || data.Model != "fixture-model" ||
				req.Header.Get("Authorization") != "Bearer fixture-access" {
				t.Error("incorrect inference request")
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer service.Close()
	r := &runtime{ctx: context.Background(), identityOrigin: service.URL}
	start, err := r.startLogin()
	if err != nil {
		t.Fatal(err)
	}
	loginURL, err := url.Parse(start.(map[string]any)["URL"].(string))
	if err != nil || loginURL.Path != "/oauth/authorize" {
		t.Fatalf("incorrect authorizer: %v", loginURL)
	}
	authQuery = loginURL.Query()
	state := authQuery.Get("state")
	dir := t.TempDir()
	poll, _ := json.Marshal(map[string]any{"State": state, "Host": map[string]string{"AuthDir": dir}})
	pending, err := r.pollLogin(poll)
	if err != nil || pending.(map[string]any)["Status"] != "pending" {
		t.Fatalf("expected pending until callback: %v %v", pending, err)
	}
	callback := filepath.Join(dir, ".oauth-"+provider+"-"+state+".oauth")
	body, _ := json.Marshal(map[string]string{"state": state, "code": "fixture"})
	if err := os.WriteFile(callback, body, 0600); err != nil {
		t.Fatal(err)
	}
	finished, err := r.pollLogin(poll)
	if err != nil || finished.(map[string]any)["Status"] != "success" {
		t.Fatalf("expected OAuth success: %v %v", finished, err)
	}
	auth := finished.(map[string]any)["Auth"].(map[string]any)
	storage := auth["StorageJSON"].([]byte)
	var c credential
	if err := json.Unmarshal(storage, &c); err != nil || !c.valid() || len(c.Models) != 2 {
		t.Fatal("incorrect persisted model mapping")
	}
	old := c
	old.CatalogVersion = 0
	old.Models = map[string]string{"phanthy/fixture-model": "fixture-model"}
	oldStorage, _ := json.Marshal(old)
	discovery, _ := json.Marshal(map[string]any{"StorageJSON": oldStorage})
	resolved, err := r.modelsForAuth(discovery)
	if err != nil {
		t.Fatal(err)
	}
	catalog := resolved.(map[string]any)
	if len(catalog["Models"].([]map[string]string)) != 2 || catalog["AuthUpdate"] == nil {
		t.Fatal("existing accounts should refresh the old filtered catalog")
	}
	request, _ := json.Marshal(map[string]any{"StorageJSON": storage, "Model": "phanthy/fixture-model", "Payload": []byte(`{"model":"phanthy/fixture-model","messages":[]}`)})
	if _, err := execute(r, request, false); err != nil {
		t.Fatal(err)
	}
	refresh, _ := json.Marshal(map[string]any{"AuthID": auth["ID"], "StorageJSON": storage})
	updated, err := r.refreshAuth(refresh)
	if err != nil {
		t.Fatal(err)
	}
	refreshed := updated.(map[string]any)["Auth"].(map[string]any)
	if err := json.Unmarshal(refreshed["StorageJSON"].([]byte), &c); err != nil ||
		c.Refresh != "rotated-refresh" || c.Token != "renewed-access" || refreshed["ID"] != auth["ID"] {
		t.Fatal("refresh must replace credentials on the same account")
	}
}
