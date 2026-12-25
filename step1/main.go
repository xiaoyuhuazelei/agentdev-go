// 第 1 课: Agent 的最小骨架 —— 一个会「思考 → 行动 → 观察」的循环
//
// 这一版故意不接任何大模型 API: 用一个"假模型" FakeModel 顶替,
// 先把 Agent 的运转机制(循环、工具、记忆)跑通。下一课再把 FakeModel
// 换成真正的大模型, 其余代码一行都不用改。
package main

import (
	"fmt"
	"strconv"
	"strings"
)

// ---------- 1. 消息: Agent 的"记忆"就是一条条消息 ----------

type Message struct {
	Role    string // "user" 用户 | "thought" 思考 | "action" 行动 | "observation" 观察 | "final" 最终回答
	Content string
}

// ---------- 2. 工具: Agent 能对外做的动作 ----------

type Tool interface {
	Name() string
	Run(input string) (string, error)
}

// 计算器: 支持 "+" "-" "*" 两个整数运算, 例如 "123*456"
type Calculator struct{}

func (Calculator) Name() string { return "calculator" }

func (Calculator) Run(input string) (string, error) {
	s := strings.ReplaceAll(strings.TrimSpace(input), " ", "")
	for _, op := range []string{"*", "+", "-"} {
		if i := strings.Index(s, op); i > 0 {
			a, err1 := strconv.Atoi(s[:i])
			b, err2 := strconv.Atoi(s[i+len(op):])
			if err1 != nil || err2 != nil {
				return "", fmt.Errorf("看不懂算式: %s", input)
			}
			switch op {
			case "*":
				return strconv.Itoa(a * b), nil
			case "+":
				return strconv.Itoa(a + b), nil
			default:
				return strconv.Itoa(a - b), nil
			}
		}
	}
	return "", fmt.Errorf("看不懂算式: %s", input)
}

// ---------- 3. 模型: 给它看历史, 它决定下一步 ----------

// Decision 是模型每一步的输出: 要么「调用工具」, 要么「给出最终答案」。
type Decision struct {
	Thought string // 思考(给自己看的)
	Action  string // 要调用的工具名, 空表示不调工具
	Input   string // 工具的输入
	Final   string // 最终答案, 非空表示任务结束
}

type Model interface {
	Next(history []Message) (Decision, error)
}

// FakeModel 是"假的大模型": 用它先把循环跑通。
// 逻辑很朴素 —— 还没有观察结果就先去算, 有结果了就收尾。
type FakeModel struct{}

func (FakeModel) Next(history []Message) (Decision, error) {
	last := history[len(history)-1]

	switch last.Role {
	case "user":
		return Decision{
			Thought: "用户要算 123*456, 手算容易错, 我调用计算器",
			Action:  "calculator",
			Input:   "1000-1",
		}, nil
	case "observation":
		return Decision{
			Thought: "计算器给了结果, 可以直接回答用户了",
			Final:   "123 × 456 = " + last.Content,
		}, nil
	default:
		return Decision{}, fmt.Errorf("不知道怎么处理角色为 %q 的消息", last.Role)
	}
}

// ---------- 4. Agent: 把模型、工具、循环粘在一起 ----------

type Agent struct {
	model    Model
	tools    map[string]Tool
	maxSteps int // 防止死循环
}

func NewAgent(m Model, tools []Tool) *Agent {
	a := &Agent{model: m, tools: map[string]Tool{}, maxSteps: 8}
	for _, t := range tools {
		a.tools[t.Name()] = t
	}
	return a
}

func (a *Agent) Run(question string) (string, error) {
	history := []Message{{Role: "user", Content: question}}

	for step := 1; step <= a.maxSteps; step++ {
		// 1) 让模型想下一步
		d, err := a.model.Next(history)
		if err != nil {
			return "", err
		}
		fmt.Printf("  [第 %d 步] 思考: %s\n", step, d.Thought)

		// 2) 如果模型给出了最终答案, 结束
		if d.Final != "" {
			history = append(history, Message{Role: "final", Content: d.Final})
			return d.Final, nil
		}

		// 3) 否则执行工具, 把结果作为「观察」记录进历史
		fmt.Printf("           行动: %s(%s)\n", d.Action, d.Input)
		tool, ok := a.tools[d.Action]
		if !ok {
			obs := fmt.Sprintf("没有叫 %q 的工具, 可用工具: calculator", d.Action)
			fmt.Printf("           观察: %s\n", obs)
			history = append(history, Message{Role: "observation", Content: obs})
			continue
		}
		out, err := tool.Run(d.Input)
		if err != nil {
			out = "工具出错: " + err.Error()
		}
		fmt.Printf("           观察: %s\n", out)
		history = append(history, Message{Role: "action", Content: d.Action + "(" + d.Input + ")"})
		history = append(history, Message{Role: "observation", Content: out})
	}

	return "", fmt.Errorf("超过最大步数 %d, 任务没做完", a.maxSteps)
}

// ---------- 5. 入口 ----------

func main() {
	agent := NewAgent(FakeModel{}, []Tool{Calculator{}})

	fmt.Println("问题: 123 乘以 456 是多少?")
	answer, err := agent.Run("123 乘以 456 是多少?")
	if err != nil {
		fmt.Println("失败:", err)
		return
	}
	fmt.Println("回答:", answer)
}
