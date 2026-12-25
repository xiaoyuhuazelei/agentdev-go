package agentcore

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

const (
	// DefaultPlannerPrompt 让规划者只拆任务、不碰业务工具
	DefaultPlannerPrompt = `你是规划者, 负责拆解任务并协调执行者。你不能直接访问文件或做精确计算, 只能通过 delegate_task 把子任务交给执行者。
规则:
1. 先拆步骤, 每次只委派一个明确、可独立完成的子任务; 在 task 里写清要做什么、结果怎么回报。
2. 收到执行者的回报后, 再决定下一步委派, 或给出最终答案。若执行者报错或被用户拒绝, 调整方案或如实告知, 不要原样重复派发。
3. 最多委派 6 次。最终回答必须基于执行者回报的事实, 简洁准确, 不要编造没有验证过的内容。`

	// DefaultExecutorPrompt 让执行者聚焦当前子任务, 不擅自扩大范围
	DefaultExecutorPrompt = `你是执行者, 只负责完成规划者当前委派的子任务。
规则:
1. 使用工具完成子任务: 必要时先列目录再读文件; 精确计算必须用 calculator, 不要心算。
2. 完成后简明汇报事实与依据(引用代码时指出文件名和行号), 不要自行扩大任务范围。
3. 写文件需要用户确认, 被拒绝时如实回报, 不要重试或绕过。`
)

// DelegateTool 是规划者的唯一工具: 把子任务交给执行者 Session。
// 实现 ContextTool, 把上层 ctx 透传给执行者, 取消/超时能一路传下去。
type DelegateTool struct {
	Executor       *Session
	OnTask         func(step int, task string)
	MaxDelegations int // 默认 6, 防止规划者反复派活陷入循环
	steps          int
}

func (d *DelegateTool) Name() string           { return "delegate_task" }
func (d *DelegateTool) RequiresApproval() bool { return false }

func (d *DelegateTool) Spec() map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        "delegate_task",
			"description": "把一个明确、可独立完成的子任务交给执行者。执行者拥有文件、计算与时间工具, 会返回执行结果。",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"task": map[string]any{"type": "string", "description": "子任务描述, 写清要做什么以及结果如何回报"},
				},
				"required": []string{"task"},
			},
		},
	}
}

func (d *DelegateTool) Run(args map[string]any) (string, error) {
	return d.RunContext(context.Background(), args)
}

func (d *DelegateTool) RunContext(ctx context.Context, args map[string]any) (string, error) {
	task, _ := args["task"].(string)
	task = strings.TrimSpace(task)
	if task == "" {
		return "", errors.New("task 不能为空")
	}
	if d.Executor == nil {
		return "", errors.New("执行者未配置")
	}
	limit := d.MaxDelegations
	if limit <= 0 {
		limit = 6
	}
	if d.steps >= limit {
		return "", fmt.Errorf("已达到最大委派次数 %d, 请基于已有结果给出最终答案", limit)
	}
	d.steps++
	if d.OnTask != nil {
		d.OnTask(d.steps, task)
	}
	out, err := d.Executor.Ask(ctx, task)
	if err != nil {
		return "", fmt.Errorf("执行者未能完成任务 %q: %w", task, err)
	}
	return out, nil
}

// Team 把「规划者」和「执行者」两个独立 Session 组装成协作系统。
// 规划者只拿 delegate_task, 执行者拿真正的业务工具; 两者各有自己的 system 提示、消息历史与存档。
type Team struct {
	Planner  *Session
	Executor *Session
	delegate *DelegateTool
	Verbose  bool
}

// NewTeam 装配一个规划者-执行者团队。两个角色可以共用同一个模型, 也可以分别指定不同模型。
func NewTeam(plannerModel, executorModel *DeepSeekModel, executorTools []Tool) *Team {
	t := &Team{Verbose: true}
	t.delegate = &DelegateTool{
		OnTask: func(step int, task string) {
			if t.Verbose {
				fmt.Printf("  [委派 %d] %s\n", step, task)
			}
		},
	}
	t.Planner = NewSession(plannerModel, []Tool{t.delegate})
	t.Executor = NewSession(executorModel, executorTools)
	t.delegate.Executor = t.Executor
	t.Reset()
	return t
}

// SetVerbose 同时控制两个角色的工具轨迹输出
func (t *Team) SetVerbose(v bool) {
	t.Verbose = v
	t.Planner.Verbose = v
	t.Executor.Verbose = v
}

// SetApprover 把确认钩子同时挂到两个角色; 实际只有执行者的写文件类工具会触发
func (t *Team) SetApprover(fn ApprovalFunc) {
	t.Planner.SetApprover(fn)
	t.Executor.SetApprover(fn)
}

// SetStore 给两个角色分别挂载存档; 传 nil 表示该角色不持久化
func (t *Team) SetStore(plannerStore, executorStore Store) error {
	if plannerStore != nil {
		if err := t.Planner.SetStore(plannerStore); err != nil {
			return err
		}
	}
	if executorStore != nil {
		if err := t.Executor.SetStore(executorStore); err != nil {
			return err
		}
	}
	return nil
}

// SetStream 开启双角色流式输出, 用 IndentDelta 给每层加上可辨识的前缀
func (t *Team) SetStream(plannerDelta, executorDelta func(string)) {
	if plannerDelta != nil {
		t.Planner.SetStream(IndentDelta("[规划] ", plannerDelta))
	}
	if executorDelta != nil {
		t.Executor.SetStream(IndentDelta("  [执行] ", executorDelta))
	}
}

// Reset 同时清空两个角色的记忆, 并恢复各自的 system 提示
func (t *Team) Reset() {
	t.delegate.steps = 0
	t.Planner.Reset()
	t.Executor.Reset()
	t.Planner.SetSystemPrompt(DefaultPlannerPrompt)
	t.Executor.SetSystemPrompt(DefaultExecutorPrompt)
}

// Ask 由规划者接单, 内部按需委派执行者, 最后返回规划者的总结
func (t *Team) Ask(ctx context.Context, question string) (string, error) {
	return t.Planner.Ask(ctx, question)
}

// Messages 返回规划者的上下文快照, 里面包含完整的委派与回报记录
func (t *Team) Messages() []ChatMessage {
	return t.Planner.Messages()
}

// Delegations 返回本次团队运行已派发的子任务数
func (t *Team) Delegations() int {
	return t.delegate.steps
}

// IndentDelta 给流式分片按行加前缀, 让规划者与执行者的输出能区分开。
// 因为一个分片可能跨多行或只含半行, 需要维护「是否处于行首」的状态。
func IndentDelta(prefix string, emit func(string)) func(string) {
	atStart := true
	return func(chunk string) {
		if chunk == "" || emit == nil {
			return
		}
		var b strings.Builder
		for _, r := range chunk {
			if atStart {
				b.WriteString(prefix)
				atStart = false
			}
			b.WriteRune(r)
			if r == '\n' {
				atStart = true
			}
		}
		emit(b.String())
	}
}
