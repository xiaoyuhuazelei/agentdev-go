package agentcore

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func decodeBatch(r *http.Request) []ChatMessage {
	var req struct {
		Messages []ChatMessage `json:"messages"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	return req.Messages
}

func delegateReply(id, task string) string {
	return `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"` + id +
		`","type":"function","function":{"name":"delegate_task","arguments":"{\"task\":\"` + task + `\"}"}}]}}]}`
}

func textReply(s string) string {
	return `{"choices":[{"message":{"role":"assistant","content":"` + s + `"}}]}`
}

func TestTeamPlannerExecutesViaDelegate(t *testing.T) {
	var plannerBatch, executorBatch []ChatMessage
	plannerCalls, executorCalls := 0, 0

	plannerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plannerBatch = decodeBatch(r)
		plannerCalls++
		w.Header().Set("Content-Type", "application/json")
		if plannerCalls == 1 {
			_, _ = io.WriteString(w, delegateReply("d1", "算 6 乘 7"))
		} else {
			_, _ = io.WriteString(w, textReply("答案是 42"))
		}
	}))
	defer plannerSrv.Close()

	executorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		executorBatch = decodeBatch(r)
		executorCalls++
		w.Header().Set("Content-Type", "application/json")
		if executorCalls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"calculator","arguments":"{\"a\":6,\"b\":7,\"op\":\"*\"}"}}]}}]}`)
		} else {
			_, _ = io.WriteString(w, textReply("42"))
		}
	}))
	defer executorSrv.Close()

	pm := &DeepSeekModel{APIKey: "t", BaseURL: plannerSrv.URL, Client: plannerSrv.Client()}
	em := &DeepSeekModel{APIKey: "t", BaseURL: executorSrv.URL, Client: executorSrv.Client()}
	team := NewTeam(pm, em, []Tool{Calculator{}})
	team.SetVerbose(false)

	answer, err := team.Ask(context.Background(), "6 乘 7 等于几?")
	if err != nil || answer != "答案是 42" {
		t.Fatalf("协作回答不对: answer=%q err=%v", answer, err)
	}
	if team.Delegations() != 1 || plannerCalls != 2 || executorCalls != 2 {
		t.Errorf("调用次数不对: delegations=%d planner=%d executor=%d", team.Delegations(), plannerCalls, executorCalls)
	}
	if !hasMessage(executorBatch, "tool", "42") {
		t.Errorf("执行者没有把计算结果回喂给模型: %+v", executorBatch)
	}
	if !hasMessage(plannerBatch, "tool", "42") {
		t.Errorf("规划者没有收到委派回报: %+v", plannerBatch)
	}
	if team.Planner.Messages()[0].Content == team.Executor.Messages()[0].Content {
		t.Error("规划者与执行者的 system 提示应不同")
	}
}

func TestTeamApprovalPassThrough(t *testing.T) {
	for _, approve := range []bool{false, true} {
		name := "拒绝"
		if approve {
			name = "同意"
		}
		t.Run(name, func(t *testing.T) {
			plannerCalls, executorCalls := 0, 0
			plannerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				plannerCalls++
				w.Header().Set("Content-Type", "application/json")
				if plannerCalls == 1 {
					_, _ = io.WriteString(w, delegateReply("d1", "做一件事"))
				} else {
					_, _ = io.WriteString(w, textReply("done"))
				}
			}))
			defer plannerSrv.Close()
			executorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				executorCalls++
				w.Header().Set("Content-Type", "application/json")
				if executorCalls == 1 {
					_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"risky_tool","arguments":"{}"}}]}}]}`)
				} else {
					_, _ = io.WriteString(w, textReply("已处理"))
				}
			}))
			defer executorSrv.Close()

			rt := &recordingTool{}
			pm := &DeepSeekModel{APIKey: "t", BaseURL: plannerSrv.URL, Client: plannerSrv.Client()}
			em := &DeepSeekModel{APIKey: "t", BaseURL: executorSrv.URL, Client: executorSrv.Client()}
			team := NewTeam(pm, em, []Tool{rt})
			team.SetVerbose(false)
			team.SetApprover(func(string, map[string]any) (bool, error) { return approve, nil })

			if _, err := team.Ask(context.Background(), "做一件事"); err != nil {
				t.Fatal(err)
			}
			wantCalls := 0
			if approve {
				wantCalls = 1
			}
			if rt.calls != wantCalls {
				t.Errorf("工具执行次数: 期望 %d, 实际 %d", wantCalls, rt.calls)
			}
		})
	}
}

func TestDelegateLimitAndCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, textReply("ok"))
	}))
	defer srv.Close()

	em := &DeepSeekModel{APIKey: "t", BaseURL: srv.URL, Client: srv.Client()}
	s := NewSession(em, nil)
	s.Verbose = false
	d := &DelegateTool{Executor: s, MaxDelegations: 1}

	out, err := d.RunContext(context.Background(), map[string]any{"task": "第一个"})
	if err != nil || out != "ok" || d.steps != 1 {
		t.Fatalf("首次委派失败: out=%q err=%v steps=%d", out, err, d.steps)
	}
	if _, err := d.RunContext(context.Background(), map[string]any{"task": "第二个"}); err == nil || !strings.Contains(err.Error(), "最大委派次数") {
		t.Errorf("超过上限应直接拒绝, 实际: %v", err)
	}
	if _, err := d.RunContext(context.Background(), map[string]any{"task": "   "}); err == nil || !strings.Contains(err.Error(), "不能为空") {
		t.Errorf("空任务应被拒绝, 实际: %v", err)
	}
	// ctx 取消必须能一路透传到执行者的模型请求
	d2 := &DelegateTool{Executor: s}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d2.RunContext(ctx, map[string]any{"task": "已取消"}); !errors.Is(err, context.Canceled) {
		t.Errorf("期望 ctx 取消透传, 实际: %v", err)
	}
}

func TestTeamStreamRolePrefix(t *testing.T) {
	plannerCalls := 0
	plannerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plannerCalls++
		w.Header().Set("Content-Type", "text/event-stream")
		if plannerCalls == 1 {
			sse(w, delegateSSE("d1", "查一下"))
		} else {
			sse(w, `{"choices":[{"delta":{"content":"规划者"}}]}`,
				`{"choices":[{"delta":{"content":"总结\n第二行"}}]}`)
		}
	}))
	defer plannerSrv.Close()
	executorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		sse(w, `{"choices":[{"delta":{"content":"执行结果"}}]}`)
	}))
	defer executorSrv.Close()

	pm := &DeepSeekModel{APIKey: "t", BaseURL: plannerSrv.URL, Client: plannerSrv.Client()}
	em := &DeepSeekModel{APIKey: "t", BaseURL: executorSrv.URL, Client: executorSrv.Client()}
	team := NewTeam(pm, em, nil)
	team.SetVerbose(false)
	var out strings.Builder
	team.SetStream(func(s string) { out.WriteString(s) }, func(s string) { out.WriteString(s) })

	if _, err := team.Ask(context.Background(), "查一下"); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if !strings.Contains(got, "[规划] 规划者总结\n[规划] 第二行") {
		t.Errorf("规划者流式前缀不对: %q", got)
	}
	if !strings.Contains(got, "  [执行] 执行结果") {
		t.Errorf("执行者流式前缀不对: %q", got)
	}
}

func delegateSSE(id, task string) string {
	return `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"` + id +
		`","type":"function","function":{"name":"delegate_task","arguments":"{\"task\":\"` + task + `\"}"}}]}}]}`
}

func TestIndentDelta(t *testing.T) {
	var parts []string
	emit := IndentDelta("> ", func(s string) { parts = append(parts, s) })
	emit("a\nb")
	emit("c\n")
	want := "> a\n> bc\n"
	if got := strings.Join(parts, ""); got != want {
		t.Errorf("IndentDelta 不对: got=%q want=%q", got, want)
	}
}
