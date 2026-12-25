package agentcore

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// InterruptedNotice 是用户中途取消本轮时写入上下文的标记消息。
// 带着它, 下一次提问时模型能知道上一轮被打断过, 而不是面对一个没有回答的用户问题。
const InterruptedNotice = "[已中断] 用户中途取消了本轮, 本轮未完成。"

// interruptedObservation 是补在「未执行的 tool_call」后面的占位结果,
// 作用是保住 assistant(tool_calls) 与 tool 消息的配对不变式, 否则存档下次加载会被拒。
const interruptedObservation = "错误: 本轮已被用户中断, 该工具没有执行"

// ReflectPrefix 标记由 Team 反思机制注入的提示, 不计入用户提问轮数
const ReflectPrefix = "[反思] "

// stdoutLineOpen 记录 CLI 流式输出是否停在半行, 用于避免流式文本与工具轨迹粘在一行。
// 仅面向单进程 CLI 场景; 若做并发多 Agent 输出, 应改成每个输出流独立持有该状态。
var stdoutLineOpen bool

// PrintStreamChunk 供宿主在 OnDelta 里代替 fmt.Print 使用, 同时记录行状态
func PrintStreamChunk(s string) {
	if s == "" {
		return
	}
	stdoutLineOpen = !strings.HasSuffix(s, "\n")
	fmt.Print(s)
}

// EnsureNewline 在打印工具轨迹前调用: 只有当上一句输出没换行时才补一个换行
func EnsureNewline() {
	if stdoutLineOpen {
		fmt.Println()
		stdoutLineOpen = false
	}
}

// Session 持有对话记忆与工具注册表, 是 step2 / step3 共同的 Agent 循环。
// step2 单次提问后丢弃 Session; step3 复用同一个 Session 实现多轮对话。
type Session struct {
	model       *DeepSeekModel
	tools       []Tool
	registry    map[string]Tool
	messages    []ChatMessage
	maxSteps    int
	maxUserTurn int
	Verbose     bool         // 是否打印工具调用轨迹, 默认 true
	Approver    ApprovalFunc // 执行前确认钩子, nil 表示对需确认工具一律拒绝(fail-closed)
	Stream      bool         // 是否流式输出, 默认 false
	OnDelta     func(string) // 流式文本分片回调, 通常设为 fmt.Print
	store       Store        // 会话存档, nil 表示不持久化
	LastSaveErr error        // 最近一次保存的错误, 供宿主检查
}

// SetApprover 挂载确认钩子; 不挂载时所有 RequiresApproval()==true 的工具都会被拒绝
func (s *Session) SetApprover(fn ApprovalFunc) {
	s.Approver = fn
}

// SetStore 挂载存档并恢复历史消息; 存档不存在时视为全新会话。
// 挂载后每轮 Ask 结束和 Reset 都会自动落盘, 保存失败不吞掉回答, 只记录到 LastSaveErr。
func (s *Session) SetStore(st Store) error {
	s.store = st
	msgs, err := st.Load()
	if err != nil {
		return err
	}
	if len(msgs) > 0 {
		if msgs[0].Role == "system" {
			msgs[0] = s.messages[0] // 同步当前代码里的 system 提示
		} else {
			msgs = append([]ChatMessage{s.messages[0]}, msgs...)
		}
		s.messages = msgs
	} else {
		s.persist()
	}
	return nil
}

func (s *Session) persist() {
	if s.store == nil {
		return
	}
	s.LastSaveErr = s.store.Save(s.messages)
	if s.LastSaveErr != nil {
		fmt.Fprintf(os.Stderr, "[警告] 保存对话失败: %v\n", s.LastSaveErr)
	}
}

// SetStream 开启流式输出; onDelta 通常是 func(s string) { fmt.Print(s) }
func (s *Session) SetStream(onDelta func(string)) {
	s.Stream = true
	s.OnDelta = onDelta
}

func NewSession(m *DeepSeekModel, tools []Tool) *Session {
	s := &Session{
		model:       m,
		tools:       tools,
		registry:    map[string]Tool{},
		maxSteps:    8,
		maxUserTurn: 6,
		Verbose:     true,
	}
	for _, t := range tools {
		s.registry[t.Name()] = t
	}
	s.Reset()
	return s
}

// AskOnce 创建一次性 Session 回答单个问题, 适合命令行单次调用
func AskOnce(ctx context.Context, m *DeepSeekModel, tools []Tool, question string) (string, error) {
	return NewSession(m, tools).Ask(ctx, question)
}

func (s *Session) Reset() {
	s.messages = []ChatMessage{{
		Role:    "system",
		Content: "你是一个简洁的编程助手。需要查项目文件、精确计算或查时间时, 调用工具; 拿到结果后再用中文回答。回答要简短准确, 引用代码时指出文件名和行号。写文件类工具需要用户确认, 若被拒绝请如实告知, 不要重试或绕过。",
	}}
	s.persist()
}

// Messages 返回当前上下文快照, 供 /history 查看
func (s *Session) Messages() []ChatMessage {
	return append([]ChatMessage(nil), s.messages...)
}

// SetSystemPrompt 覆盖系统提示词(多 Agent 用它区分规划者与执行者的角色)。
// 若存档里首条不是 system, 会补一条到最前面。
func (s *Session) SetSystemPrompt(prompt string) {
	if len(s.messages) > 0 && s.messages[0].Role == "system" {
		s.messages[0].Content = prompt
	} else {
		s.messages = append([]ChatMessage{{Role: "system", Content: prompt}}, s.messages...)
	}
	s.persist()
}

// Ask 处理一轮提问: 追加 user -> 循环调用模型与工具 -> 追加 assistant。
// messages 是 Session 的字段, 所以下一轮能看到前面所有轮次。
//
// 中断语义: ctx 被取消(Ctrl+C 或上游超时)时, 不丢弃已完成的进度, 而是把本轮
// 收尾成「配对完整 + 带中断标记」的合法上下文并立即落盘, 然后返回 ctx.Err()。
func (s *Session) Ask(ctx context.Context, question string) (string, error) {
	s.messages = append(s.messages, ChatMessage{Role: "user", Content: question})

	for step := 1; step <= s.maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			s.finishInterrupted()
			return "", err
		}
		var reply ChatMessage
		var err error
		if s.Stream && s.OnDelta != nil {
			emit := func(chunk string) {
				if chunk != "" {
					s.OnDelta(chunk)
				}
			}
			reply, err = s.model.ChatStream(ctx, s.messages, s.tools, emit)
		} else {
			reply, err = s.model.Chat(ctx, s.messages, s.tools)
		}
		if err != nil {
			if ctx.Err() != nil {
				s.finishInterrupted()
				return "", ctx.Err()
			}
			return "", err
		}
		s.messages = append(s.messages, reply)

		if len(reply.ToolCalls) == 0 {
			s.trim()
			s.persist()
			return reply.Content, nil
		}
		EnsureNewline()
		for _, call := range reply.ToolCalls {
			if ctx.Err() != nil {
				s.finishInterrupted()
				return "", ctx.Err()
			}
			if s.Verbose {
				label := "  [工具]"
				if t, ok := s.registry[call.Function.Name]; ok && t.RequiresApproval() {
					label = "  [需确认]"
				}
				fmt.Printf("%s %s(%s)\n", label, call.Function.Name, call.Function.Arguments)
			}
			out := s.execute(ctx, call)
			if s.Verbose {
				EnsureNewline() // 子 Agent 的流式输出可能没以换行结尾
				fmt.Printf("         -> %s\n", firstLine(out, 160))
			}
			// API 要求每个 tool_call 都配一条同 ID 的 tool 消息
			s.messages = append(s.messages, ChatMessage{
				Role:       "tool",
				ToolCallID: call.ID,
				Content:    out,
			})
		}
	}
	return "", fmt.Errorf("超过最大步数 %d, 任务没做完", s.maxSteps)
}

// finishInterrupted 把被中断的本轮整理成合法上下文: 补齐未回应的 tool_call、
// 追加中断标记, 然后落盘。保证「已完成的部分不丢, 存档还能被下次启动加载」。
func (s *Session) finishInterrupted() {
	// 从末尾往前找最近的 assistant(tool_calls), 给它缺的 tool 消息补占位
	for i := len(s.messages) - 1; i >= 0; i-- {
		m := s.messages[i]
		if m.Role == "tool" {
			continue
		}
		if m.Role == "assistant" && len(m.ToolCalls) > 0 {
			answered := make(map[string]bool, len(m.ToolCalls))
			for j := i + 1; j < len(s.messages) && s.messages[j].Role == "tool"; j++ {
				answered[s.messages[j].ToolCallID] = true
			}
			for _, tc := range m.ToolCalls {
				if !answered[tc.ID] {
					s.messages = append(s.messages, ChatMessage{
						Role:       "tool",
						ToolCallID: tc.ID,
						Content:    interruptedObservation,
					})
				}
			}
		}
		break
	}
	s.messages = append(s.messages, ChatMessage{Role: "assistant", Content: InterruptedNotice})
	s.persist()
}

func (s *Session) execute(ctx context.Context, call ToolCall) string {
	t, ok := s.registry[call.Function.Name]
	if !ok {
		return fmt.Sprintf("错误: 没有名为 %q 的工具", call.Function.Name)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil {
		return "错误: 参数不是合法 JSON: " + err.Error()
	}

	// 执行前确认闸门: 无论模型多想执行, 没拿到用户点头就不碰外部世界
	if t.RequiresApproval() {
		if s.Approver == nil {
			return fmt.Sprintf("错误: 工具 %q 需要人工确认, 但当前会话未开启确认, 已拒绝执行", t.Name())
		}
		approved, err := s.Approver(t.Name(), args)
		if err != nil {
			return "确认过程出错: " + err.Error()
		}
		if !approved {
			return fmt.Sprintf("用户拒绝执行工具 %q, 请向用户说明原因, 不要自行重试", t.Name())
		}
	}

	var out string
	var err error
	if ct, ok := t.(ContextTool); ok {
		out, err = ct.RunContext(ctx, args)
	} else {
		out, err = t.Run(args)
	}
	if err != nil {
		return "工具报错: " + err.Error()
	}
	return out
}

// trim 只在一个完整轮次结束后调用, 且切点选在 role=user 处。
// 这样绝不会把 assistant(tool_calls) 与配对的 tool 消息拆成两半。
func (s *Session) trim() {
	users, cut := 0, -1
	for i, m := range s.messages {
		if m.Role == "user" {
			if users == s.maxUserTurn {
				cut = i
				break
			}
			users++
		}
	}
	if cut > 0 {
		s.messages = append([]ChatMessage{s.messages[0]}, s.messages[cut:]...)
	}
}

func firstLine(s string, max int) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " ..."
	}
	runes := []rune(s)
	if len(runes) > max {
		return string(runes[:max]) + "..."
	}
	return s
}

func CountUsers(msgs []ChatMessage) int {
	n := 0
	for _, m := range msgs {
		if m.Role == "user" && !strings.HasPrefix(m.Content, ReflectPrefix) {
			n++
		}
	}
	return n
}
