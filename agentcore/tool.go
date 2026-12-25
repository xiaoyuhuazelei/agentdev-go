package agentcore

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Tool 是所有工具需要实现的接口:
// Name 用于注册表, Spec 用 JSON Schema 告诉模型参数长什么样, Run 执行实际动作。
// RequiresApproval 声明这个工具是否属于「有副作用/需人工确认」的操作;
// 只读工具返回 false, 写文件、发请求等返回 true。
type Tool interface {
	Name() string
	Spec() map[string]any
	RequiresApproval() bool
	Run(args map[string]any) (string, error)
}

// ContextTool 是可选扩展: 需要感知 ctx(取消/超时)的工具实现 RunContext,
// Session 会优先调用它。普通工具只需实现 Tool, 不受影响。
// 多 Agent 协作里的「委派工具」靠它把取消信号透传给子 Agent。
type ContextTool interface {
	Tool
	RunContext(ctx context.Context, args map[string]any) (string, error)
}

// ApprovalFunc 是会话级确认钩子: 由宿主(CLI / Web)决定怎么向用户展示与收集确认。
// 返回 true 才执行工具; 返回 false 表示用户拒绝, 拒绝原因会作为 tool 消息回传给模型。
type ApprovalFunc func(tool string, args map[string]any) (bool, error)

// ---------- 内置通用工具 ----------

type Calculator struct{}

func (Calculator) Name() string           { return "calculator" }
func (Calculator) RequiresApproval() bool { return false }

func (Calculator) Spec() map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        "calculator",
			"description": "计算两个数的加、减、乘、除。需要精确计算时用它, 不要心算。",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"a":  map[string]any{"type": "number", "description": "第一个数"},
					"b":  map[string]any{"type": "number", "description": "第二个数"},
					"op": map[string]any{"type": "string", "enum": []string{"+", "-", "*", "/"}, "description": "运算符"},
				},
				"required": []string{"a", "b", "op"},
			},
		},
	}
}

func (Calculator) Run(args map[string]any) (string, error) {
	a, ok1 := toFloat(args["a"])
	b, ok2 := toFloat(args["b"])
	op, _ := args["op"].(string)
	if !ok1 || !ok2 {
		return "", errors.New("缺少数字参数 a 或 b")
	}
	switch op {
	case "+":
		return strconv.FormatFloat(a+b, 'f', -1, 64), nil
	case "-":
		return strconv.FormatFloat(a-b, 'f', -1, 64), nil
	case "*":
		return strconv.FormatFloat(a*b, 'f', -1, 64), nil
	case "/":
		if b == 0 {
			return "", errors.New("除数不能为 0")
		}
		return strconv.FormatFloat(a/b, 'f', -1, 64), nil
	default:
		return "", fmt.Errorf("不支持的运算符: %q", op)
	}
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	default:
		return 0, false
	}
}

type NowTool struct{}

func (NowTool) Name() string           { return "now" }
func (NowTool) RequiresApproval() bool { return false }

func (NowTool) Spec() map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        "now",
			"description": "获取当前的日期和时间(ISO 8601 格式), 不需要参数。",
			"parameters":  map[string]any{"type": "object", "properties": map[string]any{}},
		},
	}
}

func (NowTool) Run(args map[string]any) (string, error) {
	return time.Now().Format(time.RFC3339), nil
}
