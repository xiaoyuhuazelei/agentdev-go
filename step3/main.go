// 第 3 课: 读/写本地文件工具 + 多轮对话记忆 + 对话持久化
//
// 文件工具已抽到 agentcore/filetool.go, 这个文件只剩入口与交互:
//   - 装配工具、审批预览、持久化存档
//   - 复用 agentcore.Session 实现多轮对话
//
// 运行: go run ./step3                            进入多轮对话
//
//	go run ./step3 "step2/main.go 里有什么?"   单次提问
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"agentdev/agentcore"
)

func main() {
	cfg, err := agentcore.LoadConfig()
	if err != nil {
		fmt.Println("配置错误:", err)
		return
	}
	root, err := os.Getwd()
	if err != nil {
		fmt.Println("获取工作目录失败:", err)
		return
	}

	fs := agentcore.FileTools{Root: root}
	tools := []agentcore.Tool{
		agentcore.ListFilesTool{FileTools: fs},
		agentcore.ReadFileTool{FileTools: fs},
		agentcore.WriteFileTool{FileTools: fs},
		agentcore.Calculator{},
		agentcore.NowTool{},
	}
	session := agentcore.NewSession(agentcore.NewModel(cfg), tools)
	if cfg.Stream {
		session.SetStream(agentcore.PrintStreamChunk)
	}

	// 交互模式才启用持久化; 单次提问不落盘, 避免污染历史
	historyPath := ""
	if len(os.Args) <= 1 {
		custom := strings.TrimSpace(os.Getenv("AGENT_HISTORY_FILE"))
		switch strings.ToLower(custom) {
		case "off", "none", "0":
			// 显式关闭持久化
		case "":
			historyPath = filepath.Join(root, ".agent", "history.jsonl")
		default:
			historyPath = custom
			if !filepath.IsAbs(historyPath) {
				historyPath = filepath.Join(root, historyPath)
			}
		}
		if historyPath != "" {
			if err := session.SetStore(agentcore.NewFileStore(historyPath)); err != nil {
				fmt.Println("加载对话存档失败:", err)
				fmt.Println("请检查或删除存档文件后重试:", historyPath)
				return
			}
		}
	}

	// 单次提问模式: 不挂载确认钩子, 写文件等危险工具默认拒绝(fail-closed)
	if len(os.Args) > 1 {
		q := strings.Join(os.Args[1:], " ")
		fmt.Println("助手>")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		answer, err := session.Ask(ctx, q)
		stop()
		if err != nil {
			if errors.Is(err, context.Canceled) {
				fmt.Println("\n[已中断] 本轮已取消")
				return
			}
			fmt.Println("失败:", err)
			return
		}
		if cfg.Stream {
			agentcore.EnsureNewline()
		} else {
			fmt.Println(answer)
		}
		return
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	// 交互模式挂载确认钩子: 展示预览, 用户敲 y 才放行
	session.SetApprover(func(tool string, args map[string]any) (bool, error) {
		agentcore.EnsureNewline()
		fmt.Printf("\n[审批请求] 模型想调用 %s\n", tool)
		if tool == "write_file" {
			path, _ := args["path"].(string)
			content, _ := args["content"].(string)
			fmt.Printf("  目标文件: %s\n", path)
			fmt.Printf("  内容预览:\n%s\n", agentcore.Preview(content, 12))
		} else {
			b, _ := json.MarshalIndent(args, "", "  ")
			fmt.Printf("  参数: %s\n", string(b))
		}
		fmt.Print("  允许执行吗? [y/N] ")
		if !scanner.Scan() {
			return false, errors.New("输入已结束")
		}
		ans := strings.ToLower(strings.TrimSpace(scanner.Text()))
		return ans == "y" || ans == "yes", nil
	})

	fmt.Println("Agent 已启动, 工作目录:", root)
	if cfg.Thinking {
		fmt.Println("思考模式: 开启 (AGENT_THINKING=1)")
	} else {
		fmt.Println("思考模式: 关闭 (可用 AGENT_THINKING=1 开启)")
	}
	if historyPath != "" {
		turns := agentcore.CountUsers(session.Messages())
		if turns > 0 {
			fmt.Printf("已恢复 %d 轮历史对话, 存档: %s\n", turns, historyPath)
		} else {
			fmt.Println("新会话, 对话将保存到:", historyPath)
		}
	} else {
		fmt.Println("持久化已关闭 (AGENT_HISTORY_FILE=off)")
	}
	fmt.Println("输入问题开始对话; /history 查看记忆与存档; /reset 清空记忆与存档; /quit 退出")
	for {
		fmt.Print("\n你> ")
		if !scanner.Scan() {
			break
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		switch line {
		case "/quit", "/exit":
			fmt.Println("再见")
			return
		case "/reset":
			session.Reset()
			fmt.Println("对话记忆已清空, 存档已同步")
			continue
		case "/history":
			msgs := session.Messages()
			fmt.Printf("当前上下文共 %d 条消息, %d 轮提问\n", len(msgs), agentcore.CountUsers(msgs))
			if historyPath != "" {
				if session.LastSaveErr != nil {
					fmt.Println("存档最近一次保存失败:", session.LastSaveErr)
				} else {
					fmt.Println("存档:", historyPath)
				}
			}
			continue
		}
		fmt.Println("助手>")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		answer, err := session.Ask(ctx, line)
		stop()
		if err != nil {
			if errors.Is(err, context.Canceled) {
				fmt.Println("\n[已中断] 本轮取消, 已完成的进度已保存; 可继续提问")
				continue
			}
			fmt.Println("失败:", err)
			continue
		}
		if cfg.Stream {
			agentcore.EnsureNewline()
		} else {
			fmt.Println(answer)
		}
	}
}
