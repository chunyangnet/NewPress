package aieditor

import (
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"
)

func TestContentTextSupportedShapes(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
		invalid         bool
	}{
		{"absent", "", "", false},
		{"null", "null", "", false},
		{"empty string", `""`, "", false},
		{"string", `"正文"`, "正文", false},
		{"empty parts", `[]`, "", false},
		{"empty text", `[{"type":"text","text":""},{"type":"text"}]`, "", false},
		{"parts and unknown", `[{"type":"text","text":"前"},{"type":"image_url","text":"ignore"},{"type":"TEXT","text":"ignore"},{"type":"text","text":"后🌏"}]`, "前后🌏", false},
		{"unicode escapes", `[{"type":"text","text":"\u4f60\u597d "},{"type":"text","text":"\ud83c\udf0f e\u0301\n"}]`, "你好 🌏 e\u0301\n", false},
		{"object", `{}`, "", true},
		{"number", `42`, "", true},
		{"malformed", `[{"type":"text"`, "", true},
		{"invalid part", `["text"]`, "", true},
		{"invalid text", `[{"type":"text","text":42}]`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := contentText(json.RawMessage(tc.raw))
			if (err != nil) != tc.invalid || got != tc.want {
				t.Fatalf("text=%q error=%v; want %q invalid=%v", got, err, tc.want, tc.invalid)
			}
		})
	}
}

func contentTextFrame(t *testing.T, texts []string) string {
	t.Helper()
	parts := make([]map[string]string, len(texts))
	for i, text := range texts {
		parts[i] = map[string]string{"type": "text", "text": text}
	}
	data, err := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"index": 0, "message": map[string]any{"content": parts}, "finish_reason": "stop",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestContentTextPreservesOutputBoundary(t *testing.T) {
	for _, mediaType := range []string{"application/json", "text/event-stream"} {
		for _, extra := range []int{0, 1} {
			name := "exact limit"
			if extra != 0 {
				name = "over limit"
			}
			t.Run(mediaType+"/"+name, func(t *testing.T) {
				text := strings.Repeat("x", MaxOutputBytes-3+extra) + "文"
				body := contentTextFrame(t, []string{text[:len(text)-3], "文"})
				if mediaType == "text/event-stream" {
					body = textFrames(body)
				}
				client := fakeClient(t, 200, mediaType, body, nil)
				var received strings.Builder
				result, err := client.Stream(t.Context(), testConnection(), nil, 0, func(text string) error {
					received.WriteString(text)
					return nil
				})
				if extra == 0 {
					if err != nil || result.Text != text || received.String() != text {
						t.Fatalf("exact limit: text=%d delivered=%d error=%v", len(result.Text), received.Len(), err)
					}
					return
				}
				var known *Error
				if !errors.As(err, &known) || known.Code != "output_limit" || result.Text != "" || received.Len() != 0 {
					t.Fatalf("over limit: text=%d delivered=%d error=%v", len(result.Text), received.Len(), err)
				}
			})
		}
	}
}

func TestContentTextOverflowRetainsPreviousDelta(t *testing.T) {
	first := "已收到的正文"
	firstFrame := `{"choices":[{"delta":{"content":"` + first + `"}}]}`
	nextFrame := contentTextFrame(t, []string{strings.Repeat("x", MaxOutputBytes/2), strings.Repeat("y", MaxOutputBytes/2)})
	client := fakeClient(t, 200, "text/event-stream", textFrames(firstFrame, nextFrame), nil)
	var received strings.Builder
	result, err := client.Stream(t.Context(), testConnection(), nil, 0, func(text string) error {
		received.WriteString(text)
		return nil
	})
	var known *Error
	if !errors.As(err, &known) || known.Code != "output_limit" || result.Text != first || received.String() != first {
		t.Fatalf("partial text=%q delivered=%q error=%v", result.Text, received.String(), err)
	}
}

func TestContentTextFragmentedResponseAllocationBudget(t *testing.T) {
	const count = 8192
	piece := strings.Repeat("x", 32)
	parts := make([]string, count)
	for i := range parts {
		parts[i] = piece
	}
	frame := contentTextFrame(t, parts)
	want := strings.Repeat(piece, count)
	for _, mediaType := range []string{"application/json", "text/event-stream"} {
		t.Run(mediaType, func(t *testing.T) {
			body := frame
			if mediaType == "text/event-stream" {
				body = textFrames(frame)
			}
			client := fakeClient(t, 200, mediaType, body, nil)
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			result, err := client.Stream(t.Context(), testConnection(), nil, 0, nil)
			runtime.ReadMemStats(&after)
			if err != nil || result.Text != want {
				t.Fatalf("fragmented response: text=%d error=%v", len(result.Text), err)
			}
			allocated := after.TotalAlloc - before.TotalAlloc
			t.Logf("response=%d output=%d total allocated=%d bytes", len(body), len(result.Text), allocated)
			// Wide headroom for decoder and runtime changes, without admitting
			// the >1 GiB cumulative allocation from repeated prefix copies.
			if allocated > 64<<20 {
				t.Fatalf("bounded fragmented response allocated %d bytes, exceeding 64 MiB", allocated)
			}
		})
	}
}
