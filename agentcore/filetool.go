package agentcore

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 文件工具的安全上限
const (
	MaxReadBytes = 64 * 1024 // 单文件最多读 64KB, 防止把超大文件塞爆上下文
	MaxListItems = 100       // 单次最多列 100 项
)

// FileTools 把所有访问限制在 Root 目录内。
// 给 Agent 读文件的权限时, "划定边界" 比 "相信提示词" 可靠得多。
type FileTools struct {
	Root string
}

// safePath 把相对路径解析成 Root 内的绝对路径, 拒绝越界与绝对路径。
func (f FileTools) safePath(rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		rel = "."
	}
	if filepath.IsAbs(rel) {
		return "", errors.New("只接受相对路径, 不要传绝对路径")
	}
	root, err := filepath.Abs(f.Root)
	if err != nil {
		return "", err
	}
	full, err := filepath.Abs(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "", err
	}
	// 用 Rel 判断 full 是否仍在 root 之内, 比字符串前缀更稳(避免 C:\ab 误匹配 C:\abc)
	inside, err := filepath.Rel(root, full)
	if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("禁止访问工作目录之外的路径: %q", rel)
	}
	return full, nil
}

// 忽略目录: 密钥文件、依赖目录、版本库、对话存档, 既不展示也不允许读写
var blockedNames = map[string]bool{
	".git": true, ".env": true, ".workbuddy": true, ".agent": true, "node_modules": true, "vendor": true,
}

func isBlocked(name string) bool {
	return blockedNames[strings.ToLower(name)] || strings.HasSuffix(strings.ToLower(name), ".env")
}

// hasBlockedSegment 检查相对路径的每一段, 防止 ".agent/history.jsonl" 这类
// 「黑名单目录下的普通文件名」只查 basename 时漏网。
func hasBlockedSegment(rel string) bool {
	for _, seg := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if isBlocked(seg) {
			return true
		}
	}
	return false
}

type ListFilesTool struct{ FileTools }

func (ListFilesTool) Name() string           { return "list_files" }
func (ListFilesTool) RequiresApproval() bool { return false }

func (ListFilesTool) Spec() map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        "list_files",
			"description": "列出工作目录或指定子目录下的文件与目录。想读某个文件但不知道路径时, 先调用它。",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir": map[string]any{"type": "string", "description": "相对路径, 留空或 \".\" 表示项目根目录"},
				},
			},
		},
	}
}

func (t ListFilesTool) Run(args map[string]any) (string, error) {
	dir, _ := args["dir"].(string)
	if hasBlockedSegment(dir) {
		return "", errors.New("禁止访问敏感目录")
	}
	full, err := t.safePath(dir)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", errors.New("dir 不是目录")
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		return "", err
	}
	var lines []string
	for _, e := range entries {
		if isBlocked(e.Name()) {
			continue
		}
		mark := " "
		if e.IsDir() {
			mark = "/"
		}
		lines = append(lines, e.Name()+mark)
		if len(lines) >= MaxListItems {
			lines = append(lines, "...(结果过多, 已截断)")
			break
		}
	}
	if len(lines) == 0 {
		return "(空目录)", nil
	}
	return strings.Join(lines, "\n"), nil
}

type ReadFileTool struct{ FileTools }

func (ReadFileTool) Name() string           { return "read_file" }
func (ReadFileTool) RequiresApproval() bool { return false }

func (ReadFileTool) Spec() map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        "read_file",
			"description": "读取工作目录内某个文本文件的全部内容(带行号)。不能读 .env 等敏感文件, 也不能读超过 64KB 的文件。",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path": map[string]any{"type": "string", "description": "相对路径, 例如 step2/main.go"},
				},
				"required": []string{"path"},
			},
		},
	}
}

func (t ReadFileTool) Run(args map[string]any) (string, error) {
	rel, _ := args["path"].(string)
	full, err := t.safePath(rel)
	if err != nil {
		return "", err
	}
	if hasBlockedSegment(rel) || isBlocked(filepath.Base(full)) {
		return "", errors.New("禁止读取敏感文件或目录")
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", errors.New("这是目录, 请用 list_files 查看")
	}
	if info.Size() > MaxReadBytes {
		return "", fmt.Errorf("文件 %d 字节, 超过 %d 字节上限", info.Size(), MaxReadBytes)
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	for i, line := range lines {
		lines[i] = fmt.Sprintf("%4d | %s", i+1, line)
	}
	return strings.Join(lines, "\n"), nil
}

// WriteFileTool 是有副作用的工具: RequiresApproval() 返回 true,
// 必须由宿主在 Session.Approver 里展示预览并拿到用户同意才会执行。
type WriteFileTool struct{ FileTools }

func (WriteFileTool) Name() string           { return "write_file" }
func (WriteFileTool) RequiresApproval() bool { return true }

func (WriteFileTool) Spec() map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        "write_file",
			"description": "在工作目录内创建或覆盖一个文本文件。此操作需要用户确认, 请先把完整内容告诉用户。",
			"parameters": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":    map[string]any{"type": "string", "description": "相对路径, 例如 notes/todo.md"},
					"content": map[string]any{"type": "string", "description": "要写入的完整文本内容"},
				},
				"required": []string{"path", "content"},
			},
		},
	}
}

func (t WriteFileTool) Run(args map[string]any) (string, error) {
	rel, _ := args["path"].(string)
	content, _ := args["content"].(string)
	full, err := t.safePath(rel)
	if err != nil {
		return "", err
	}
	if hasBlockedSegment(rel) || isBlocked(filepath.Base(full)) {
		return "", errors.New("禁止写入敏感文件或目录")
	}
	if len(content) > MaxReadBytes*4 {
		return "", fmt.Errorf("内容 %d 字节, 超过 %d 字节上限", len(content), MaxReadBytes*4)
	}
	if err := os.WriteFile(full, []byte(content), 0644); err != nil {
		return "", err
	}
	return fmt.Sprintf("已写入 %s (%d 字节)", rel, len(content)), nil
}

// Preview 把长内容截断成适合屏幕展示的预览, 供审批提示使用
func Preview(s string, maxLines int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > maxLines {
		lines = append(lines[:maxLines], fmt.Sprintf("...(共 %d 行, 已截断)", len(strings.Split(s, "\n"))))
	}
	out := strings.Join(lines, "\n")
	if len([]rune(out)) > 600 {
		out = string([]rune(out)[:600]) + "..."
	}
	return out
}
