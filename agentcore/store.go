package agentcore

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Store 是会话存档的插槽: 想换成数据库或云存储, 实现这两个方法即可。
type Store interface {
	Load() ([]ChatMessage, error)
	Save(msgs []ChatMessage) error
}

// FileStore 用 JSONL(每行一条消息)把对话落到本地文件。
// 选 JSONL 的原因: 消息 Content 里的换行会被 JSON 转义成 \n, 所以一条消息恒占一行,
// 追加读、逐行排查损坏都很直观; 保存时用「写临时文件 + Rename」原子替换, 避免写一半崩溃毁掉存档。
type FileStore struct {
	Path string
}

func NewFileStore(path string) *FileStore {
	return &FileStore{Path: path}
}

// Load 读回全部消息; 文件不存在视为全新会话, 返回 nil 而不是报错
func (f *FileStore) Load() ([]ChatMessage, error) {
	data, err := os.ReadFile(f.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var msgs []ChatMessage
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024) // 工具输出可能很长(如 read_file)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var m ChatMessage
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			return nil, fmt.Errorf("存档第 %d 行损坏: %w", lineNo, err)
		}
		msgs = append(msgs, m)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("读取存档失败: %w", err)
	}
	if err := validatePairing(msgs); err != nil {
		return nil, fmt.Errorf("存档工具消息配对异常: %w", err)
	}
	return msgs, nil
}

// Save 原子写入全部消息: 先写同目录临时文件, 再 Rename 覆盖目标。
// 目录用 0700、文件用 0600, 因为对话里可能包含项目代码或隐私信息。
func (f *FileStore) Save(msgs []ChatMessage) error {
	dir := filepath.Dir(f.Path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, m := range msgs {
		if err := enc.Encode(m); err != nil {
			return err
		}
	}
	tmp := f.Path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, f.Path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// validatePairing 校验 assistant(tool_calls) 后面紧跟对应 ID 的 tool 消息,
// 防止被手工改坏的存档带着错位配对发到 API(会直接 400)。
func validatePairing(msgs []ChatMessage) error {
	for i, m := range msgs {
		if m.Role != "assistant" || len(m.ToolCalls) == 0 {
			continue
		}
		want := len(m.ToolCalls)
		ids := make(map[string]bool, want)
		for _, tc := range m.ToolCalls {
			ids[tc.ID] = true
		}
		for j := i + 1; j < len(msgs) && msgs[j].Role == "tool"; j++ {
			delete(ids, msgs[j].ToolCallID)
		}
		if len(ids) != 0 {
			return fmt.Errorf("第 %d 条消息有 %d 个 tool_calls, 但缺少对应的 tool 结果", i+1, want)
		}
	}
	return nil
}
