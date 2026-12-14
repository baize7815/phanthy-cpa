package main

import (
	"embed"
	"encoding/json"
	"net/http"
	"path"
	"strings"
)

//go:embed panel/index.html panel/panel.js
var panelFiles embed.FS

func management(method string, raw []byte) (any, error) {
	if method == "management.register" {
		return map[string]any{"resources": []map[string]string{
			{"Path": "/panel", "Menu": "Phanthy Bridge", "Description": "网页授权与 PCL 部署状态"},
			{"Path": "/panel.js"},
		}}, nil
	}
	var req struct{ Path, Method string }
	if err := json.Unmarshal(raw, &req); err != nil {
		return nil, err
	}
	headers := http.Header{
		"Cache-Control":           {"no-store"},
		"X-Content-Type-Options":  {"nosniff"},
		"Referrer-Policy":         {"no-referrer"},
		"Content-Security-Policy": {"default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'unsafe-inline'; base-uri 'none'; frame-ancestors 'self'; form-action 'none'"},
	}
	var name string
	if req.Method == http.MethodGet {
		switch path.Base(req.Path) {
		case "panel":
			name = "panel/index.html"
			headers.Set("Content-Type", "text/html; charset=utf-8")
		case "panel.js":
			name = "panel/panel.js"
			headers.Set("Content-Type", "application/javascript; charset=utf-8")
		}
	}
	if name == "" {
		return map[string]any{"StatusCode": 404}, nil
	}
	body, err := panelFiles.ReadFile(name)
	if err != nil {
		return nil, err
	}
	if name == "panel/index.html" {
		message := "PCL 已就绪，可以开始网页授权。"
		_, err := launcherConfig()
		if err != nil {
			message = err.Error()
		}
		body = []byte(strings.Replace(string(body), "<!--SETUP_STATUS-->", message, 1))
	}
	return map[string]any{"StatusCode": 200, "Headers": headers, "Body": body}, nil
}
