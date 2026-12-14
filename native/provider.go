package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const provider = "phanthy-bridge"

var version = "0.2.4"
var bridgeKey = regexp.MustCompile(`^[A-Za-z0-9_-]{32,}$`)

var client = &http.Client{
	Transport: &http.Transport{
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		ResponseHeaderTimeout: 120 * time.Second,
		IdleConnTimeout:       60 * time.Second,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type rpcError struct {
	Code              string `json:"code"`
	Message           string `json:"message"`
	HTTPStatus        int    `json:"http_status"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
}

func (err *rpcError) Error() string { return err.Message }

type envelope struct {
	OK     bool      `json:"ok"`
	Result any       `json:"result,omitempty"`
	Error  *rpcError `json:"error,omitempty"`
}

type credential struct {
	Type           string            `json:"type"`
	Label          string            `json:"label"`
	Port           int               `json:"bridge_port"`
	Key            string            `json:"bridge_key"`
	Models         map[string]string `json:"models"`
	Disabled       bool              `json:"disabled"`
	ManagedID      string            `json:"managed_id,omitempty"`
	AccountID      string            `json:"account_id,omitempty"`
	Token          string            `json:"access_token,omitempty"`
	Refresh        string            `json:"refresh_token,omitempty"`
	ExpiresAt      time.Time         `json:"expires_at,omitempty"`
	CatalogVersion int               `json:"catalog_version,omitempty"`
}

func (c credential) valid() bool {
	if c.Type != provider || len(c.Models) == 0 {
		return false
	}
	if c.Token != "" {
		return managedID.MatchString(c.AccountID) && !c.ExpiresAt.IsZero() && !strings.ContainsAny(c.Token+c.Refresh, "\r\n")
	}
	return c.Port >= 1024 && c.Port <= 65535 && bridgeKey.MatchString(c.Key)
}

func (c credential) nextRefresh() time.Time {
	if c.Refresh == "" {
		return time.Now().Add(24 * time.Hour)
	}
	lead := min(2*time.Minute, time.Until(c.ExpiresAt)/4)
	return c.ExpiresAt.Add(-max(0, lead))
}

func authData(name string, c credential, raw []byte) map[string]any {
	return map[string]any{
		"Provider": provider, "ID": name, "FileName": name, "Label": c.Label,
		"Disabled": c.Disabled, "StorageJSON": raw,
		"Attributes":       map[string]string{"auth_provider": provider},
		"NextRefreshAfter": c.nextRefresh(),
	}
}

func registration() any {
	return map[string]any{
		"schema_version": 11,
		"metadata": map[string]any{
			"Name": "Phanthy Bridge", "Version": version, "Author": "baize7815",
			"GitHubRepository": "https://github.com/baize7815/phanthy-cpa",
		},
		"capabilities": map[string]any{
			"auth_provider": true, "model_provider": true, "executor": true,
			"management_api":          true,
			"executor_model_scope":    "oauth",
			"executor_input_formats":  []string{"chat-completions"},
			"executor_output_formats": []string{"chat-completions"},
		},
	}
}

func handle(r *runtime, method string, raw []byte) (any, error) {
	switch method {
	case "executor.identifier", "auth.identifier":
		return map[string]any{"identifier": provider}, nil
	case "auth.parse":
		return parseAuth(raw)
	case "auth.refresh":
		return r.refreshAuth(raw)
	case "auth.login.start":
		return r.startLogin()
	case "auth.login.poll":
		return r.pollLogin(raw)
	case "management.register", "management.handle":
		return management(method, raw)
	case "model.static":
		return map[string]any{"Provider": provider}, nil
	case "model.for_auth":
		return r.modelsForAuth(raw)
	case "executor.execute", "executor.execute_stream":
		return execute(r, raw, method == "executor.execute_stream")
	default:
		return nil, &rpcError{"unsupported_method", "This operation is unavailable for Phanthy Bridge.", 501, 0}
	}
}

func parseAuth(raw []byte) (any, error) {
	var request struct {
		FileName string
		RawJSON  []byte
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return nil, errors.New("CPA supplied an invalid auth parse request")
	}
	var c credential
	if err := json.Unmarshal(request.RawJSON, &c); err != nil || c.Type != provider {
		return map[string]any{"Handled": false}, nil
	}
	if !c.valid() {
		return nil, errors.New("invalid Phanthy credential")
	}
	for alias, model := range c.Models {
		if alias == "" || model == "" || strings.TrimSpace(alias) != alias || strings.TrimSpace(model) != model {
			return nil, errors.New("invalid model alias or PCL model ID")
		}
	}
	name := filepath.Base(request.FileName)
	if name == "." || name == "" {
		return nil, errors.New("Phanthy Bridge needs an auth file name")
	}
	if c.Label == "" {
		c.Label = strings.TrimSuffix(name, ".json")
	}
	return map[string]any{
		"Handled": true,
		"Auth":    authData(name, c, request.RawJSON),
	}, nil
}

func (r *runtime) modelsForAuth(raw []byte) (any, error) {
	var request struct {
		StorageJSON []byte
		AuthID      string
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return nil, errors.New("CPA supplied an invalid model discovery request")
	}
	models := make([]map[string]string, 0)
	reply := map[string]any{"Provider": provider}
	var c credential
	if json.Unmarshal(request.StorageJSON, &c) == nil && c.valid() {
		if c.Token != "" && c.CatalogVersion < catalogVersion && time.Now().Before(c.ExpiresAt) {
			ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
			err := r.discoverModels(ctx, &c)
			cancel()
			if err == nil {
				updated, _ := json.Marshal(c)
				reply["AuthUpdate"] = map[string]any{"StorageJSON": updated}
			}
		}
		for alias := range c.Models {
			models = append(models, map[string]string{
				"ID": alias, "Name": alias, "Object": "model", "OwnedBy": provider, "Type": provider,
			})
		}
	}
	reply["Models"] = models
	return reply, nil
}

func execute(r *runtime, raw []byte, stream bool) (any, error) {
	var request struct {
		Model       string
		Payload     []byte
		StorageJSON []byte
		StreamID    string `json:"stream_id"`
		CallbackID  string `json:"host_callback_id"`
	}
	if err := json.Unmarshal(raw, &request); err != nil {
		return nil, &rpcError{"invalid_request", "CPA supplied an invalid chat request.", 400, 0}
	}
	var c credential
	if json.Unmarshal(request.StorageJSON, &c) != nil || !c.valid() {
		return nil, &rpcError{"auth_error", "Phanthy Bridge credential is missing or invalid.", 401, 0}
	}
	model := c.Models[request.Model]
	if model == "" {
		return nil, &rpcError{"model_not_found", "This model is unavailable for the selected bridge account.", 404, 0}
	}
	var body map[string]json.RawMessage
	if json.Unmarshal(request.Payload, &body) != nil || body == nil {
		return nil, &rpcError{"invalid_request", "Expected a Chat Completions JSON payload.", 400, 0}
	}
	body["model"], _ = json.Marshal(model)
	body["stream"], _ = json.Marshal(stream)
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	if stream && request.StreamID == "" {
		return nil, errors.New("CPA supplied no stream ID")
	}
	ctx, cancel := context.WithCancel(r.ctx)
	if request.CallbackID != "" {
		r.active.Add(1)
		go r.watchRequest(ctx, cancel, request.CallbackID)
	}
	if c.Token == "" && c.ManagedID != "" {
		if err := r.ensureBridge(ctx, c); err != nil {
			cancel()
			return nil, &rpcError{"bridge_unavailable", err.Error(), 502, 0}
		}
	}
	wire := modelWire{path: "/v1/chat/completions", format: "openai", model: model}
	if c.Token != "" {
		wire = wireForModel(model)
	}
	if err := wire.prepare(ctx, payload, stream); err != nil {
		cancel()
		return nil, &rpcError{"invalid_request", err.Error(), 400, 0}
	}
	endpoint := r.origin() + wire.path
	if c.Token == "" {
		endpoint = fmt.Sprintf("http://127.0.0.1:%d/v1/chat/completions", c.Port)
	}
	httpRequest, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(wire.outbound))
	if err != nil {
		cancel()
		return nil, err
	}
	if c.Token != "" {
		setPhanthyHeaders(httpRequest, c.Token)
		if wire.path == "/v1/messages" {
			httpRequest.Header.Set("Anthropic-Version", "2023-06-01")
		}
	} else {
		httpRequest.Header.Set("Authorization", "Bearer "+c.Key)
	}
	httpRequest.Header.Set("Content-Type", "application/json")
	if stream {
		httpRequest.Header.Set("Accept", "text/event-stream")
	} else {
		httpRequest.Header.Set("Accept", "application/json")
	}
	response, err := client.Do(httpRequest)
	if err != nil {
		cancel()
		return nil, &rpcError{"phanthy_unavailable", "Phanthy 模型服务未响应，请检查 CPA 服务器的网络。", 502, 0}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		failure := phanthyModelError(response, wire.path)
		response.Body.Close()
		cancel()
		return nil, failure
	}
	if stream {
		if !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
			response.Body.Close()
			cancel()
			return nil, &rpcError{"invalid_stream", "Phanthy bridge did not return an event stream.", 502, 0}
		}
		r.active.Add(1)
		go func() {
			defer r.active.Done()
			defer cancel()
			defer response.Body.Close()
			r.forwardStream(ctx, response.Body, request.StreamID, &wire)
		}()
		return map[string]any{"headers": http.Header{"Content-Type": {"text/event-stream"}}}, nil
	}
	defer cancel()
	defer response.Body.Close()
	var result []byte
	if wire.path == "/v1/responses" && strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		result, err = readResponsesTerminal(response.Body)
	} else {
		result, err = io.ReadAll(io.LimitReader(response.Body, 32<<20))
	}
	if err != nil || !json.Valid(result) {
		return nil, &rpcError{"invalid_response", "Phanthy bridge did not return a complete JSON response.", 502, 0}
	}
	result = wire.completion(ctx, result)
	if !json.Valid(result) {
		return nil, &rpcError{"invalid_response", "Phanthy 返回的模型响应格式无法转换。", 502, 0}
	}
	return map[string]any{"Payload": result, "Headers": http.Header{"Content-Type": {"application/json"}}}, nil
}

func (r *runtime) watchRequest(ctx context.Context, cancel context.CancelFunc, id string) {
	defer r.active.Done()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			var result struct{ Done bool }
			if err := r.callHost("host.context.done", map[string]string{"host_callback_id": id}, &result); err != nil || result.Done {
				cancel()
				return
			}
		}
	}
}

func (r *runtime) forwardStream(ctx context.Context, body io.Reader, streamID string, wire *modelWire) {
	closeArgs := map[string]any{"stream_id": streamID}
	defer func() { _ = r.callHost("host.stream.close", closeArgs, nil) }()
	scanner := scanSSE(body)
	emit := func(payload []byte) error {
		frame := append([]byte("data: "), payload...)
		frame = append(frame, '\n', '\n')
		return r.callHost("host.stream.emit", map[string]any{"stream_id": streamID, "payload": frame}, nil)
	}
	for scanner.Scan() {
		frames, terminal, err := wire.streamChunk(ctx, scanner.Bytes())
		if err != nil {
			closeArgs["error"] = err.Error()
			return
		}
		for _, frame := range frames {
			if err := emit(frame); err != nil {
				return
			}
		}
		if terminal {
			_ = emit([]byte("[DONE]"))
			return
		}
	}
	if ctx.Err() == nil {
		closeArgs["error"] = "Phanthy stream ended without a completion marker."
	}
}
