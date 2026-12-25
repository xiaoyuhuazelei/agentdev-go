package agentcore

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 用本地假服务器验证完整链路: 不消耗真实 API key, 也能确认协议写对了。
func TestAgentToolLoop(t *testing.T) {
	calls := 0
	var seenToolCount int
	var seenToolResult bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("请求路径不对: %s", r.URL.Path)
		}
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			t.Error("缺少 Authorization 头")
		}
		raw, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(raw, &req)
		if s, ok := req["tools"].([]any); ok {
			seenToolCount = len(s)
		}
		if msgs, ok := req["messages"].([]any); ok {
			for _, m := range msgs {
				if m.(map[string]any)["role"] == "tool" {
					seenToolResult = true
				}
			}
		}

		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"calculator","arguments":"{\"a\":123,\"b\":456,\"op\":\"*\"}"}}]}}]}`)
		} else {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"123 × 456 = 56088"}}]}`)
		}
	}))
	defer srv.Close()

	m := &DeepSeekModel{APIKey: "test-key", BaseURL: srv.URL, Client: srv.Client()}
	answer, err := AskOnce(context.Background(), m, []Tool{Calculator{}, NowTool{}}, "123 乘以 456 等于多少?")
	if err != nil {
		t.Fatalf("AskOnce 失败: %v", err)
	}
	if answer != "123 × 456 = 56088" {
		t.Errorf("回答不对: %q", answer)
	}
	if calls != 2 || seenToolCount != 2 || !seenToolResult {
		t.Errorf("链路不完整: calls=%d tools=%d toolResult=%v", calls, seenToolCount, seenToolResult)
	}
}

func TestSessionMemoryAcrossTurns(t *testing.T) {
	var batches [][]ChatMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []ChatMessage `json:"messages"`
		}
		_ = json.Unmarshal(raw, &req)
		batches = append(batches, req.Messages)
		w.Header().Set("Content-Type", "application/json")
		n := len(batches)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"回答`+string(rune('0'+n))+`"}}]}`)
	}))
	defer srv.Close()

	m := &DeepSeekModel{APIKey: "test", BaseURL: srv.URL, Client: srv.Client()}
	s := NewSession(m, []Tool{Calculator{}})
	s.Verbose = false

	if _, err := s.Ask(context.Background(), "第一题"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Ask(context.Background(), "第二题"); err != nil {
		t.Fatal(err)
	}
	if len(batches) != 2 {
		t.Fatalf("期望 2 次请求, 实际 %d", len(batches))
	}
	if !hasMessage(batches[1], "user", "第一题") || !hasMessage(batches[1], "assistant", "回答1") {
		t.Errorf("第二轮没有带上第一轮记忆: %+v", batches[1])
	}
	if !hasMessage(batches[1], "user", "第二题") {
		t.Error("第二轮没有带上当前问题")
	}

	s.Reset()
	if _, err := s.Ask(context.Background(), "新对话"); err != nil {
		t.Fatal(err)
	}
	last := batches[len(batches)-1]
	if len(last) != 2 || !hasMessage(last, "user", "新对话") {
		t.Errorf("Reset 后上下文没有清空: %+v", last)
	}
}

func TestToolCallPairingAndTrim(t *testing.T) {
	calls := 0
	var lastBatch []ChatMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Messages []ChatMessage `json:"messages"`
		}
		_ = json.Unmarshal(raw, &req)
		lastBatch = req.Messages
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"calculator","arguments":"{\"a\":6,\"b\":7,\"op\":\"*\"}"}}]}}]}`)
		} else {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"42"}}]}`)
		}
	}))
	defer srv.Close()

	m := &DeepSeekModel{APIKey: "test", BaseURL: srv.URL, Client: srv.Client()}
	s := NewSession(m, []Tool{Calculator{}})
	s.Verbose = false
	s.maxUserTurn = 1 // 强制触发 trim, 验证裁剪不会破坏配对

	answer, err := s.Ask(context.Background(), "6*7?")
	if err != nil || answer != "42" {
		t.Fatalf("第一轮失败: answer=%q err=%v", answer, err)
	}
	for i, msg := range lastBatch {
		if msg.Role == "assistant" && len(msg.ToolCalls) > 0 {
			if i+1 >= len(lastBatch) || lastBatch[i+1].Role != "tool" || lastBatch[i+1].ToolCallID != msg.ToolCalls[0].ID {
				t.Errorf("tool_calls 与 tool 消息配对被拆开: %+v", lastBatch)
			}
		}
	}
}

type recordingTool struct {
	calls int
}

func (t *recordingTool) Name() string           { return "risky_tool" }
func (t *recordingTool) Spec() map[string]any   { return map[string]any{"type": "function"} }
func (t *recordingTool) RequiresApproval() bool { return true }
func (t *recordingTool) Run(args map[string]any) (string, error) {
	t.calls++
	return "已执行", nil
}

func TestApprovalHook(t *testing.T) {
	for _, tc := range []struct {
		name        string
		approver    ApprovalFunc
		wantCalls   int
		wantContent string
	}{
		{"用户拒绝", func(string, map[string]any) (bool, error) { return false, nil }, 0, "用户拒绝"},
		{"用户同意", func(string, map[string]any) (bool, error) { return true, nil }, 1, "已执行"},
		{"未挂载确认器(默认拒绝)", nil, 0, "需要人工确认"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lastBatch []ChatMessage
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				var req struct {
					Messages []ChatMessage `json:"messages"`
				}
				_ = json.Unmarshal(raw, &req)
				lastBatch = req.Messages
				calls++
				w.Header().Set("Content-Type", "application/json")
				if calls == 1 {
					_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"risky_tool","arguments":"{}"}}]}}]}`)
				} else {
					_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"done"}}]}`)
				}
			}))
			defer srv.Close()

			rt := &recordingTool{}
			m := &DeepSeekModel{APIKey: "test", BaseURL: srv.URL, Client: srv.Client()}
			s := NewSession(m, []Tool{rt})
			s.Verbose = false
			s.SetApprover(tc.approver)

			if _, err := s.Ask(context.Background(), "做一件事"); err != nil {
				t.Fatal(err)
			}
			if rt.calls != tc.wantCalls {
				t.Errorf("工具执行次数: 期望 %d, 实际 %d", tc.wantCalls, rt.calls)
			}
			if !hasMessage(lastBatch, "tool", tc.wantContent) {
				t.Errorf("回传给模型的 tool 消息缺少 %q: %+v", tc.wantContent, lastBatch)
			}
		})
	}
}

func hasMessage(msgs []ChatMessage, role, content string) bool {
	for _, m := range msgs {
		if m.Role == role && strings.Contains(m.Content, content) {
			return true
		}
	}
	return false
}
