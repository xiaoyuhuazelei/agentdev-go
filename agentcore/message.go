package agentcore

// ToolCall 是模型返回的一次工具调用请求
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"` // 注意是 JSON 字符串, 不是对象
	} `json:"function"`
}

// ChatMessage 是 OpenAI 兼容的对话消息: system / user / assistant / tool
type ChatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}
