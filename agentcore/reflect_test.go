package agentcore

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeTeam 起两个假模型服务器: 规划者按脚本回话, 执行者一次算 6*7
func newDelegateTeam(t *testing.T, plannerScript func(call int, batch []ChatMessage) string) (*Team, *int, *int, *[]ChatMessage) {
	t.Helper()
	plannerCalls, executorCalls := 0, 0
	var plannerSeen []ChatMessage
	plannerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plannerCalls++
		batch := decodeBatch(r)
		plannerSeen = batch
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, plannerScript(plannerCalls, batch))
	}))
	t.Cleanup(plannerSrv.Close)

	executorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		executorCalls++
		w.Header().Set("Content-Type", "application/json")
		if executorCalls == 1 {
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"calculator","arguments":"{\"a\":6,\"b\":7,\"op\":\"*\"}"}}]}}]}`)
			return
		}
		_, _ = io.WriteString(w, textReply("42"))
	}))
	t.Cleanup(executorSrv.Close)

	pm := &DeepSeekModel{APIKey: "t", BaseURL: plannerSrv.URL, Client: plannerSrv.Client()}
	em := &DeepSeekModel{APIKey: "t", BaseURL: executorSrv.URL, Client: executorSrv.Client()}
	team := NewTeam(pm, em, []Tool{Calculator{}})
	team.SetVerbose(false)
	return team, &plannerCalls, &executorCalls, &plannerSeen
}

func TestPlannerReflectsOnUnfinishedAnswer(t *testing.T) {
	var reflectSeen bool
	team, plannerCalls, _, plannerSeen := newDelegateTeam(t, func(call int, batch []ChatMessage) string {
		switch call {
		case 1:
			return textReply("抱歉, 我未能完成这个计算")
		case 2:
			if n := len(batch); n > 0 && batch[n-1].Role == "user" && strings.HasPrefix(batch[n-1].Content, ReflectPrefix) {
				reflectSeen = true
			}
			return delegateReply("d1", "算 6 乘 7")
		default:
			return textReply("答案是 42")
		}
	})

	answer, err := team.Ask(context.Background(), "6 乘 7 等于几?")
	if err != nil || answer != "答案是 42" {
		t.Fatalf("反思后应得到完整答案: answer=%q err=%v", answer, err)
	}
	if *plannerCalls != 3 {
		t.Errorf("规划者应被调用 3 次(初答+反思+总结), 实际 %d", *plannerCalls)
	}
	if !reflectSeen {
		t.Errorf("规划者没有收到 [反思] 提示: last=%+v", (*plannerSeen)[len(*plannerSeen)-1])
	}
	if team.Delegations() != 1 {
		t.Errorf("反思后应补一次委派, 实际 %d", team.Delegations())
	}
	if n := CountUsers(team.Messages()); n != 1 {
		t.Errorf("反思提示不该计入用户轮数, 实际 %d", n)
	}
}

func TestReflectionCanBeDisabled(t *testing.T) {
	team, plannerCalls, _, _ := newDelegateTeam(t, func(int, []ChatMessage) string {
		return textReply("未能完成")
	})
	team.Reflect = false
	answer, err := team.Ask(context.Background(), "随便问问")
	if err != nil || answer != "未能完成" {
		t.Fatalf("关闭反思应原样返回: answer=%q err=%v", answer, err)
	}
	if *plannerCalls != 1 {
		t.Errorf("关闭反思后不应追加调用, 实际 %d", *plannerCalls)
	}
}

func TestReflectionIsBounded(t *testing.T) {
	team, plannerCalls, _, _ := newDelegateTeam(t, func(int, []ChatMessage) string {
		return textReply("还是无法完成")
	})
	team.MaxReflections = 1
	answer, err := team.Ask(context.Background(), "随便问问")
	if err != nil || answer != "还是无法完成" {
		t.Fatalf("反思达到上限应返回当前回答: answer=%q err=%v", answer, err)
	}
	if *plannerCalls != 2 {
		t.Errorf("MaxReflections=1 应最多调用 2 次, 实际 %d", *plannerCalls)
	}
}

func TestDelegateFailureGuidesReflection(t *testing.T) {
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":{"message":"bad request"}}`, http.StatusBadRequest)
	}))
	defer badSrv.Close()

	em := &DeepSeekModel{APIKey: "t", BaseURL: badSrv.URL, Client: badSrv.Client()}
	exec := NewSession(em, nil)
	exec.Verbose = false
	d := &DelegateTool{Executor: exec}

	_, err := d.RunContext(context.Background(), map[string]any{"task": "做点事"})
	if err == nil {
		t.Fatal("执行者报错时应返回错误")
	}
	for _, kw := range []string{"第 1 次委派失败", "反思", "还可委派"} {
		if !strings.Contains(err.Error(), kw) {
			t.Errorf("委派失败信息缺少 %q: %v", kw, err)
		}
	}
	if d.Failures() != 1 {
		t.Errorf("失败计数应为 1, 实际 %d", d.Failures())
	}
}
