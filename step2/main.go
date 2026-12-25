// 第 2 课: 第一次接入真实大模型
//
// 公共机制(配置、API 客户端、工具接口、Agent 循环)已抽到 agentcore 包,
// 这个文件只剩「读配置 + 装配工具 + 提问」三步, 一目了然。
package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"agentdev/agentcore"
)

func main() {
	cfg, err := agentcore.LoadConfig()
	if err != nil {
		fmt.Println("配置错误:", err)
		return
	}

	question := "123 乘以 456 等于多少? 现在几点?"
	if len(os.Args) > 1 {
		question = strings.Join(os.Args[1:], " ")
	}

	model := agentcore.NewModel(cfg)
	tools := []agentcore.Tool{agentcore.Calculator{}, agentcore.NowTool{}}
	session := agentcore.NewSession(model, tools)
	if cfg.Stream {
		session.SetStream(agentcore.PrintStreamChunk)
	}

	fmt.Println("问题:", question)
	fmt.Println("回答:")
	answer, err := session.Ask(context.Background(), question)
	if err != nil {
		fmt.Println("失败:", err)
		return
	}
	if cfg.Stream {
		agentcore.EnsureNewline()
	} else {
		fmt.Println(answer)
	}
}
