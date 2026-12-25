package agentcore

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func sse(w http.ResponseWriter, parts ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, p := range parts {
		_, _ = io.WriteString(w, "data: "+p+"\n\n")
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
}

func TestStreamTextDeltas(t *testing.T) {
	var streamFlag any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		streamFlag = req["stream"]
		sse(w,
			`{"choices":[{"delta":{"role":"assistant"}}]}`,
			`{"choices":[{"delta":{"content":"Go "}}]}`,
			`{"choices":[{"delta":{"content":"语言"}}]}`,
			`{"choices":[{"finish_reason":"stop","delta":{}}]}`,
		)
	}))
	defer srv.Close()

	var got []string
	m := &DeepSeekModel{APIKey: "test", BaseURL: srv.URL, Client: srv.Client()}
	msg, err := m.ChatStream(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}, nil,
		func(s string) { got = append(got, s) })
	if err != nil {
		t.Fatalf("ChatStream 失败: %v", err)
	}
	if streamFlag != true {
		t.Errorf("请求体 stream 应为 true, 实际 %v", streamFlag)
	}
	if strings.Join(got, "") != "Go 语言" || msg.Content != "Go 语言" {
		t.Errorf("流式文本不对: deltas=%v content=%q", got, msg.Content)
	}
}

func TestStreamToolCallsFragments(t *testing.T) {
	calls := 0
	var lastBatch []ChatMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []ChatMessage `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		lastBatch = req.Messages
		calls++
		if calls == 1 {
			// 两个工具的 arguments 交错分片, id/name 只在首片
			sse(w,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"calculator","arguments":"{\"a\":"}}]}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"now","arguments":"{}"}}]}}]}`,
				`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"6,\"b\":7,\"op\":\"*\"}"}}]}}]}`,
				`{"choices":[{"finish_reason":"tool_calls","delta":{}}]}`,
			)
			return
		}
		sse(w, `{"choices":[{"delta":{"content":"答案是 42"}}]}`)
	}))
	defer srv.Close()

	var deltas []string
	m := &DeepSeekModel{APIKey: "test", BaseURL: srv.URL, Client: srv.Client()}
	s := NewSession(m, []Tool{Calculator{}, NowTool{}})
	s.Verbose = false
	s.SetStream(func(chunk string) { deltas = append(deltas, chunk) })

	answer, err := s.Ask(context.Background(), "6*7?")
	if err != nil {
		t.Fatalf("流式会话失败: %v", err)
	}
	if answer != "答案是 42" || strings.Join(deltas, "") != "答案是 42" {
		t.Errorf("回答不对: answer=%q deltas=%v", answer, deltas)
	}
	if calls != 2 {
		t.Fatalf("期望 2 次请求, 实际 %d", calls)
	}
	// 检查 tool_calls 分片是否拼回完整对象, 且 tool 消息与 ID 一一配对
	tcs := map[string]string{}
	for _, msg := range lastBatch {
		if msg.Role == "assistant" && len(msg.ToolCalls) > 0 {
			for _, tc := range msg.ToolCalls {
				tcs[tc.ID] = tc.Function.Name + "|" + tc.Function.Arguments
			}
		}
	}
	if tcs["call_a"] != `calculator|{"a":6,"b":7,"op":"*"}` || tcs["call_b"] != "now|{}" {
		t.Errorf("tool_calls 分片拼接不对: %+v", tcs)
	}
	var toolIDs []string
	for _, msg := range lastBatch {
		if msg.Role == "tool" {
			toolIDs = append(toolIDs, msg.ToolCallID)
		}
	}
	if strings.Join(toolIDs, ",") != "call_a,call_b" {
		t.Errorf("tool 消息配对不对: %v", toolIDs)
	}
}

func TestStreamRetryOn429BeforeBody(t *testing.T) {
	calls := 0
	var deltas []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"rate limit"}}`)
			return
		}
		sse(w, `{"choices":[{"delta":{"content":"重试成功"}}]}`)
	}))
	defer srv.Close()

	m := &DeepSeekModel{APIKey: "test", BaseURL: srv.URL, BaseDelay: 1 * time.Millisecond}
	msg, err := m.ChatStream(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}, nil,
		func(s string) { deltas = append(deltas, s) })
	if err != nil || msg.Content != "重试成功" {
		t.Fatalf("期望 429 后重试成功: msg=%+v err=%v", msg, err)
	}
	if calls != 2 || strings.Join(deltas, "") != "重试成功" {
		t.Errorf("重试次数或输出不对: calls=%d deltas=%v", calls, deltas)
	}
}

func TestStreamInterruptedNoRetry(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"半句\"}}]}\n\n")
		// 故意不发 [DONE], 模拟连接中断
	}))
	defer srv.Close()

	m := &DeepSeekModel{APIKey: "test", BaseURL: srv.URL, BaseDelay: 1 * time.Millisecond}
	_, err := m.ChatStream(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}, nil,
		func(string) {})
	if err == nil || !strings.Contains(err.Error(), "[DONE]") {
		t.Fatalf("期望未收到 [DONE] 的中断错误, 实际: %v", err)
	}
	if calls != 1 {
		t.Errorf("流中断不应重试(避免重复吐字), 实际请求 %d 次", calls)
	}
}

func TestStreamCommentAndMultilineData(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": heartbeat\n\n")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":")
		_, _ = io.WriteString(w, "{\"content\":\"多行事件\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	m := &DeepSeekModel{APIKey: "test", BaseURL: srv.URL, Client: srv.Client()}
	msg, err := m.ChatStream(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}, nil, nil)
	if err != nil || msg.Content != "多行事件" {
		t.Fatalf("心跳/多行 data 处理不对: msg=%+v err=%v", msg, err)
	}
}
