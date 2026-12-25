// Package agentcore 收纳各课共用的核心部件: 配置、API 客户端、工具接口和 Agent 循环。
// step2 / step3 只负责自己的工具与入口, 重复的机制全都放这里。
package agentcore

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// Config 来自环境变量或项目根目录的 .env, 详见 CONFIG.md
type Config struct {
	APIKey    string
	BaseURL   string
	Model     string
	SessionID string
	Stream    bool // 默认 true, AGENT_STREAM=0/false 可关闭
	Thinking  bool // 默认 false(请求体带 thinking: disabled), AGENT_THINKING=1/true/on 开启深度思考
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func LoadConfig() (Config, error) {
	_ = loadDotEnv(".env")
	stream := true
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AGENT_STREAM"))) {
	case "0", "false", "no", "off":
		stream = false
	}
	cfg := Config{
		APIKey:    strings.TrimSpace(os.Getenv("DEEPSEEK_API_KEY")),
		BaseURL:   strings.TrimSpace(os.Getenv("DEEPSEEK_BASE_URL")),
		Model:     strings.TrimSpace(os.Getenv("DEEPSEEK_MODEL")),
		SessionID: strings.TrimSpace(os.Getenv("AGENT_SESSION_ID")),
		Stream:    stream,
		Thinking:  truthy(os.Getenv("AGENT_THINKING")),
	}
	if cfg.APIKey == "" {
		return cfg, errors.New("没找到 DEEPSEEK_API_KEY, 请看 CONFIG.md 配置 .env")
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.deepseek.com"
	}
	if cfg.Model == "" {
		if strings.Contains(cfg.BaseURL, "opencode.ai") {
			cfg.Model = "deepseek-v4.1-flash"
		} else {
			cfg.Model = "deepseek-flash"
		}
	}
	if cfg.SessionID == "" {
		cfg.SessionID = "agentdev-go-lesson"
	}
	return cfg, nil
}

// 极简 .env 解析: 每行 KEY=VALUE, # 开头是注释; 环境变量优先
func loadDotEnv(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		v = strings.Trim(v, `"'`)
		if os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
	return nil
}

// NewModel 按配置构造一个模型客户端, 并挂上默认的重试日志回调
func NewModel(cfg Config) *DeepSeekModel {
	return &DeepSeekModel{
		APIKey:    cfg.APIKey,
		BaseURL:   cfg.BaseURL,
		Model:     cfg.Model,
		SessionID: cfg.SessionID,
		Thinking:  cfg.Thinking,
		OnRetry: func(attempt int, wait time.Duration, reason string) {
			fmt.Printf("  [重试 %d] %s, 等待 %s\n", attempt, reason, wait.Round(time.Millisecond))
		},
	}
}
