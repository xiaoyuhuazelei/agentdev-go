package agentcore

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func okReply() string {
	return `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`
}

func TestRetryOn429ThenSuccess(t *testing.T) {
	calls := 0
	var reasons []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if len(body) == 0 {
			t.Error("重试时请求体为空: 必须重建 Request")
		}
		calls++
		w.Header().Set("Content-Type", "application/json")
		if calls == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"error":{"message":"rate limit"}}`)
			return
		}
		_, _ = io.WriteString(w, okReply())
	}))
	defer srv.Close()

	m := &DeepSeekModel{
		APIKey:    "test",
		BaseURL:   srv.URL,
		BaseDelay: 1 * time.Millisecond,
		OnRetry: func(attempt int, wait time.Duration, reason string) {
			reasons = append(reasons, reason)
		},
	}
	msg, err := m.Chat(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}, nil)
	if err != nil || msg.Content != "ok" {
		t.Fatalf("期望重试成功: msg=%+v err=%v", msg, err)
	}
	if calls != 2 || len(reasons) != 1 || !strings.Contains(reasons[0], "429") {
		t.Errorf("重试记录不对: calls=%d reasons=%v", calls, reasons)
	}
}

func TestRetryOnTimeoutThenSuccess(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			select {
			case <-time.After(300 * time.Millisecond):
			case <-r.Context().Done():
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, okReply())
	}))
	defer srv.Close()

	m := &DeepSeekModel{
		APIKey:         "test",
		BaseURL:        srv.URL,
		RequestTimeout: 40 * time.Millisecond,
		BaseDelay:      1 * time.Millisecond,
	}
	if _, err := m.Chat(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}, nil); err != nil {
		t.Fatalf("超时后期望重试成功, 实际: %v", err)
	}
	if calls != 2 {
		t.Errorf("期望 2 次请求, 实际 %d", calls)
	}
}

func TestNoRetryOn400(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `bad request`)
	}))
	defer srv.Close()

	m := &DeepSeekModel{APIKey: "test", BaseURL: srv.URL, BaseDelay: 1 * time.Millisecond}
	if _, err := m.Chat(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}, nil); err == nil {
		t.Fatal("400 应该返回错误")
	}
	if calls != 1 {
		t.Errorf("400 不应重试, 实际请求 %d 次", calls)
	}
}

func TestRetryExhausted(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	m := &DeepSeekModel{
		APIKey:     "test",
		BaseURL:    srv.URL,
		MaxRetries: 2,
		BaseDelay:  1 * time.Millisecond,
	}
	if _, err := m.Chat(context.Background(), []ChatMessage{{Role: "user", Content: "hi"}}, nil); err == nil {
		t.Fatal("重试耗尽应返回错误")
	}
	if calls != 3 {
		t.Errorf("MaxRetries=2 期望共 3 次请求, 实际 %d", calls)
	}
}

func TestCtxCancelDuringBackoff(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	m := &DeepSeekModel{
		APIKey:    "test",
		BaseURL:   srv.URL,
		BaseDelay: 5 * time.Second, // 若没响应 ctx 取消, 这个测试会挂很久
	}
	start := time.Now()
	_, err := m.Chat(ctx, []ChatMessage{{Role: "user", Content: "hi"}}, nil)
	if !strings.Contains(err.Error(), "deadline exceeded") {
		t.Errorf("期望返回 context deadline exceeded, 实际: %v", err)
	}
	if time.Since(start) > 1*time.Second {
		t.Error("退避期间没有及时响应 ctx 取消")
	}
}

func TestParseRetryAfter(t *testing.T) {
	if got := parseRetryAfter("2"); got != 2*time.Second {
		t.Errorf("秒数解析不对: %v", got)
	}
	if got := parseRetryAfter(""); got != 0 {
		t.Errorf("空值应为 0: %v", got)
	}
	date := time.Now().Add(3 * time.Second).UTC().Format(http.TimeFormat)
	if got := parseRetryAfter(date); got < 2*time.Second || got > 4*time.Second {
		t.Errorf("HTTP-date 解析不对: %v", got)
	}
}
