package agentcore

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// cancelTool 在第一次执行时取消外部 ctx, 模拟用户按 Ctrl+C
type cancelTool struct {
	cancel context.CancelFunc
	ran    int
}

func (c *cancelTool) Name() string           { return "slow_tool" }
func (c *cancelTool) Spec() map[string]any   { return map[string]any{"type": "function"} }
func (c *cancelTool) RequiresApproval() bool { return false }
func (c *cancelTool) Run(map[string]any) (string, error) {
	c.ran++
	return "", context.Canceled
}
func (c *cancelTool) RunContext(ctx context.Context, _ map[string]any) (string, error) {
	c.ran++
	c.cancel()
	return "", ctx.Err()
}

func TestAskInterruptFillsPendingToolCalls(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			// 一次返回两个并行 tool_call: 第一个执行时取消, 第二个不该再执行
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[`+
				`{"id":"c1","type":"function","function":{"name":"slow_tool","arguments":"{}"}},`+
				`{"id":"c2","type":"function","function":{"name":"slow_tool","arguments":"{}"}}]}}]}`)
			return
		}
		_, _ = io.WriteString(w, textReply("不该走到第二轮"))
	}))
	defer srv.Close()

	store := NewFileStore(filepath.Join(t.TempDir(), "history.jsonl"))
	ctx, cancel := context.WithCancel(context.Background())
	tool := &cancelTool{cancel: cancel}
	m := &DeepSeekModel{APIKey: "t", BaseURL: srv.URL, Client: srv.Client()}
	s := NewSession(m, []Tool{tool})
	s.Verbose = false
	if err := s.SetStore(store); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Ask(ctx, "跑两个慢工具"); !errors.Is(err, context.Canceled) {
		t.Fatalf("期望 context.Canceled, 实际: %v", err)
	}
	if tool.ran != 1 {
		t.Errorf("中断后不应继续执行剩余工具, 实际执行 %d 次", tool.ran)
	}
	if calls != 1 {
		t.Errorf("中断后不应再请求模型, 实际请求 %d 次", calls)
	}

	msgs := s.Messages()
	if msgs[len(msgs)-1].Role != "assistant" || msgs[len(msgs)-1].Content != InterruptedNotice {
		t.Fatalf("末尾应带中断标记: %+v", msgs[len(msgs)-1])
	}
	if err := validatePairing(msgs); err != nil {
		t.Fatalf("中断后上下文配对破损: %v", err)
	}
	var toolMsgs []ChatMessage
	for _, m := range msgs {
		if m.Role == "tool" {
			toolMsgs = append(toolMsgs, m)
		}
	}
	if len(toolMsgs) != 2 {
		t.Fatalf("应补齐两条 tool 消息, 实际 %d", len(toolMsgs))
	}
	if toolMsgs[0].ToolCallID != "c1" || !strings.Contains(toolMsgs[0].Content, "工具报错") {
		t.Errorf("第一个工具结果不对: %+v", toolMsgs[0])
	}
	if toolMsgs[1].ToolCallID != "c2" || toolMsgs[1].Content != interruptedObservation {
		t.Errorf("第二个工具应补中断占位: %+v", toolMsgs[1])
	}

	// 落盘后还能被下次启动加载(Load 内部会再校验一次配对)
	saved, err := store.Load()
	if err != nil {
		t.Fatalf("中断现场存档加载失败: %v", err)
	}
	if len(saved) != len(msgs) {
		t.Errorf("存档条数不符: %d != %d", len(saved), len(msgs))
	}
}

func TestAskInterruptWhileWaitingModel(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release // 挂住请求, 直到测试结束才放行
	}))
	// 先放行 handler 再关服务器, 否则 srv.Close 会一直等挂起的请求
	defer func() {
		close(release)
		srv.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()

	store := NewFileStore(filepath.Join(t.TempDir(), "history.jsonl"))
	m := &DeepSeekModel{APIKey: "t", BaseURL: srv.URL, Client: srv.Client()}
	s := NewSession(m, nil)
	s.Verbose = false
	if err := s.SetStore(store); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Ask(ctx, "等一个很慢的回答"); !errors.Is(err, context.Canceled) {
		t.Fatalf("等待模型时中断应返回 context.Canceled, 实际: %v", err)
	}
	msgs := s.Messages()
	// system + user + 中断标记
	if len(msgs) != 3 {
		t.Fatalf("中断后上下文条数不对: %d %+v", len(msgs), msgs)
	}
	if msgs[1].Role != "user" || msgs[2].Role != "assistant" || msgs[2].Content != InterruptedNotice {
		t.Errorf("中断现场不符合预期: %+v", msgs)
	}
	if err := validatePairing(msgs); err != nil {
		t.Errorf("配对校验失败: %v", err)
	}
	if saved, err := store.Load(); err != nil || len(saved) != 3 {
		t.Errorf("现场未保存: len=%d err=%v", len(saved), err)
	}
}
