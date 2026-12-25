package agentcore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// DeepSeekModel 调用 OpenAI 兼容的 chat/completions 接口
// (DeepSeek 官方 / OpenCode Go 都适用)
type DeepSeekModel struct {
	Client    *http.Client
	APIKey    string
	BaseURL   string
	Model     string
	SessionID string

	// Thinking 控制请求体是否带 thinking 字段:
	// false(默认) 带 {"type":"disabled"} 走快模式; true 时不带该字段, 交给模型默认(深度思考)。
	Thinking bool

	// 重试策略: 0 值会使用下面的默认配置
	MaxRetries     int           // 最多重试次数(不含首次请求), 默认 3
	BaseDelay      time.Duration // 首次退避基准, 默认 500ms
	MaxDelay       time.Duration // 退避上限, 默认 8s
	RequestTimeout time.Duration // 单次 HTTP 请求超时, 默认 60s
	OnRetry        func(attempt int, wait time.Duration, reason string)
}

const (
	defaultMaxRetries     = 3
	defaultBaseDelay      = 500 * time.Millisecond
	defaultMaxDelay       = 8 * time.Second
	defaultRequestTimeout = 60 * time.Second
)

type chatResponse struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content   string     `json:"content"`
			ToolCalls []ToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// apiError 把 HTTP 状态码与网络错误装进同一个错误类型, 供重试策略判断
type apiError struct {
	StatusCode int
	Body       string
	Err        error
	RetryAfter time.Duration
}

func (e *apiError) Error() string {
	if e.Err != nil {
		return "请求失败: " + e.Err.Error()
	}
	if e.Body != "" {
		return fmt.Sprintf("API 返回 %d: %s", e.StatusCode, e.Body)
	}
	return fmt.Sprintf("API 返回 %d", e.StatusCode)
}

func (e *apiError) Unwrap() error { return e.Err }

func (m *DeepSeekModel) maxRetries() int {
	if m.MaxRetries < 0 {
		return 0
	}
	if m.MaxRetries == 0 {
		return defaultMaxRetries
	}
	return m.MaxRetries
}

func (m *DeepSeekModel) baseDelay() time.Duration {
	if m.BaseDelay <= 0 {
		return defaultBaseDelay
	}
	return m.BaseDelay
}

func (m *DeepSeekModel) maxDelay() time.Duration {
	if m.MaxDelay <= 0 {
		return defaultMaxDelay
	}
	return m.MaxDelay
}

func (m *DeepSeekModel) client() *http.Client {
	if m.Client != nil {
		return m.Client
	}
	timeout := m.RequestTimeout
	if timeout <= 0 {
		timeout = defaultRequestTimeout
	}
	return &http.Client{Timeout: timeout}
}

// buildBody 构造 chat/completions 请求体, stream 决定走普通 JSON 还是 SSE
func (m *DeepSeekModel) buildBody(messages []ChatMessage, tools []Tool, stream bool) map[string]any {
	body := map[string]any{
		"model":    m.Model,
		"messages": messages,
		"stream":   stream,
	}
	// 默认关闭思考模式; 开启时干脆不发 thinking 字段, 由端点按模型默认行为处理
	if !m.Thinking {
		body["thinking"] = map[string]any{"type": "disabled"}
	}
	if len(tools) > 0 {
		specs := make([]map[string]any, 0, len(tools))
		for _, t := range tools {
			specs = append(specs, t.Spec())
		}
		body["tools"] = specs
	}
	return body
}

// Chat 非流式调用, 一次拿到完整回答
func (m *DeepSeekModel) Chat(ctx context.Context, messages []ChatMessage, tools []Tool) (ChatMessage, error) {
	var msg ChatMessage
	err := m.request(ctx, m.buildBody(messages, tools, false), func(resp *http.Response) error {
		raw, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return &apiError{Err: readErr}
		}
		var cr chatResponse
		if err := json.Unmarshal(raw, &cr); err != nil {
			return fmt.Errorf("解析响应失败: %w", err)
		}
		if cr.Error != nil {
			return errors.New(cr.Error.Message)
		}
		if len(cr.Choices) == 0 {
			return errors.New("响应里没有 choices")
		}
		reply := cr.Choices[0].Message
		msg = ChatMessage{Role: "assistant", Content: reply.Content, ToolCalls: reply.ToolCalls}
		return nil
	})
	return msg, err
}

// ChatStream 流式调用: 每收到一段文本就回调 onDelta, 最终返回拼装完整的消息。
// 拿到 HTTP 200 之后流若中断不会重试, 否则会把已显示的文本再吐一遍。
func (m *DeepSeekModel) ChatStream(ctx context.Context, messages []ChatMessage, tools []Tool, onDelta func(string)) (ChatMessage, error) {
	if onDelta == nil {
		onDelta = func(string) {}
	}
	var msg ChatMessage
	err := m.request(ctx, m.buildBody(messages, tools, true), func(resp *http.Response) error {
		var err error
		msg, err = consumeSSE(resp.Body, onDelta)
		return err
	})
	return msg, err
}

// request 统一处理重试: 只有 HTTP 层错误(尚未拿到 200)才重试, consume 的错误原样返回。
func (m *DeepSeekModel) request(ctx context.Context, body map[string]any, consume func(*http.Response) error) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	client := m.client()
	maxRetries := m.maxRetries()

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		resp, err := m.doRequest(ctx, client, payload)
		if err == nil {
			cerr := consume(resp)
			resp.Body.Close()
			return cerr
		}
		if attempt == maxRetries {
			return err
		}
		retryable, reason, after := retryDecision(err)
		// 外部 ctx 已取消/整体超时时, 不再继续退避
		if !retryable || ctx.Err() != nil {
			return err
		}

		wait := m.backoff(attempt)
		if after > 0 {
			// 尊重服务端 Retry-After, 但封顶避免异常值把程序卡住
			if cap := m.maxDelay(); after > cap {
				after = cap
			}
			wait = after
		}
		if m.OnRetry != nil {
			m.OnRetry(attempt+1, wait, reason)
		}
		if err := waitRetry(ctx, wait); err != nil {
			return err
		}
	}
	return errors.New("重试循环异常结束")
}

// doRequest 发起一次 HTTP 请求。每次重试都重新构造 Request,
// 因为请求体(bytes.Reader)读完一次就耗尽了, 复用会导致后续请求发空 body。
func (m *DeepSeekModel) doRequest(ctx context.Context, client *http.Client, payload []byte) (*http.Response, error) {
	endpoint := strings.TrimRight(m.BaseURL, "/")
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+m.APIKey)
	req.Header.Set("User-Agent", "agentdev-go/1.0")
	if strings.Contains(m.BaseURL, "opencode.ai") {
		session := m.SessionID
		if session == "" {
			session = "agentdev-go-lesson"
		}
		req.Header.Set("x-opencode-session", session)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, &apiError{Err: err}
	}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, &apiError{
			StatusCode: resp.StatusCode,
			Body:       string(raw),
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
		}
	}
	return resp, nil
}

// retryDecision 返回 (是否可重试, 原因, 服务端建议等待时间)
func retryDecision(err error) (bool, string, time.Duration) {
	var ae *apiError
	if errors.As(err, &ae) {
		if ae.StatusCode == http.StatusTooManyRequests {
			return true, "HTTP 429 限流", ae.RetryAfter
		}
		if ae.StatusCode >= 500 && ae.StatusCode < 600 {
			return true, fmt.Sprintf("HTTP %d 服务暂时不可用", ae.StatusCode), 0
		}
		if ae.Err != nil {
			var ne net.Error
			if errors.As(ae.Err, &ne) && ne.Timeout() {
				return true, "请求超时", 0
			}
			if errors.Is(ae.Err, context.DeadlineExceeded) {
				return true, "请求超时", 0
			}
			// 其他网络错误(连接重置、DNS 抖动等)也值得重一次
			return true, "网络错误", 0
		}
		return false, "", 0 // 400 / 401 / 404 等客户端错误, 重试也没用
	}
	return false, "", 0
}

// backoff 指数退避: base * 2^attempt, 封顶并加 ±20% 抖动防惊群
func (m *DeepSeekModel) backoff(attempt int) time.Duration {
	d := m.baseDelay()
	cap := m.maxDelay()
	for i := 0; i < attempt; i++ {
		if d >= cap {
			d = cap
			break
		}
		d *= 2
		if d > cap {
			d = cap
		}
	}
	factor := 0.8 + 0.4*rand.Float64()
	return time.Duration(float64(d) * factor)
}

func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if sec, err := strconv.Atoi(v); err == nil && sec > 0 {
		return time.Duration(sec) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func waitRetry(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
