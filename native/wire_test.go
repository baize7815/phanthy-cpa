package main

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
)

func TestModelProtocols(t *testing.T) {
	for _, tc := range []struct {
		model, path, requestKey, reply string
	}{
		{"glm-5.4", "/v1/chat/completions", "messages", `{"choices":[{"message":{"content":"ok"}}]}`},
		{"Phana-5.5o", "/v1/messages", "messages", `{"id":"msg_1","type":"message","role":"assistant","model":"Phana-5.5o","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`},
		{"Phano-6.2s", "/v1/responses", "input", `{"id":"resp_1","object":"response","status":"completed","model":"Phano-6.2s","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`},
	} {
		t.Run(tc.model, func(t *testing.T) {
			wire := wireForModel(tc.model)
			if wire.path != tc.path {
				t.Fatalf("got %q, want %q", wire.path, tc.path)
			}
			body, _ := json.Marshal(map[string]any{"model": tc.model, "messages": []map[string]string{{"role": "user", "content": "hello"}}, "max_tokens": 64})
			if err := wire.prepare(context.Background(), body, false); err != nil {
				t.Fatal(err)
			}
			var request map[string]json.RawMessage
			if json.Unmarshal(wire.outbound, &request) != nil || !bytes.Contains(request[tc.requestKey], []byte("hello")) {
				t.Fatalf("invalid upstream request: %s", wire.outbound)
			}
			result := wire.completion(context.Background(), []byte(tc.reply))
			if !json.Valid(result) || !bytes.Contains(result, []byte(`"content":"ok"`)) {
				t.Fatalf("invalid converted completion: %s", result)
			}
		})
	}
}

func TestTranslatedStreamEndsWithProviderEvent(t *testing.T) {
	cases := []struct {
		model string
		lines []string
	}{
		{"Phana-5.5o", []string{
			`data: {"type":"message_start","message":{"id":"msg_a","model":"Phana-5.5o","usage":{"input_tokens":1}}}`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`,
			`data: {"type":"message_stop"}`,
		}},
		{"Phano-6.2s", []string{
			`data: {"type":"response.created","response":{"id":"resp_a","model":"Phano-6.2s","created_at":1}}`,
			`data: {"type":"response.output_text.delta","delta":"ok"}`,
			`data: {"type":"response.completed","response":{"id":"resp_a","status":"completed","output":[]}}`,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			wire := wireForModel(tc.model)
			body := []byte(`{"messages":[{"role":"user","content":"test"}]}`)
			if err := wire.prepare(context.Background(), body, true); err != nil {
				t.Fatal(err)
			}
			var got []byte
			for i, line := range tc.lines {
				frames, last, err := wire.streamChunk(context.Background(), []byte(line))
				if err != nil || last != (i == len(tc.lines)-1) {
					t.Fatalf("unexpected stream termination or error: %t %v", last, err)
				}
				for _, frame := range frames {
					if !json.Valid(frame) {
						t.Fatalf("bad completion chunk: %q", frame)
					}
					got = append(got, frame...)
				}
			}
			if !bytes.Contains(got, []byte(`"content":"ok"`)) {
				t.Fatalf("lost streamed text: %s", got)
			}
		})
	}
}
