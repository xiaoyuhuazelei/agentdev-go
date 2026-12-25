# Agent 练手项目：模型接入配置说明

适用于 `step2`、`step3` 及后续课程。代码不把密钥写死在源码里，统一通过环境变量或项目根目录的 `.env` 读取。

## 1. 快速开始

项目根目录已有 `.env.example`（模板）和 `.env`（本机实际配置，已被 `.gitignore` 忽略）。

```bash
# 1) 复制模板
cp .env.example .env

# 2) 按下面「配置模板」填好对应的一套

# 3) 检查并运行
go vet ./...
go test -v ./step2
go run ./step2 "123 乘以 456 等于多少? 现在几点?"
```

成功时应该看到工具调用轨迹和最终回答：

```
  [第 1 步] 调用工具: calculator({"a": 123, "b": 456, "op": "*"})
           结果: 56088
  [第 2 步] 调用工具: now({})
           结果: 2026-12-25T15:59:42+08:00
  [第 2 步] 回答: 123 × 456 = 56088。当前时间是 2026年12月25日 15:59:42（UTC+8）。
```

## 2. 两套配置模板

二选一，复制到 `.env` 并把占位符换成自己的密钥。

### 方案 A：OpenCode Go（当前可用）

适合 `oc_sk_` 开头的密钥，端点为 `https://opencode.ai/inference/go/openai/v1/chat/completions`。

```dotenv
DEEPSEEK_API_KEY=oc_sk_你的密钥
DEEPSEEK_BASE_URL=https://opencode.ai/inference/go/openai/v1/chat/completions
DEEPSEEK_MODEL=deepseek-v4.1-flash
AGENT_SESSION_ID=agentdev-go-lesson
```

### 方案 B：DeepSeek 官方

适合 `sk-` 开头的密钥，需在 https://platform.deepseek.com/api_keys 创建。

```dotenv
DEEPSEEK_API_KEY=sk-你的密钥
DEEPSEEK_BASE_URL=https://api.deepseek.com
DEEPSEEK_MODEL=deepseek-flash
```

### 用环境变量代替 .env

不想落盘文件时，也可以直接设环境变量（环境变量优先于 `.env`）：

```bash
# Git Bash / macOS / Linux
export DEEPSEEK_API_KEY="sk-你的密钥"
export DEEPSEEK_BASE_URL="https://api.deepseek.com"
export DEEPSEEK_MODEL="deepseek-flash"
go run ./step2
```

```powershell
# Windows PowerShell
$env:DEEPSEEK_API_KEY = "sk-你的密钥"
$env:DEEPSEEK_BASE_URL = "https://api.deepseek.com"
$env:DEEPSEEK_MODEL = "deepseek-flash"
go run ./step2
```

## 3. 环境变量说明

| 变量 | 必填 | 默认值 | 说明 |
|---|---|---|---|
| `DEEPSEEK_API_KEY` | 是 | 无 | 鉴权密钥；留置空会直接报「没找到 DEEPSEEK_API_KEY」 |
| `DEEPSEEK_BASE_URL` | 否 | `https://api.deepseek.com` | 可填 base 地址，也可填完整的 `/chat/completions` 地址；代码会自动补路径 |
| `DEEPSEEK_MODEL` | 否 | 按端点自动选 | 含 `opencode.ai` 时默认 `deepseek-v4.1-flash`，否则默认 `deepseek-flash` |
| `AGENT_SESSION_ID` | 否 | `agentdev-go-lesson` | 发给 OpenCode Go 的稳定会话 ID，用于路由与 prompt 缓存 |
| `AGENT_STREAM` | 否 | `true` | 流式输出开关；设为 `0` / `false` / `no` / `off` 时改为整段输出 |
| `AGENT_THINKING` | 否 | `false` | 思考模式开关；默认请求体带 `thinking: {"type":"disabled"}`，设为 `1` / `true` / `on` 时不再发该字段，走模型默认的深度思考（回答更慢、更耗 token） |
| `AGENT_HISTORY_FILE` | 否 | `.agent/history.jsonl` | 交互模式对话存档路径（相对路径基于项目根目录）；`step4` 用它作规划者存档并额外生成执行者存档；设为 `off` / `none` / `0` 可关闭持久化 |

## 4. 两个端点的关键差异

| 项目 | OpenCode Go | DeepSeek 官方 |
|---|---|---|
| 密钥前缀 | `oc_sk_` | `sk-` |
| 请求地址 | `https://opencode.ai/inference/go/openai/v1/chat/completions` | `https://api.deepseek.com/chat/completions` |
| 模型 ID | `deepseek-v4.1-flash`、`deepseek-v4-pro` 等 | `deepseek-flash`、`deepseek-v4-pro` |
| 额外请求头 | 必须 `x-opencode-session` + 自定义 `User-Agent` | 无 |
| 查询模型列表 | `GET https://opencode.ai/inference/go/openai/v1/models`（带 Bearer 头） | 文档站查看 |

代码在 `agentcore/model.go` 的 `DeepSeekModel.Chat` 中按 `BaseURL` 是否包含 `opencode.ai` 自动处理请求头，所以切换端点不需要改代码。

> OpenCode Go 的 `x-opencode-session` 要求每个对话保持稳定值。若在同一会话里连续多轮请求却每次换 ID，会失去缓存优化；想开新对话时再改 `AGENT_SESSION_ID`。

## 5. 代码如何读取配置

- `agentcore.LoadConfig()`（`agentcore/config.go`）：先调用 `loadDotEnv(".env")`，再读 `os.Getenv`；因此环境变量优先级高于 `.env`
- `loadDotEnv()`：极简解析，每行 `KEY=VALUE`，`#` 开头为注释，自动去掉引号与首尾空格
- `DeepSeekModel.Chat()` / `ChatStream()`：
  - 若 `BaseURL` 不以 `/chat/completions` 结尾，自动拼上
  - 思考模式默认关闭：请求体带 `thinking: {"type": "disabled"}`（响应快、结构简单）；`AGENT_THINKING=1` 时**不发**该字段，交给端点按模型默认处理（深度思考，见 `DeepSeekModel.Thinking`）；`stream` 分别为 `false` / `true`
  - 有工具时附加 `tools`（JSON Schema 数组）
  - 按端点自动加 `User-Agent: agentdev-go/1.0` 与 `x-opencode-session`
  - 两者共用 `request()` 的重试循环与 `doRequest()` 的请求构造

## 6. 常见报错速查

| 现象 | 原因 | 处理 |
|---|---|---|
| `400 MissingSessionID` | 直连 OpenCode Go 但没带 `x-opencode-session` | 用 `agentcore.NewModel` 的封装，或自己补上该请求头 |
| `401 authentication_error` | 密钥无效，或密钥与端点平台不匹配 | 检查 `oc_sk_` 对应 OpenCode Go、`sk-` 对应 DeepSeek 官方 |
| `404 Not Found` | `base_url` 路径重复或缺失 `/v1` | 确认最终请求地址以单个 `/chat/completions` 结尾 |
| 连接超时 | 网络到该端点不通 | 检查代理或换可用端点 |
| `超过最大步数 8` | 模型反复调用工具、没给出最终答案 | 调大 `agentcore.Session.maxSteps`，或精简 system 提示词与工具描述 |
| `429` / 请求超时 | 限流或网络抖动 | 客户端已自动指数退避重试，最多 3 次；耗尽后才会报错，可调大 `MaxRetries` |

## 7. 安全提醒

- `.env` 与 `.agent/` 都已列入 `.gitignore`，不会随 git 提交；不要把密钥写进 `.go` 源码或文档
- 对话存档是明文 JSONL，可能包含项目代码与提问内容；文件权限 `0600`、目录 `0700`，且文件工具禁止读写 `.agent/`，避免 Agent 篡改自己的历史
- 密钥一旦怀疑泄露，立即到对应平台控制台撤销并重新创建
- `agentcore/*_test.go` 都使用本地 `httptest` 假服务器与临时目录验证协议，不消耗真实额度，可以放心重复运行

## 8. 运行第 3 课（文件工具 + 多轮对话）

```bash
go test -v ./...                   # 离线验证全部包(协议、记忆、文件安全)
go run ./step3                     # 进入交互对话
go run ./step3 "step2/main.go 里做了什么?"   # 单次提问
```

交互模式内置命令：

| 命令 | 作用 |
|---|---|
| `/history` | 查看当前上下文消息条数、提问轮数与存档路径（保存失败时显示原因） |
| `/reset` | 清空对话记忆并同步清空存档（保留 system 提示） |
| `/quit` / `/exit` | 退出 |

文件工具的安全边界（由 `FileTools.safePath` 在代码层强制，不依赖提示词约束）：

- 只能访问**启动 `go run` 时所在目录**内的文件，只接受相对路径
- 拒绝 `..` 路径穿越与绝对路径；路径解析后再次用 `filepath.Rel` 校验仍在根目录内
- `.git`、`.env`、`.workbuddy`、`.agent`、`node_modules`、`vendor` 不展示也不允许读取；检查路径**每一段**，防止 `.agent/history.jsonl` 这类「黑名单目录下的普通文件名」绕过
- 单文件最多读 64 KB，目录最多列 100 项
- 多轮记忆由 `agentcore.Session.messages` 持有，最多保留最近 6 轮提问；裁剪切点固定在 `role=user` 处，不会拆散 `assistant(tool_calls)` 与 `tool` 消息的配对

## 9. 项目结构与 agentcore 包

```text
.
├── agentcore/            # 各课共用的核心包(import "agentdev/agentcore")
│   ├── config.go         # Config、LoadConfig、NewModel
│   ├── message.go        # ChatMessage、ToolCall
│   ├── model.go          # DeepSeekModel.Chat/ChatStream、HTTP 调用、端点差异、指数退避重试
│   ├── stream.go         # SSE 解析、文本 delta 回调、tool_calls 分片拼接
│   ├── store.go          # Store 接口、FileStore(JSONL/原子替换/配对校验)
│   ├── filetool.go       # FileTools、list_files/read_file/write_file、Preview
│   ├── team.go           # Team、DelegateTool、DefaultPlanner/ExecutorPrompt、IndentDelta
│   ├── tool.go           # Tool、ContextTool 可选接口、ApprovalFunc、Calculator、NowTool
│   ├── session.go        # Session 循环、AskOnce、Reset、trim、确认闸门、流式与存档
│   ├── agentcore_test.go # 协议/记忆/配对/确认钩子离线测试
│   ├── filetool_test.go  # 文件安全边界与写入测试
│   ├── retry_test.go     # 429/超时/400/重试耗尽/ctx 取消离线测试
│   ├── stream_test.go    # SSE 文本/工具分片/429 重试/流中断离线测试
│   ├── store_test.go     # 存档往返/重启恢复/裁剪与重置/损坏存档离线测试
│   └── team_test.go      # 委派闭环/审批透传/上限与取消/角色前缀离线测试
├── step1/main.go         # 最小 ReAct 循环(假模型, 无 API 依赖)
├── step2/main.go         # 真实模型入口
├── step3/main.go         # 单 Agent + 文件工具 + 交互入口
├── step4/main.go         # 多 Agent 协作入口(规划者 + 执行者)
├── .env / .env.example   # 本机配置 / 配置模板
└── CONFIG.md             # 本文档
```

新增自己的工具时，只需实现 `agentcore.Tool` 的四个方法（`Name`、`Spec`、`RequiresApproval`、`Run`），再把它加进 `tools` 切片即可，不用改动循环逻辑。

## 10. 执行前确认机制（审批钩子）

`agentcore.Tool` 通过 `RequiresApproval() bool` 声明工具是否有副作用；`Session.Approver` 是宿主提供的确认回调：

```go
type ApprovalFunc func(tool string, args map[string]any) (bool, error)
```

| 工具 | `RequiresApproval()` | 说明 |
|---|---|---|
| `calculator`、`now` | `false` | 只读/无副作用，直接执行 |
| `list_files`、`read_file` | `false` | 只读，受 `safePath` 边界约束 |
| `write_file` | `true` | 会修改磁盘，执行前必须审批 |

关键行为：

- **fail-closed（默认拒绝）**：未调用 `session.SetApprover(...)` 时，所有需确认工具一律不执行。因此 `go run ./step3 "问题"` 单次提问模式永远无法偷偷写文件
- **不中断协议**：用户拒绝或审批出错时，拒绝文本作为 `role:"tool"` 消息回传给模型，保证 `tool_call_id` 配对完整；模型被要求如实告知用户且不要重试
- **交互模式**：`go run ./step3` 会挂载审批器，展示目标路径与内容预览，敲 `y` 或 `yes` 放行，其余输入（含直接回车）视为拒绝

```text
[需确认] write_file({"content": "hello agent\n", "path": "approve-demo.txt"})
[审批请求] 模型想调用 write_file
  目标文件: approve-demo.txt
  内容预览:
hello agent
  允许执行吗? [y/N] y
```

## 11. API 重试策略（指数退避）

`agentcore/model.go` 在 `DeepSeekModel.Chat` 外层包了一层重试，针对大模型接口常见的瞬时故障：

| 情况 | 是否重试 | 说明 |
|---|---|---|
| `429 Too Many Requests` | 是 | 优先按响应头 `Retry-After`（秒数或 HTTP-date）等待 |
| `5xx` | 是 | 服务端临时不可用 |
| 请求超时 / 网络连接错误 | 是 | 由 `net.Error.Timeout()` 或 `context.DeadlineExceeded` 判定 |
| `400 / 401 / 404` 等 | 否 | 客户端错误，重试无意义，立即返回 |

默认参数（`DeepSeekModel` 字段，可按需覆盖）：

| 字段 | 默认值 | 含义 |
|---|---|---|
| `MaxRetries` | `3` | 最多重试次数（不含首次请求），设 `-1` 可禁用 |
| `BaseDelay` | `500ms` | 首次退避基准，之后按 `base × 2^attempt` 增长 |
| `MaxDelay` | `8s` | 退避上限（也用于限制 `Retry-After` 的异常大值） |
| `RequestTimeout` | `60s` | 单次 HTTP 请求超时 |
| `OnRetry` | 打印日志 | 每次重试的回调，可置 `nil` 静默 |

实现要点：

- 每次重试都重新构造 `http.Request`，因为 `bytes.Reader` 请求体读完一次就耗尽，不能复用
- 退避加 ±20% 随机抖动，避免多个客户端同时重试造成惊群
- 等待使用 `time.NewTimer` + `select <-ctx.Done()`，外部取消或整体超时会立刻中止，不会傻等
- `NewModel(cfg)` 会挂上默认重试日志，例如：`[重试 1] HTTP 429 限流, 等待 512ms`

## 12. 流式输出（SSE）

默认开启流式，回答逐段出现，不用等整段生成完。想关掉对照，在 `.env` 设 `AGENT_STREAM=0`，或运行前加环境变量 `AGENT_STREAM=0`。

**代码层次**

| 层 | 变化 |
|---|---|
| `DeepSeekModel.ChatStream` | 请求体带 `stream: true`，边读 SSE 边调 `onDelta(chunk)`，最后返回拼装完整的 `ChatMessage` |
| `consumeSSE`（`agentcore/stream.go`） | 解析 `data:` 事件，文本走 `delta.content`，工具调用走 `delta.tool_calls` |
| `toolCallAccum` | 按 `index` 把分散在多个分片里的 `id` / `function.name` / `function.arguments` 拼回完整 `ToolCall` |
| `Session.SetStream` | 宿主把 `onDelta` 设为 `fmt.Print`；最终返回值仍是完整字符串，调用方无需改逻辑 |

**三个容易踩的坑**

1. **工具调用也是流式的**：`id` 和 `name` 通常只在首片出现，`arguments` 被切成多段（例如 `{"a":`、`123,"b":456}`）。必须按 `index` 累积，再按 `index` 排序输出，否则 `tool_call_id` 对不上，下一轮 API 直接 400
2. **重试边界放在 HTTP 200 之前**：拿到 200 之前的 429 / 5xx / 超时照旧指数退避重试；一旦开始吐字，流中途断开**不重试**，否则已显示的文本会重复出现。此时报错并提示「已输出的内容可能不完整」
3. **协议收尾**：以 `data: [DONE]` 为正常结束标志；`: heartbeat` 注释行与跨行 `data:` 事件都要能处理，没收到 `[DONE]` 视为中断

实际运行效果（流式 + 工具调用）：

```text
问题: 123 乘以 456 等于多少?
回答:

  [工具] calculator({"a": 123, "b": 456, "op": "*"})
         -> 56088
123 × 456 = 56088
```

`step2`、`step3` 都默认流式；`Session.Stream` 与 `Approver`（写文件审批）互不冲突，需确认工具仍会先弹预览再放行。

## 13. 对话持久化（存档）

交互模式（`go run ./step3`）默认把完整对话存到 `.agent/history.jsonl`，重启进程后自动恢复；单次提问模式不落盘，避免污染历史。

**存储格式：JSONL**

每条 `ChatMessage` 序列化成一行 JSON。消息内容里的换行会被 JSON 转义成 `\n`，所以一条消息恒占一行，坏了能直接定位到第几行。读回时逐行反序列化，并校验 `assistant(tool_calls)` 与 `tool` 消息的 ID 配对；不匹配直接报「存档工具消息配对异常」，不会把错位上下文发给 API。

**原子写入**

`FileStore.Save` 先写同目录的 `history.jsonl.tmp`，再用 `os.Rename` 覆盖目标文件：即使写到一半断电或进程崩溃，旧存档也完好无损，不会留下半截文件。目录权限 `0700`、文件权限 `0600`。

**Session 集成**

| 方法 / 字段 | 作用 |
|---|---|
| `Store` 接口 | `Load() ([]ChatMessage, error)` + `Save([]ChatMessage) error`，可替换为数据库或云存储 |
| `NewFileStore(path)` | 基于本地 JSONL 文件的实现 |
| `Session.SetStore(st)` | 挂载存档并加载历史；首条 system 会同步为当前代码里的提示词；文件不存在视为新会话 |
| `Session.persist()` | 每轮 `Ask` 成功结束（含 `trim()` 之后）与 `Reset()` 时自动落盘 |
| `Session.LastSaveErr` | 保存失败时不吞掉回答，只记录错误并打印 `[警告]`，宿主可在 `/history` 查看 |

**使用与开关**

```bash
go run ./step3                              # 默认存档到 .agent/history.jsonl
AGENT_HISTORY_FILE=notes/chat.jsonl go run ./step3   # 自定义路径(相对项目根目录)
AGENT_HISTORY_FILE=off go run ./step3       # 关闭持久化
```

启动时打印「已恢复 N 轮历史对话」或「新会话, 对话将保存到 ...」；`/reset` 会同时清空内存与存档。`.agent/` 已列入 `.gitignore`，且文件工具的安全边界禁止读取和写入 `.agent/`，防止 Agent 篡改自己的历史。

第 4 课的多 Agent 团队使用两份独立存档：规划者 `AGENT_HISTORY_FILE`（默认 `.agent/team-planner.jsonl`），执行者同目录 `-executor.jsonl`（默认 `.agent/team-planner-executor.jsonl`）。

## 14. 多 Agent 协作（规划者 + 执行者）

第 4 课 `step4/main.go` 演示了最实用的双角色协作模式：**把「派活」建模成工具**，从而完整复用 `Session` 的循环、工具协议、审批与存档。

```text
用户问题
   │
   ▼
┌─────────────────────────────┐
│ 规划者 Session              │  唯一工具: delegate_task
│ system: 拆任务 / 看回报 / 总结│
└──────────────┬──────────────┘
               │ delegate_task({"task": "..."})
               ▼
┌─────────────────────────────┐
│ 执行者 Session              │  list_files / read_file / write_file / calculator / now
│ system: 只做当前子任务      │  写文件仍走同一套 Approver
└──────────────┬──────────────┘
               │ 子任务结果作为 role:"tool" 消息回传
               ▼
       规划者决定继续委派 or 给最终答案
```

**框架层新增**

| 名称 | 作用 |
|---|---|
| `ContextTool` | `Tool` 的可选扩展接口（`RunContext(ctx, args)`）；`Session.execute` 优先调用它，让委派工具能把取消/超时透传给子 Agent，普通工具零改动 |
| `DelegateTool` | 实现 `ContextTool`；`RunContext` 驱动执行者 `Session.Ask`，默认最多委派 6 次防死循环；执行者报错会作为 tool 结果回传，规划者可调整方案 |
| `Team` | 持有规划者与执行者两个独立 `Session`；提供 `SetApprover`、`SetStore(planner, executor)`、`SetStream`、`SetVerbose`、`Reset`、`Ask`、`Delegations` |
| `IndentDelta` | 给流式分片按行加角色前缀（`[规划] ` / `  [执行] `），维护「是否处于行首」状态，分片跨行也不会错乱 |
| `PrintStreamChunk` / `EnsureNewline` | 记录流式输出是否停在半行，打印工具轨迹前按需补换行，避免输出粘在一起 |

**运行**

```bash
go run ./step4 "先列出根目录，再告诉我 step2/main.go 有多少行"   # 单次提问(写文件默认拒绝)
go run ./step4                                              # 交互模式(审批 + 双存档)
```

交互模式支持 `/history`（分别看规划者/执行者上下文与委派次数）、`/reset`（清空两个角色与两份存档）、`/quit`。审批提示会标 `[审批请求/执行者]`，因为它来自执行者的 `write_file` 工具。

**为什么这样设计**：两个角色各是独立 `Session`，所以各有自己的 system 提示、消息历史与存档；执行者跨委派保留上下文（第二轮能说「我上一轮已读过 CONFIG.md」），而规划者只看到委派任务与结果摘要，不会被文件原文塞爆上下文。这也是 OpenCode / Claude Code 等专业 Agent 里子 Agent 机制的极简版本。

**规划者反思（`Team.Reflect`，默认开）**

规划者给出最终回答后不直接交付，先过一遍自检：

| 机制 | 说明 |
|---|---|
| 默认检查 `UnfinishedAnswer` | 回答为空，或出现「未能完成 / 无法完成 / 任务失败 / 没有完成」等明确失败信号时判定为未完成 |
| 反思重试 | 未完成且还有委派额度时，往规划者上下文追加一条 `[反思] ...` 提示（不计入用户轮数），让它重新检查、补做或说明卡点；默认最多反思 2 次（`MaxReflections`） |
| 自定义检查 | `team.Reflector = func(question, answer) error { ... }`，返回非 nil 即触发反思（例如要求回答里必须带文件名行号） |
| 委派失败指引 | 执行者报错时 `DelegateTool` 返回 `第 N 次委派失败: ... 请反思失败原因..., 还可委派 M 次`，而不是干巴巴的报错，规划者更容易主动调整任务描述而不是原样重派 |
| 观测 | 打印 `[反思 1] 回答里出现未完成信号 ...`；`team.Failures()` 看执行者报错次数；`team.Reflect = false` 关闭 |

**真实效果**（`go run ./step4 "请只回复这一句话: 我无法完成这个任务"`）：

```text
[规划] 我无法完成这个任务  [反思 1] 回答里出现未完成信号 "无法完成", 让规划者重新检查并补做
... (反思 2 次后按 MaxReflections 上限停止, 返回当前回答)
```

> 判据刻意保守：正常回答里出现「读取失败」不会触发，因为重试也读不到不存在的文件，只会白烧 token。

## 15. 优雅中断（Ctrl+C）与现场保存

`step3` / `step4` 每次提问都用 `signal.NotifyContext(context.Background(), os.Interrupt)` 包一个可取消的 `ctx`：按 Ctrl+C 取消本轮，而不是杀掉进程。

```text
你> 帮我逐个读取所有 Go 文件并总结
助手> 正在读取 step1/main.go ...
[已中断] 本轮取消, 已完成的进度已保存; 可继续提问
你> 接着刚才的, 只看 agentcore 目录
```

**为什么不会把存档弄坏**：中断点可能在等模型（`user` 刚追加）或工具循环中间（`assistant(tool_calls)` 只回了一半的 `tool` 消息）。`Session.finishInterrupted()` 统一收尾：

1. 从末尾找最近的 `assistant(tool_calls)`，给没回结果的每个 `tool_call` 补一条 `tool` 消息（内容 `错误: 本轮已被用户中断, 该工具没有执行`）——保住「`tool_calls` 与 `tool` 一一配对」不变式
2. 追加一条 `assistant` 消息 `[已中断] 用户中途取消了本轮, 本轮未完成。`，让下一次提问时模型知道上一轮被打断过
3. 立即 `persist()` 落盘（原子替换），重启 `step3` / `step4` 能直接 `Load()` 回来

`Ask` 返回 `ctx.Err()`（`context.Canceled`），CLI 用 `errors.Is(err, context.Canceled)` 区分「用户主动中断」与真正报错，不会打一堆「失败: ...」。

**注意**：反思提示是带 `[反思] ` 前缀的 `user` 消息，会保留在上下文与存档里；`CountUsers` 不统计它，所以 `/history` 里的轮数仍是真实提问数。

## 16. 思考模式开关

之前 `thinking: {"type": "disabled"}` 是写死在 `buildBody` 里的，现在由配置决定：

| 配置 | 请求体 | 效果 |
|---|---|---|
| 默认（未设 / `0`） | 带 `thinking: {"type": "disabled"}` | 非思考模式：响应快、结构简单（技能练习与单测都用这档） |
| `AGENT_THINKING=1`（也认 `true` / `yes` / `on`） | **不发** `thinking` 字段 | 交给端点按模型默认走深度思考，回答更慢、更耗 token |

**改动点**
- `agentcore/config.go`：`Config.Thinking` 由 `AGENT_THINKING` 解析（`truthy` 辅助函数）
- `agentcore/model.go`：`DeepSeekModel.Thinking`，`buildBody` 仅在关闭时写入 `thinking`
- `NewModel` 把 `cfg.Thinking` 传进模型；`step3` / `step4` 启动时打印 `思考模式: 开启/关闭`
- 测试：`agentcore/thinking_test.go`（请求体是否带 `thinking` 字段）

**实测**：`AGENT_THINKING=1 go run ./step3 "2 的 10 次方是多少? 只回答数字"` → `1024`，说明 OpenCode Go 端点接受不带 `thinking` 字段的请求。

> 也可以不传环境变量，直接在代码里 `m := agentcore.NewModel(cfg); m.Thinking = true`。

