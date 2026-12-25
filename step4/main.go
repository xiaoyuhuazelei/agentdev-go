// 第 4 课: 多 Agent 协作 —— 一个规划者 + 一个执行者
//
// 核心思路: 把「派活」建模成工具。
//
//	规划者只持有 delegate_task 这一个工具, 负责拆任务、看回报、做总结;
//	执行者持有文件/计算/时间工具, 负责真正干活;
//	两者是独立的 agentcore.Session, 各有自己的 system 提示、消息历史与存档。
//
// 运行: go run ./step4                                 进入交互模式
//
//	go run ./step4 "先列目录, 再读出 step2/main.go 的行数"  单次提问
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
	executorTools := []agentcore.Tool{
		agentcore.ListFilesTool{FileTools: fs},
		agentcore.ReadFileTool{FileTools: fs},
		agentcore.WriteFileTool{FileTools: fs},
		agentcore.Calculator{},
		agentcore.NowTool{},
	}

	model := agentcore.NewModel(cfg)
	team := agentcore.NewTeam(model, model, executorTools)
	if cfg.Stream {
		team.SetStream(agentcore.PrintStreamChunk, agentcore.PrintStreamChunk)
	}

	// 交互模式才启用持久化: 规划者与执行者各存一份, 互不污染
	plannerPath, executorPath := resolveHistoryPaths(root)
	if len(os.Args) <= 1 && plannerPath != "" {
		if err := team.SetStore(
			agentcore.NewFileStore(plannerPath),
			agentcore.NewFileStore(executorPath),
		); err != nil {
			fmt.Println("加载团队存档失败:", err)
			return
		}
	}

	// 单次提问模式不挂确认钩子, 执行者的写文件工具默认拒绝(fail-closed)
	if len(os.Args) > 1 {
		q := strings.Join(os.Args[1:], " ")
		fmt.Println("规划者>")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		answer, err := team.Ask(ctx, q)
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

	// 交互模式挂载审批器: 执行者想写文件时展示预览, 敲 y 才放行
	team.SetApprover(func(tool string, args map[string]any) (bool, error) {
		agentcore.EnsureNewline()
		fmt.Printf("\n[审批请求/执行者] 模型想调用 %s\n", tool)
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

	fmt.Println("多 Agent 团队已启动, 工作目录:", root)
	if cfg.Thinking {
		fmt.Println("思考模式: 开启 (AGENT_THINKING=1)")
	} else {
		fmt.Println("思考模式: 关闭 (可用 AGENT_THINKING=1 开启)")
	}
	if plannerPath != "" {
		fmt.Printf("已恢复 %d 轮规划对话, 委派 %d 次\n",
			agentcore.CountUsers(team.Messages()), team.Delegations())
		fmt.Println("规划者存档:", plannerPath)
		fmt.Println("执行者存档:", executorPath)
	} else {
		fmt.Println("持久化已关闭 (AGENT_HISTORY_FILE=off)")
	}
	fmt.Println("输入任务开始协作; /history 查看状态; /reset 清空记忆与存档; /quit 退出; Ctrl+C 中断本轮")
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
			team.Reset()
			fmt.Println("团队记忆已清空, 存档已同步")
			continue
		case "/history":
			fmt.Printf("规划者上下文 %d 条消息 / %d 轮提问; 本轮委派 %d 次\n",
				len(team.Messages()), agentcore.CountUsers(team.Messages()), team.Delegations())
			fmt.Printf("执行者上下文 %d 条消息\n", len(team.Executor.Messages()))
			continue
		}
		fmt.Println("规划者>")
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		answer, err := team.Ask(ctx, line)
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

// resolveHistoryPaths 决定两个角色的存档路径; 返回 "" 表示关闭持久化
func resolveHistoryPaths(root string) (planner, executor string) {
	custom := strings.TrimSpace(os.Getenv("AGENT_HISTORY_FILE"))
	switch strings.ToLower(custom) {
	case "off", "none", "0":
		return "", ""
	case "":
		planner = filepath.Join(root, ".agent", "team-planner.jsonl")
	default:
		planner = custom
		if !filepath.IsAbs(planner) {
			planner = filepath.Join(root, planner)
		}
	}
	executor = strings.TrimSuffix(planner, ".jsonl") + "-executor.jsonl"
	return planner, executor
}
