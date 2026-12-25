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
	failures       int // 执行者报错的委派次数, 供 Team 反思判断
}

func (d *DelegateTool) limit() int {
	if d.MaxDelegations <= 0 {
		return 6
	}
	return d.MaxDelegations
}

// Failures 返回执行者报错的委派次数
func (d *DelegateTool) Failures() int { return d.failures }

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
	limit := d.limit()
	if d.steps >= limit {
		return "", fmt.Errorf("已达到最大委派次数 %d, 请基于已有结果给出最终答案", limit)
	}
	d.steps++
	if d.OnTask != nil {
		d.OnTask(d.steps, task)
	}
	out, err := d.Executor.Ask(ctx, task)
	if err != nil {
		// 上层主动取消时原样返回, 不把中断当成任务失败去引导重试
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		d.failures++
		return "", fmt.Errorf("第 %d 次委派失败: %v。请反思失败原因(任务是否过大? 描述是否缺关键信息?), 调整后重新委派, 还可委派 %d 次; 若确实无法完成请如实告知用户",
			d.steps, err, limit-d.steps)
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

	// Reflect 开启「规划者自检反思」: 规划者给出回答后先过一遍检查,
	// 不合格(空答案/自称未完成)就带着反思提示重新思考, 必要时补充委派。
	Reflect        bool
	MaxReflections int                                 // 默认 2, 防止反思循环烧 token
	Reflector      func(question, answer string) error // 自定义检查; nil 用 UnfinishedAnswer
}

// NewTeam 装配一个规划者-执行者团队。两个角色可以共用同一个模型, 也可以分别指定不同模型。
func NewTeam(plannerModel, executorModel *DeepSeekModel, executorTools []Tool) *Team {
	t := &Team{Verbose: true, Reflect: true, MaxReflections: 2}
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
	t.delegate.failures = 0
	t.Planner.Reset()
	t.Executor.Reset()
	t.Planner.SetSystemPrompt(DefaultPlannerPrompt)
	t.Executor.SetSystemPrompt(DefaultExecutorPrompt)
}

// UnfinishedAnswer 是默认的反思检查: 只在回答明显没交差时要求重来,
// 判据刻意保守(空答案/明确自称失败), 避免对正常回答反复返工。
func UnfinishedAnswer(_, answer string) error {
	a := strings.TrimSpace(answer)
	if a == "" {
		return errors.New("回答为空")
	}
	for _, kw := range []string{"未能完成", "无法完成", "任务失败", "没有完成"} {
		if strings.Contains(a, kw) {
			return fmt.Errorf("回答里出现未完成信号 %q", kw)
		}
	}
	return nil
}

// Ask 由规划者接单, 内部按需委派执行者, 最后返回规划者的总结。
// 开启 Reflect 时, 回答先过自检; 不通过就把反思提示喂回规划者重来(有次数上限)。
func (t *Team) Ask(ctx context.Context, question string) (string, error) {
	answer, err := t.Planner.Ask(ctx, question)
	if err != nil {
		return "", err
	}
	if !t.Reflect {
		return answer, nil
	}
	check := t.Reflector
	if check == nil {
		check = UnfinishedAnswer
	}
	limit := t.MaxReflections
	if limit <= 0 {
		limit = 2
	}
	for i := 1; i <= limit; i++ {
		reason := check(question, answer)
		if reason == nil {
			return answer, nil
		}
		// 委派额度用尽时再反思也没法补做, 直接如实返回当前回答
		if t.delegate.steps >= t.delegate.limit() {
			return answer, nil
		}
		if t.Verbose {
			fmt.Printf("  [反思 %d] %s, 让规划者重新检查并补做\n", i, reason)
		}
		nudge := fmt.Sprintf("%s你刚才的回答没有完成用户任务(%s)。请反思: 是任务拆得不对、委派描述缺关键信息, 还是没采用执行者的回报? 需要时调整任务后用 delegate_task 重新委派, 再给出完整回答; 若确实做不到, 直接说明卡在哪里。", ReflectPrefix, reason)
		answer, err = t.Planner.Ask(ctx, nudge)
		if err != nil {
			return "", err
		}
	}
	return answer, nil
}

// Messages 返回规划者的上下文快照, 里面包含完整的委派与回报记录
func (t *Team) Messages() []ChatMessage {
	return t.Planner.Messages()
}

// Delegations 返回本次团队运行已派发的子任务数
func (t *Team) Delegations() int {
	return t.delegate.steps
}

// Failures 返回本次团队运行中执行者报错的委派次数
func (t *Team) Failures() int {
	return t.delegate.failures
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
