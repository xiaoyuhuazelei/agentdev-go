package agentcore

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFileStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "history.jsonl")
	store := NewFileStore(path)

	tc1 := ToolCall{ID: "call_1", Type: "function"}
	tc1.Function.Name = "calculator"
	tc1.Function.Arguments = `{"a":1,"b":2,"op":"+"}`
	tc2 := ToolCall{ID: "call_2", Type: "function"}
	tc2.Function.Name = "now"
	tc2.Function.Arguments = `{}`

	want := []ChatMessage{
		{Role: "system", Content: "系统提示"},
		{Role: "user", Content: "算一下\n第二行"},
		{Role: "assistant", Content: "", ToolCalls: []ToolCall{tc1, tc2}},
		{Role: "tool", ToolCallID: "call_1", Content: "3"},
		{Role: "tool", ToolCallID: "call_2", Content: "2026-12-25"},
		{Role: "assistant", Content: "答案是 3"},
	}
	if err := store.Save(want); err != nil {
		t.Fatalf("Save 失败: %v", err)
	}
	got, err := store.Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("存档往返不一致:\ngot=%+v\nwant=%+v", got, want)
	}
	// JSONL: 每条消息一行, 换行已被 JSON 转义
	data, _ := os.ReadFile(path)
	if n := len(strings.Split(strings.TrimSpace(string(data)), "\n")); n != len(want) {
		t.Errorf("期望 %d 行, 实际 %d 行", len(want), n)
	}
	if _, err := os.Stat(path + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Error("临时文件应被 Rename 清理掉")
	}
}

func TestSessionPersistenceAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		batch := string(raw)
		answer := "不记得了"
		if strings.Contains(batch, "代号叫 Novice") {
			if strings.Contains(batch, "我代号是什么") {
				answer = "你的代号是 Novice"
			} else {
				answer = "好的, 记住了"
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"`+answer+`"}}]}`)
	}))
	defer srv.Close()

	m := &DeepSeekModel{APIKey: "test", BaseURL: srv.URL, Client: srv.Client()}
	s1 := NewSession(m, nil)
	s1.Verbose = false
	if err := s1.SetStore(NewFileStore(path)); err != nil {
		t.Fatal(err)
	}
	if _, err := s1.Ask(context.Background(), "我给自己起个代号叫 Novice, 记住。"); err != nil {
		t.Fatal(err)
	}

	// 模拟进程重启: 全新的 Session 从同一存档恢复
	s2 := NewSession(m, nil)
	s2.Verbose = false
	if err := s2.SetStore(NewFileStore(path)); err != nil {
		t.Fatal(err)
	}
	if CountUsers(s2.Messages()) != 1 {
		t.Fatalf("重启后应恢复 1 轮对话, 实际 %d", CountUsers(s2.Messages()))
	}
	answer, err := s2.Ask(context.Background(), "我代号是什么?")
	if err != nil {
		t.Fatal(err)
	}
	if answer != "你的代号是 Novice" {
		t.Errorf("重启后没有恢复记忆: %q", answer)
	}
	msgs, err := NewFileStore(path).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 5 {
		t.Errorf("存档应有 5 条消息(system + 2 轮), 实际 %d", len(msgs))
	}
}

func TestTrimAndResetPersist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.jsonl")
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"回答`+string(rune('0'+calls))+`"}}]}`)
	}))
	defer srv.Close()

	m := &DeepSeekModel{APIKey: "test", BaseURL: srv.URL, Client: srv.Client()}
	s := NewSession(m, nil)
	s.Verbose = false
	s.maxUserTurn = 1
	if err := s.SetStore(NewFileStore(path)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"第一题", "第二题", "第三题"} {
		if _, err := s.Ask(context.Background(), q); err != nil {
			t.Fatal(err)
		}
	}
	msgs, err := NewFileStore(path).Load() // Load 自带配对校验
	if err != nil {
		t.Fatal(err)
	}
	if CountUsers(msgs) != 1 {
		t.Errorf("裁剪后存档应只保留最近 1 轮, 实际 %d 轮", CountUsers(msgs))
	}

	s.Reset()
	msgs, err = NewFileStore(path).Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 1 || msgs[0].Role != "system" {
		t.Errorf("Reset 后存档应只剩 system, 实际 %+v", msgs)
	}
}

func TestCorruptedArchive(t *testing.T) {
	dir := t.TempDir()

	badJSON := filepath.Join(dir, "bad.jsonl")
	_ = os.WriteFile(badJSON, []byte("{not json}\n"), 0600)
	if _, err := NewFileStore(badJSON).Load(); err == nil || !strings.Contains(err.Error(), "损坏") {
		t.Errorf("损坏的 JSON 行应报错, 实际: %v", err)
	}

	badPair := filepath.Join(dir, "badpair.jsonl")
	tc := ToolCall{ID: "c1"}
	tc.Function.Name = "calculator"
	tc.Function.Arguments = `{}`
	_ = NewFileStore(badPair).Save([]ChatMessage{
		{Role: "system", Content: "sys"},
		{Role: "assistant", ToolCalls: []ToolCall{tc}},
		{Role: "user", Content: "配对断了"},
	})
	if _, err := NewFileStore(badPair).Load(); err == nil || !strings.Contains(err.Error(), "配对异常") {
		t.Errorf("工具消息不配对应报错, 实际: %v", err)
	}
}

type failingStore struct{}

func (failingStore) Load() ([]ChatMessage, error) { return nil, nil }
func (failingStore) Save([]ChatMessage) error     { return errors.New("磁盘已满") }

func TestSaveFailureDoesNotLoseAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, okReply())
	}))
	defer srv.Close()

	m := &DeepSeekModel{APIKey: "test", BaseURL: srv.URL, Client: srv.Client()}
	s := NewSession(m, nil)
	s.Verbose = false
	if err := s.SetStore(failingStore{}); err != nil {
		t.Fatal(err)
	}
	answer, err := s.Ask(context.Background(), "hi")
	if err != nil || answer != "ok" {
		t.Fatalf("存档失败不应影响回答: answer=%q err=%v", answer, err)
	}
	if s.LastSaveErr == nil || !strings.Contains(s.LastSaveErr.Error(), "磁盘已满") {
		t.Errorf("应记录 LastSaveErr, 实际: %v", s.LastSaveErr)
	}
}
