package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	tr "github.com/router-for-me/CLIProxyAPI/v8/sdk/translator"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/translator/builtin"
)

var translators = builtin.Registry()

type modelWire struct {
	path               string
	format             tr.Format
	model              string
	original, outbound []byte
	state              any
}

func wireForModel(model string) modelWire {
	name := strings.ToLower(model)
	switch {
	case strings.Contains(name, "claude"), strings.HasPrefix(name, "phana"), name == "phanthy-pro", name == "phanthy-ultra":
		return modelWire{path: "/v1/messages", format: tr.FormatClaude, model: model}
	case strings.HasPrefix(name, "phano"), strings.HasPrefix(name, "gpt"):
		return modelWire{path: "/v1/responses", format: tr.FormatCodex, model: model}
	default:
		return modelWire{path: "/v1/chat/completions", format: tr.FormatOpenAI, model: model}
	}
}

func (w *modelWire) prepare(ctx context.Context, body []byte, stream bool) error {
	w.original, w.outbound = body, body
	if w.format == tr.FormatOpenAI {
		return nil
	}
	translated := translators.TranslateRequestEnvelope(ctx, tr.FormatOpenAI, w.format, tr.RequestEnvelope{
		Model: w.model, Stream: stream, Body: body, Format: tr.FormatOpenAI,
	})
	if translated.Err != nil {
		return translated.Err
	}
	var source, outbound map[string]json.RawMessage
	if err := json.Unmarshal(body, &source); err != nil {
		return err
	}
	if err := json.Unmarshal(translated.Body, &outbound); err != nil {
		return err
	}
	switch w.format {
	case tr.FormatClaude:
		// Do not send the Claude Code identity synthesized by the shared translator.
		delete(outbound, "metadata")
		if source["max_tokens"] == nil && source["max_completion_tokens"] == nil && source["reasoning_effort"] == nil {
			outbound["max_tokens"] = json.RawMessage("4096")
		}
	case tr.FormatCodex:
		// These Codex defaults are not part of a standard Responses request.
		delete(outbound, "include")
		if source["reasoning_effort"] == nil {
			delete(outbound, "reasoning")
		}
		if source["parallel_tool_calls"] == nil {
			delete(outbound, "parallel_tool_calls")
		}
		if bytes.Equal(outbound["instructions"], []byte(`""`)) {
			delete(outbound, "instructions")
		}
	}
	var err error
	w.outbound, err = json.Marshal(outbound)
	return err
}

func (w *modelWire) completion(ctx context.Context, payload []byte) []byte {
	if w.format == tr.FormatOpenAI {
		return payload
	}
	if w.format == tr.FormatCodex {
		// Standard Responses returns a bare response for non-stream requests.
		// The CPA Responses-to-Chat converter consumes a terminal event.
		var shape struct{ Type, Status string }
		if json.Unmarshal(payload, &shape) == nil && shape.Type == "" {
			kind := "response.completed"
			if shape.Status == "incomplete" {
				kind = "response.incomplete"
			}
			payload, _ = json.Marshal(map[string]any{"type": kind, "response": json.RawMessage(payload)})
		}
	}
	return translators.TranslateNonStream(ctx, w.format, tr.FormatOpenAI, w.model, w.original, w.outbound, payload, &w.state)
}

func (w *modelWire) streamChunk(ctx context.Context, line []byte) (frames [][]byte, terminal bool, err error) {
	if !bytes.HasPrefix(line, []byte("data:")) {
		return nil, false, nil
	}
	data := bytes.TrimSpace(line[len("data:"):])
	if bytes.Equal(data, []byte("[DONE]")) {
		if w.format != tr.FormatOpenAI {
			return nil, false, nil
		}
		return nil, true, nil
	}
	if w.format == tr.FormatOpenAI {
		return [][]byte{data}, false, nil
	}
	var event struct{ Type string }
	if json.Unmarshal(data, &event) != nil {
		return nil, false, errors.New("Phanthy returned an invalid stream event")
	}
	terminal = event.Type == "message_stop" || event.Type == "response.completed" || event.Type == "response.incomplete"
	if event.Type == "error" || event.Type == "response.failed" {
		return nil, false, errors.New("Phanthy reported a generation error")
	}
	return translators.TranslateStream(ctx, w.format, tr.FormatOpenAI, w.model, w.original, w.outbound, line, &w.state), terminal, nil
}

func scanSSE(body io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4096), 16<<20)
	return scanner
}

func readResponsesTerminal(body io.Reader) ([]byte, error) {
	scanner := scanSSE(io.LimitReader(body, 32<<20))
	for scanner.Scan() {
		line := scanner.Bytes()
		data, ok := bytes.CutPrefix(line, []byte("data:"))
		if !ok {
			continue
		}
		data = bytes.TrimSpace(data)
		var event struct{ Type string }
		if json.Unmarshal(data, &event) != nil {
			continue
		}
		switch event.Type {
		case "response.completed", "response.incomplete":
			return bytes.Clone(data), nil
		case "response.failed", "error":
			return nil, errors.New("Phanthy returned a generation failure")
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("Phanthy Responses stream ended without a result")
}
