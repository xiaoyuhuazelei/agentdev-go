package agentcore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileToolsSafety(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("alpha\nbeta\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte("SECRET=do-not-read"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".agent"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".agent", "history.jsonl"), []byte("存档"), 0600); err != nil {
		t.Fatal(err)
	}
	fs := FileTools{Root: root}

	// 1) 允许读工作目录内的普通文件
	reader := ReadFileTool{fs}
	out, err := reader.Run(map[string]any{"path": "hello.txt"})
	if err != nil || !strings.Contains(out, "1 | alpha") {
		t.Fatalf("读普通文件失败: out=%q err=%v", out, err)
	}

	// 2) 拒绝越界、绝对路径、敏感文件、存档目录、目录
	for _, tc := range []struct {
		name string
		tool Tool
		args map[string]any
	}{
		{"路径穿越", reader, map[string]any{"path": "../outside.txt"}},
		{"绝对路径", reader, map[string]any{"path": filepath.Join(root, "hello.txt")}},
		{"敏感文件", reader, map[string]any{"path": ".env"}},
		{"对话存档", reader, map[string]any{"path": ".agent/history.jsonl"}},
		{"读目录", reader, map[string]any{"path": "."}},
		{"列目录越界", ListFilesTool{fs}, map[string]any{"dir": ".."}},
		{"列存档目录", ListFilesTool{fs}, map[string]any{"dir": ".agent"}},
	} {
		if _, err := tc.tool.Run(tc.args); err == nil {
			t.Errorf("%s 应该被拒绝, 却成功了", tc.name)
		}
	}

	// 3) 列目录不应暴露 .env / .agent
	list, err := ListFilesTool{fs}.Run(map[string]any{"dir": "."})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(list, "hello.txt") || strings.Contains(list, ".env") || strings.Contains(list, ".agent") {
		t.Errorf("列目录结果不对: %q", list)
	}
}

func TestWriteFileTool(t *testing.T) {
	root := t.TempDir()
	fs := FileTools{Root: root}
	w := WriteFileTool{fs}

	if !w.RequiresApproval() {
		t.Error("write_file 必须声明需要人工确认")
	}
	out, err := w.Run(map[string]any{"path": "notes/todo.md", "content": "line1\nline2"})
	// notes 目录不存在时应报错, 不自动创建目录
	if err == nil {
		t.Errorf("不存在的父目录应该报错, 实际: %s", out)
	}
	out, err = w.Run(map[string]any{"path": "todo.md", "content": "line1\nline2"})
	if err != nil || !strings.Contains(out, "已写入") {
		t.Fatalf("正常写入失败: out=%q err=%v", out, err)
	}
	data, err := os.ReadFile(filepath.Join(root, "todo.md"))
	if err != nil || string(data) != "line1\nline2" {
		t.Errorf("写入内容不对: %q err=%v", string(data), err)
	}
	for _, args := range []map[string]any{
		{"path": "../escape.md", "content": "x"},
		{"path": ".env", "content": "x"},
		{"path": ".agent/history.jsonl", "content": "x"},
		{"path": filepath.Join(root, "abs.md"), "content": "x"},
	} {
		if _, err := w.Run(args); err == nil {
			t.Errorf("危险写入应被拒绝: %v", args)
		}
	}
}
