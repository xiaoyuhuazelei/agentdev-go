package agentcore

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
)

// chatChunk 是 SSE 中单个 data 事件的结构。
// 与普通响应不同, delta 里的 tool_calls 是分片: id/name 通常只在首片,
// arguments 被切成多段字符串, 必须按 index 累积拼接。
type chatChunk struct {
	Choices []struct {
		Delta struct {
			Content   string          `json:"content"`
			ToolCalls []toolCallDelta `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type toolCallDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// toolCallAccum 按 index 把分散在多个 SSE 分片里的同一个工具调用拼回完整对象
type toolCallAccum struct {
	order []int
	byIdx map[int]*ToolCall
}

func newToolCallAccum() *toolCallAccum {
	return &toolCallAccum{byIdx: map[int]*ToolCall{}}
}

func (a *toolCallAccum) add(d toolCallDelta) {
	tc, ok := a.byIdx[d.Index]
	if !ok {
		tc = &ToolCall{}
		a.byIdx[d.Index] = tc
		a.order = append(a.order, d.Index)
	}
	if d.ID != "" {
		tc.ID = d.ID
	}
	if d.Type != "" {
		tc.Type = d.Type
	}
	if d.Function.Name != "" {
		tc.Function.Name += d.Function.Name
	}
	tc.Function.Arguments += d.Function.Arguments
}

func (a *toolCallAccum) result() []ToolCall {
	sort.Ints(a.order)
	out := make([]ToolCall, 0, len(a.order))
	for _, idx := range a.order {
		out = append(out, *a.byIdx[idx])
	}
	return out
}

// consumeSSE 解析 text/event-stream 响应: 文本片段实时回调 onDelta,
// 同时把完整的 content 与 tool_calls 组装成 ChatMessage 返回。
func consumeSSE(r io.Reader, onDelta func(string)) (ChatMessage, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 16*1024), 2*1024*1024) // 单个分片可能很大

	var content strings.Builder
	acc := newToolCallAccum()
	var dataLines []string
	sawDone := false

	handleEvent := func() (bool, error) {
		defer func() { dataLines = nil }()
		data := strings.Join(dataLines, "\n")
		if data == "[DONE]" {
			sawDone = true
			return true, nil
		}
		var chunk chatChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return false, fmt.Errorf("解析 SSE 分片失败(%s): %w", firstLine(data, 80), err)
		}
		if chunk.Error != nil {
			return false, fmt.Errorf("API 流式错误: %s", chunk.Error.Message)
		}
		for _, c := range chunk.Choices {
			if c.Delta.Content != "" {
				content.WriteString(c.Delta.Content)
				onDelta(c.Delta.Content)
			}
			for _, d := range c.Delta.ToolCalls {
				acc.add(d)
			}
		}
		return false, nil
	}

	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			if len(dataLines) > 0 {
				done, err := handleEvent()
				if err != nil {
					return ChatMessage{}, err
				}
				if done {
					break
				}
			}
			continue
		}
		if strings.HasPrefix(line, ":") { // 注释 / 心跳
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := scanner.Err(); err != nil {
		return ChatMessage{}, fmt.Errorf("流式响应中断(已输出的内容可能不完整): %w", err)
	}
	if !sawDone {
		return ChatMessage{}, errors.New("流式响应提前结束: 未收到 [DONE]")
	}
	return ChatMessage{
		Role:      "assistant",
		Content:   content.String(),
		ToolCalls: acc.result(),
	}, nil
}
