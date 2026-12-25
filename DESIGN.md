# AgentDev 架构设计文档

> 本文讲「**为什么这样设计、由什么组成、怎么协作、如何扩展**」。
> 环境变量、密钥配置与运行命令见 [CONFIG.md](./CONFIG.md)；本文不存放任何真实密钥。

---

## 1. 定位与阅读路线

这是一个从零手写 Go Agent 的教学项目。它不是对 LangChain / Eino 等成熟框架的封装，而是**先手写一遍最小框架，再用它写 Agent**：把「模型循环 + 工具协议 + 消息配对」这些最值钱的部分亲自踩过一遍，之后再阅读任何生产级框架都会一眼看懂。

| 文档 | 回答的问题 |
|---|---|
| `CONFIG.md` | 怎么配端点、怎么跑、报错怎么办 |
| `DESIGN.md`（本文） | 架构是什么、每个设计决策为什么这么做、怎么加新能力 |

**建议阅读顺序**（配合代码）：

1. `step1/main.go` —— 159 行，假模型版 ReAct 循环，先建立心智模型
2. `agentcore/message.go` + `agentcore/tool.go` —— 全系统的两个核心契约
3. `agentcore/session.go` —— 主循环，其余机制都是它的插槽
4. `agentcore/model.go` + `agentcore/stream.go` —— 传输层
5. `agentcore/store.go` + `agentcore/team.go` —— 持久化与多 Agent 协作
6. `step2` → `step3` → `step4` —— 同一套内核的三种装配方式

---

## 2. 设计目标与约束

| 目标 | 具体体现 |
|---|---|
| **机制可见** | 不引入重型第三方依赖，只用 Go 标准库；`step1` 故意用假模型，剥掉 API/网络/key 后只剩循环 |
| **控制反转** | `agentcore` 定死循环与消息协议，反过来调用宿主实现的 `Tool.Run` / `ApprovalFunc` / `Store` / `OnDelta` |
| **可离线测试** | HTTP 层、SSE 解析、存档、审批、委派都用 `httptest` 假服务器与临时目录验证，不消耗真实额度 |
| **安全边界在代码层** | 路径越界、敏感文件、危险工具均通过代码强制约束，不依赖提示词「求模型别乱来」 |
| **协议正确性优先** | 围绕 `tool_calls` 与 `tool` 消息的配对不变式设计裁剪、存档、拒绝路径与流式拼接 |

**非目标**（当前阶段刻意不做）：并发多 Agent 调度、token 预算管理、向量检索/RAG、Web 服务化、结构化日志与可观测性。

---

## 3. 总体架构

### 3.1 分层视图

图片版（含模块清单）：![AgentDev 架构分层与模块清单](./architecture-overview.png)（矢量源文件：[architecture-overview.svg](./architecture-overview.svg)）

```mermaid
flowchart TB
    subgraph Entry["入口层：各课 main.go（只负责装配与 IO）"]
        S1["step1<br/>假模型教学循环"]
        S2["step2<br/>单次提问"]
        S3["step3<br/>单 Agent 交互"]
        S4["step4<br/>规划者 + 执行者"]
    end

    subgraph Core["核心层：agentcore（微型 Agent 框架）"]
        direction TB
        subgraph Orchestration["编排"]
            Team["Team / DelegateTool<br/>多 Agent 委派"]
            Session["Session<br/>ReAct 循环 · 记忆 · 裁剪 · 审批闸门"]
        end
        subgraph Contracts["契约"]
            Tool["Tool / ContextTool<br/>Name · Spec · RequiresApproval · Run"]
            Approval["ApprovalFunc"]
            Store["Store"]
        end
        subgraph Transport["传输"]
            Model["DeepSeekModel<br/>Chat / ChatStream · 重试 · 端点适配"]
            SSE["consumeSSE<br/>delta + tool_calls 分片累加"]
        end
        subgraph Builtins["内置实现"]
            Tools["Calculator · NowTool<br/>FileTools: list_files / read_file / write_file"]
            FileStore["FileStore<br/>JSONL · 原子替换 · 配对校验"]
        end
    end

    subgraph External["外部"]
        LLM["OpenAI 兼容 API<br/>OpenCode Go / DeepSeek 官方"]
        FS["本地文件系统"]
    end

    S1 -.->|教学版独立实现| Session
    S2 --> Session
    S3 --> Session
    S4 --> Team

    Team --> Session
    Session --> Tool
    Session --> Approval
    Session --> Store
    Session --> Model
    Model --> SSE
    Model --> LLM
    Tools -.实现.-> Tool
    FileStore -.实现.-> Store
    Tools --> FS
    FileStore --> FS
```

### 3.2 模块清单（`agentcore/`，导入路径 `agentdev/agentcore`）

| 文件 | 职责 | 行数 |
|---|---|---|
| `config.go` | `Config`（含 `Stream`/`Thinking` 开关）、`LoadConfig()`、极简 `.env` 解析、`NewModel` | 101 |
| `message.go` | `ChatMessage`、`ToolCall`（OpenAI 兼容消息模型） | 19 |
| `tool.go` | `Tool`、`ContextTool`、`ApprovalFunc`、`Calculator`、`NowTool` | 116 |
| `session.go` | `Session` 主循环、`AskOnce`、`trim`、审批闸门、流式/存档集成、中断收尾 `finishInterrupted`、输出行状态 | 319 |
| `model.go` | `DeepSeekModel.Chat/ChatStream`、请求构造（`thinking` 可配）、端点适配、指数退避重试 | 331 |
| `stream.go` | `consumeSSE`、`toolCallAccum`（按 `index` 拼分片） | 146 |
| `store.go` | `Store` 接口、`FileStore`、`validatePairing` | 110 |
| `filetool.go` | `FileTools.safePath`、路径黑名单、`list_files`/`read_file`/`write_file`、`Preview` | 237 |
| `team.go` | `Team`、`DelegateTool`（失败指引 + 计数）、反思 `UnfinishedAnswer`、双角色 system 提示、`IndentDelta` | 270 |
| `*_test.go` | 9 个离线测试文件，覆盖全部核心机制 | 1386 |

入口层：`step1/main.go`（159）、`step2/main.go`（47）、`step3/main.go`（186）、`step4/main.go`（188）。入口只做三件事：**读配置 → 装配组件 → 处理终端 IO**，不含任何协议或循环逻辑；Ctrl+C 监听也只在入口装配（`signal.NotifyContext`）。

---

## 4. 核心契约与数据模型

### 4.1 消息模型（`message.go`）

```go
type ToolCall struct {
    ID       string `json:"id"`
    Type     string `json:"type"`
    Function struct {
        Name      string `json:"name"`
        Arguments string `json:"arguments"` // JSON 字符串，不是对象
    } `json:"function"`
}

type ChatMessage struct {
    Role       string     `json:"role"`       // system / user / assistant / tool
    Content    string     `json:"content,omitempty"`
    ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
    ToolCallID string     `json:"tool_call_id,omitempty"`
}
```

整个系统的「记忆」就是 `[]ChatMessage`，直接对齐 OpenAI 兼容协议，因此既不需要复杂的内部转换层，也便于 JSONL 原样落盘。

### 4.2 工具插槽（`tool.go`）

```go
type Tool interface {
    Name() string
    Spec() map[string]any              // JSON Schema，告诉模型参数叫什么、什么类型
    RequiresApproval() bool            // 是否有副作用，决定是否走审批闸门
    Run(args map[string]any) (string, error)
}

type ContextTool interface {
    Tool
    RunContext(ctx context.Context, args map[string]any) (string, error)
}

type ApprovalFunc func(tool string, args map[string]any) (bool, error)
```

设计要点：

- **四个方法即全部插槽**。新增工具只需实现接口并追加进 `tools` 切片，`Session` 循环零改动。
- **`Spec()` 返回 JSON Schema 而非自然语言描述**：模型靠它生成结构化参数，工具靠 `json.Unmarshal` 还原成 `map[string]any`。
- **`ContextTool` 是可选扩展接口**：`Session.execute` 优先断言 `ContextTool`，否则退回 `Run`。普通工具零负担；只有需要传递取消/超时的委派工具实现它。这是 Go 里「可选能力接口」的典型用法，避免给所有工具强加 `ctx` 参数。
- **`RequiresApproval()` 把风险声明放在工具自身**，而不是硬编码在循环里判断工具名。

### 4.3 可选能力插槽一览

| 插槽 | 类型 | 挂载方式 | 不挂载时的行为 |
|---|---|---|---|
| 审批 | `ApprovalFunc` | `SetApprover` | fail-closed：需确认工具一律拒绝 |
| 存档 | `Store` | `SetStore` | 不持久化 |
| 流式 | `func(string)` | `SetStream` | 整段返回 |
| 取消感知 | `ContextTool` | 工具自行实现 | 用 `Run` |

---

## 5. 核心流程：ReAct 循环

### 5.1 主循环（`Session.Ask`）

```mermaid
flowchart TD
    A["追加 user 消息"] --> B["step = 1..maxSteps(8)"]
    B --> C{"Stream 开启?"}
    C -->|是| D["ChatStream: SSE 逐段回调 OnDelta"]
    C -->|否| E["Chat: 一次拿完整消息"]
    D --> F["追加 assistant 消息"]
    E --> F
    F --> G{"有 ToolCalls?"}
    G -->|否| H["trim() → persist() → 返回 Content"]
    G -->|是| I["逐个 call: 解析 JSON 参数"]
    I --> J{"RequiresApproval?"}
    J -->|是| K["Approver 审批; 拒绝则生成拒绝文本"]
    J -->|否| L["执行 RunContext / Run"]
    K --> M["追加 role:tool 消息, ToolCallID 配对"]
    L --> M
    M --> N{"还有 call?"}
    N -->|是| I
    N -->|否| B
    B -->|超过 8 步| O["返回超过最大步数错误"]
```

### 5.2 三条不变式

整个框架的正确性依赖三条不变式，所有机制都围绕它们设计：

1. **配对不变式**：每条 `assistant(tool_calls)` 之后必须紧跟与每个 `call.ID` 一一对应的 `role:"tool"` 消息。少一条、多一条或 ID 错位，下一轮 API 直接 400。
   - 循环里用 `for _, call := range reply.ToolCalls` 逐个执行、逐个追加，天然保序；
   - 工具报错、参数非法、审批拒绝都**不 return**，而是转成文本作为 `tool` 消息回传，让模型看到事实后自行调整；
   - `trim()` 与 `FileStore.Load()` 都显式校验/维护配对。
2. **步数上界**：`maxSteps = 8`。模型若反复调用工具，循环必须有出口。
3. **上下文有界**：`maxUserTurn = 6`，超过则裁剪。`trim()` 的切点固定在 `role=user` 处，因此不可能把 `assistant(tool_calls)` 与其 `tool` 消息拆成两半；首条 `system` 始终保留。

### 5.3 一次典型工具调用的消息序列

```text
system   : 你是一个简洁的编程助手...
user     : 123 乘以 456 等于多少? 现在几点?
assistant: tool_calls = [calculator({"a":123,"b":456,"op":"*"}), now({})]
tool     : tool_call_id = "call_1", content = "56088"
tool     : tool_call_id = "call_2", content = "2026-12-25T15:59:42+08:00"
assistant: 123 × 456 = 56088。当前时间是 ...
```

批量返回多个 `tool_calls`（并行工具调用）是常态，一一对齐是协议硬要求。

---

## 6. 关键机制的设计决策

### 6.1 审批闸门：fail-closed + 拒绝回传

**问题**：Agent 一旦能写文件，提示词里的「请勿乱写」毫无约束力。

**方案**：`Session.execute` 在「解析完 JSON 参数之后、真正 `Run` 之前」插入闸门：

- `RequiresApproval() == true` 且 `Approver == nil` → **直接拒绝**，不执行；
- `Approver` 返回 `false` 或出错 → 把拒绝文本作为 `role:"tool"` 消息回传，满足配对不变式，同时 system 提示要求模型如实告知用户、不要重试或绕过；
- 宿主在交互模式里展示目标路径与内容预览（`Preview` 截断到 12 行 / 600 字），敲 `y`/`yes` 才放行。

**为什么 fail-closed**：单次提问模式（`go run ./step3 "问题"`、`go run ./step4 "问题"`）刻意不挂审批器，因此从结构上保证不可能偷偷写盘，而不是依赖调用方记得挂载。

| 工具 | `RequiresApproval()` | 理由 |
|---|---|---|
| `calculator` / `now` | `false` | 纯计算/只读 |
| `list_files` / `read_file` | `false` | 只读，受 `safePath` 边界约束 |
| `write_file` | `true` | 修改磁盘 |
| `delegate_task` | `false` | 派活本身无副作用；实际写盘仍由执行者的 `write_file` 触发审批 |

### 6.2 文件工具安全边界：代码强制，逐段校验

**问题**：让模型读本地文件时，路径穿越与敏感文件泄露是头号风险。

**方案**（`FileTools.safePath` + `hasBlockedSegment`，四层防线）：

1. 只接受相对路径，拒绝绝对路径与空路径穿越；
2. `filepath.Abs` 解析后，再用 `filepath.Rel` 二次确认仍在 `Root` 内——比字符串前缀稳健，避免 `C:\ab` 误匹配 `C:\abc`；
3. 路径**每一段**过黑名单：`.git`、`.env`、`.workbuddy`、`.agent`、`node_modules`、`vendor` 及 `*.env`；
4. 容量上限：单文件读 64 KB、目录列 100 项、写入内容 256 KB，防止把上下文塞爆。

**踩过的坑**：最初 `isBlocked` 只查 `filepath.Base`，把 `.agent` 加进黑名单后，单测立刻发现 `.agent/history.jsonl` 这种「黑名单目录下的普通文件名」会绕过。升级为逐段检查 `hasBlockedSegment` 并补齐读/列目录/写三处断言后才封住。这也说明**安全边界必须由测试守护**。

### 6.3 模型客户端：端点适配与指数退避

**问题**：同一份代码要兼容 DeepSeek 官方与 OpenCode Go 两套端点，且大模型接口常出现 429 与瞬时超时。

**方案**：

| 差异 | 处理 |
|---|---|
| 密钥前缀 `oc_sk_` / `sk_` | 由 `DEEPSEEK_API_KEY` 自行匹配端点 |
| `BaseURL` 可写全路径或只写 base | 若不以 `/chat/completions` 结尾则自动补上 |
| OpenCode Go 要求 `x-opencode-session` + 自定义 `User-Agent` | 检测 `BaseURL` 含 `opencode.ai` 时自动附加；ID 来自 `AGENT_SESSION_ID`，保持稳定以利用缓存 |
| 模型 ID 不同 | 按端点自动选默认值（`deepseek-v4.1-flash` / `deepseek-flash`），可被 `DEEPSEEK_MODEL` 覆盖 |
| 思考模式 | 默认带 `thinking: {"type": "disabled"}`（快、省 token）；`AGENT_THINKING=1` 时省略该字段走模型默认深度思考（`Config.Thinking` → `DeepSeekModel.Thinking`） |

**重试策略**（`DeepSeekModel.request`）：

| 情况 | 重试 | 判定 |
|---|---|---|
| `429` | 是 | 优先按 `Retry-After`（秒数或 HTTP-date）等待，受 `MaxDelay` 封顶 |
| `5xx` | 是 | 状态码区间 |
| 超时 / 网络错误 | 是 | `net.Error.Timeout()` / `context.DeadlineExceeded` / 其他网络错误 |
| `400 / 401 / 404` | 否 | 客户端错误，重试无意义 |

默认 `MaxRetries=3`、`BaseDelay=500ms`、`MaxDelay=8s`、`RequestTimeout=60s`；退避 `base × 2^attempt` 并加 ±20% 抖动防惊群；等待用 `time.NewTimer` + `select <-ctx.Done()`，外部取消能立刻中止。

**三个容易忽略的实现细节**：

1. 每次重试必须重建 `http.Request`——`bytes.Reader` 请求体读一次就耗尽，复用会发空 body；
2. 抖动避免多个客户端在同一毫秒一起重试、把限流打得更狠；
3. 重试边界放在**拿到 HTTP 200 之前**：`request()` 只在 `doRequest` 失败时重试，`consume(resp)` 的错误原样返回。

### 6.4 流式输出：SSE 与工具分片拼接

**问题**：非流式要等整段生成完才显示；而开启流式后，工具调用参数也被切片发送。

**方案**（`agentcore/stream.go`）：

- `consumeSSE` 解析 `data:` 事件、心跳注释 `:`、多行 `data:` 与 `data: [DONE]`；未收到 `[DONE]` 视为提前结束；
- `delta.content` 实时回调 `onDelta`，同时累加完整文本；
- `delta.tool_calls` 带 `index`：`id` 与 `function.name` 通常只在首片，`arguments` 被切成多段，由 `toolCallAccum` 按 `index` 累积、排序后拼回完整 `[]ToolCall`。

**为什么流中断不重试**：已经显示在屏幕上的文本无法收回，重试会把半截回答再吐一遍；所以报错并提示「已输出的内容可能不完整」。

**对外契约不变**：`ChatStream` 最终仍返回拼装完整的 `ChatMessage`，`Session.Ask` 仍返回完整字符串，因此多轮记忆、审批、存档、委派逻辑一行都不用改。`AGENT_STREAM=0` 可切回非流式对照。

**输出排版**：`PrintStreamChunk` / `EnsureNewline` 记录终端是否停在半行，在打印工具轨迹与审批提示前按需补换行，避免流式文本与轨迹粘在一行。注意该状态目前是包级全局变量，仅适合单进程 CLI。

### 6.5 持久化：JSONL + 原子替换 + 加载校验

**问题**：进程退出后对话记忆丢失；而对话上下文含大量 `tool_calls` 配对，存坏了会直接导致 API 400。

**方案**（`Store` 接口 + `FileStore`）：

- **格式选 JSONL**：每条 `ChatMessage` 一行（内容里的换行被 JSON 转义成 `\n`），追加读、逐行定位损坏都很直观；Scanner 缓冲上限 8 MB 以容纳 `read_file` 的长输出。
- **原子写入**：先写同目录 `history.jsonl.tmp`，再 `os.Rename` 覆盖；写到一半崩溃也不会毁掉旧存档。目录 `0700`、文件 `0600`。
- **加载校验**：`validatePairing` 检查每条 `assistant(tool_calls)` 后是否跟齐对应 ID 的 `tool` 消息，不匹配直接报「存档工具消息配对异常」。
- **生命周期**：`SetStore` 挂载并恢复历史（首条 system 同步为当前代码提示词）；每轮 `Ask` 成功结束（含 `trim()` 之后）与 `Reset()` 自动落盘；单次提问不落盘，避免污染连续对话。
- **失败不吞回答**：保存失败只打 `[警告]` 并记入 `LastSaveErr`，回答照常返回，宿主可在 `/history` 查看原因。

**为什么抽象成 `Store` 接口**：只要实现 `Load() ([]ChatMessage, error)` 与 `Save([]ChatMessage) error`，就能换成数据库或云存储，Session 无需改动。

**安全联动**：`.agent/` 列入 `.gitignore` 与文件工具黑名单，防止 Agent 读写自己的历史存档。

### 6.6 多 Agent 协作：把「派活」建模成工具

**问题**：如何让规划者拆任务、执行者干活，而不必另写一套调度协议？

**方案**（`agentcore/team.go`）：

```mermaid
sequenceDiagram
    participant U as 用户
    participant P as 规划者 Session
    participant D as DelegateTool
    participant E as 执行者 Session
    participant T as 业务工具

    U->>P: 复合任务
    P->>D: delegate_task({"task": "子任务 1"})
    D->>E: Ask(ctx, task)
    E->>T: list_files / read_file / write_file ...
    T-->>E: 结果（写文件走 Approver）
    E-->>D: 子任务汇报
    D-->>P: role:"tool" 消息（tool_call_id 配对）
    P->>D: delegate_task({"task": "子任务 2"})
    D-->>P: 子任务汇报
    P-->>U: 基于回报的最终总结
```

**核心设计**：

- 规划者**只持有 `delegate_task` 一个工具**，看不到文件原文，上下文不被塞爆；执行者持有全部业务工具，但每次只聚焦当前子任务。
- 两者是**独立 `Session`**：各有 system 提示、消息历史与 JSONL 存档。因此执行者跨委派保留上下文（第二轮能说「我上一轮已读过 CONFIG.md」），而规划者只看到任务与回报摘要。
- `DelegateTool` 实现 `ContextTool`，把上层 `ctx` 透传给执行者 `Session.Ask`，取消/超时能一路传到子 Agent 的模型请求；执行者报错会作为 `tool` 结果回传，规划者可调整方案而非卡死。
- 默认最多委派 6 次（`MaxDelegations`）防死循环；`Team.SetApprover` 同时挂到两个角色，`Team.SetStream` 用 `IndentDelta` 给流式分片加 `[规划] ` / `  [执行] ` 前缀（维护「是否处于行首」状态，跨行分片也不乱）。
- 双存档：规划者 `AGENT_HISTORY_FILE`（默认 `.agent/team-planner.jsonl`），执行者同目录 `-executor.jsonl`。`/reset` 同时清空两者与委派计数。

**为什么这样设计**：复用而不是另起炉灶。委派就是一次工具调用，于是重试、审批、流式、存档、裁剪全部自动生效——这也是 OpenCode / Claude Code 等子 Agent 机制的极简版本。

### 6.7 优雅中断：上下文取消 + 现场修补 + 落盘

**问题**：长任务跑到一半按 Ctrl+C，进程直接退出会留下「`assistant(tool_calls)` 已入历史、对应的 `tool` 消息还没写」的半截上下文——不修补的话下次启动 `Load()` 的配对校验会直接拒绝存档；而且已经查到的中间结果全丢了。

**方案**：中断是一等公民，走三条已有的不变式补齐。

| 环节 | 做法 |
|---|---|
| 入口 | `step3` / `step4` 每次提问用 `signal.NotifyContext(context.Background(), os.Interrupt)` 得到可取消 `ctx`，`Ask` 返回后立刻 `stop()`；Ctrl+C 只取消本轮，进程不退出 |
| 取消传播 | `http.NewRequestWithContext` 中断在途请求；`ContextTool` 把 `ctx` 传给子 Agent（`DelegateTool.RunContext` → 执行者 `Session.Ask`）；`waitRetry` 的 `select` 立刻结束退避 |
| 检测点 | `Ask` 每步开头、模型返回后、每个 `tool_call` 执行前检查 `ctx.Err()`；一旦取消进入收尾 |
| 收尾 `finishInterrupted` | ① 从末尾找最近的 `assistant(tool_calls)`，给没回结果的 `tool_call` 补 `错误: 本轮已被用户中断, 该工具没有执行`；② 追加 `assistant` 消息 `[已中断] 用户中途取消了本轮, 本轮未完成。`；③ 立即 `persist()` |
| 区分中断与报错 | `Ask` 返回 `ctx.Err()`，CLI 用 `errors.Is(err, context.Canceled)` 打印 `[已中断] 本轮取消, 已完成的进度已保存`，不当作故障 |

**为什么补 `tool` 消息而不是删掉半轮**：删掉等于丢掉已完成的工具结果；补占位既满足 API 配对契约，又让模型在下一轮看到「上次那个工具没跑完」，用户说「接着刚才的」时它能续上。

### 6.8 规划者反思：交付前自检 + 有界重试

**问题**：规划者有时一遇到执行者报错就急着交差（「很抱歉，未能完成」），或把失败当结论直接抛给用户，而不是按执行者的回报调整任务重来。

**方案**（`Team.Reflect`，默认开启）：

```text
Planner.Ask(question) → answer
        │
        ▼
  自检 check(question, answer)   ← 默认 UnfinishedAnswer, 可用 team.Reflector 替换
   ├─ 通过 → 直接返回
   └─ 未通过且还有委派额度 → 往规划者上下文追加 user("[反思] 你刚才的回答没有完成用户任务(...)")
        → Planner.Ask(nudge) → 回到自检
   次数上限 MaxReflections(默认 2)、委派额度上限 6, 两者都让循环必然终止
```

| 要点 | 说明 |
|---|---|
| 保守判据 | `UnfinishedAnswer` 只看「空答案」与 4 个明确失败词（未能完成/无法完成/任务失败/没有完成）；真实回归里「读取失败……文件不存在」**不触发**——重试也读不到不存在的文件，只会白烧 token |
| 失败指引 | 执行者报错时 `DelegateTool` 返回 `第 N 次委派失败: ...。请反思失败原因..., 还可委派 M 次`，把「原样重派」引导成「改描述再派」；失败次数记在 `Failures()` |
| 不计入用户轮数 | 反思提示带 `ReflectPrefix`（`[反思] `），`CountUsers` 跳过它，`/history` 与恢复提示的轮数仍是真实提问数 |
| 可关可换 | `team.Reflect = false` 关闭；`team.Reflector` 注入自定义检查（例如「回答必须含文件名和行号」） |

---

## 7. 架构演进路线

每一步都只改变「一个变量」，用最小代价验证一个概念：

| 阶段 | 新增/变化 | 复用的部分 |
|---|---|---|
| `step1` | 假模型 + `Tool` + `[]Message` + 循环 | —— |
| `step2` | `FakeModel` → `DeepSeekModel`（HTTP + JSON Schema + `tool_calls`） | 循环骨架不变 |
| `step3` | 文件工具 + 多轮 `Session` + 审批 + 重试 + 流式 + 持久化 | 工具插槽与循环不变 |
| 重构 | 把 step2/step3 重复代码抽成 `agentcore`，统一 `Session` + `AskOnce` | 行为不变，step2 缩到 47 行 |
| `step4` | `Team` + `DelegateTool`，把「派活」变成工具 | 两角色各自复用完整 `Session` |

**累加式设计的好处**：每引入一个新机制都能独立测试与回归，不会牵一发动全身。

---

## 8. 测试策略

```bash
go vet ./...
go test -v ./...
go run ./step2 "123 乘以 456 等于多少? 现在几点?"
go run ./step4 "先列出根目录，再告诉我 step2/main.go 有多少行"
```

| 测试文件 | 覆盖范围 |
|---|---|
| `agentcore/agentcore_test.go` | 协议两轮请求、工具声明、`tool_call_id` 配对、多轮记忆、裁剪、审批三场景 |
| `agentcore/retry_test.go` | 429 恢复、超时恢复、400 不重试、重试耗尽、退避中 ctx 取消、`Retry-After` 解析 |
| `agentcore/stream_test.go` | 文本 delta、工具分片交错拼接、429 后重试、流中断不重试、心跳/多行 data |
| `agentcore/store_test.go` | 往返一致、重启恢复、裁剪与重置同步、损坏存档、保存失败不丢回答 |
| `agentcore/filetool_test.go` | 路径越界、黑名单逐段检查、读/列目录/写三处安全边界、写入上限 |
| `agentcore/team_test.go` | 委派闭环、审批透传、上限与 ctx 取消、角色流式前缀 |
| `agentcore/interrupt_test.go` | 工具执行中断补占位、等待模型中断落盘、配对数不变式 |
| `agentcore/reflect_test.go` | 未完成回答触发反思并补委派、可关闭、次数有界、委派失败带反思指引 |
| `agentcore/thinking_test.go` | 请求体是否带 `thinking` 字段随 `Thinking` 切换、`truthy` 解析 |

**分层验证原则**：离线单测用 `httptest` 假服务器与临时目录，保证协议与边界条件可重复、零成本；真实模型回归只用于验证端点兼容与端侧体验（含流式排版、审批交互、跨进程恢复）。真实回归产生的临时文件与 `.agent/` 存档均需清理。

---

## 9. 扩展指南

**加一个新工具**（以「搜索文件」为例）：

```go
type GrepTool struct{ FileTools }

func (GrepTool) Name() string           { return "grep" }
func (GrepTool) RequiresApproval() bool { return false }
func (GrepTool) Spec() map[string]any   { /* 返回 JSON Schema */ }
func (GrepTool) Run(args map[string]any) (string, error) { /* 复用 safePath */ }
```

然后把它加入 `tools` 切片即可。若需要感知取消，再额外实现 `RunContext(ctx, args)`；若有副作用，`RequiresApproval()` 返回 `true` 并在宿主里提供预览。

**换一个 API 端点**：改 `.env` 的 `DEEPSEEK_BASE_URL` / `DEEPSEEK_MODEL`；若新端点的请求头或响应结构不同，改 `agentcore/model.go` 的 `doRequest` / `chatResponse`。

**加第三个角色（如审校者）**：`Team` 目前固定双角色，但 `DelegateTool` 只依赖一个 `*Session` 与 `RunContext`，可照 `team.go` 的模式把「委派」指向另一个独立 Session，或把 `DelegateTool.Executor` 扩展成工具集路由。

**换存储后端**：实现 `Store` 接口的两个方法，在入口处 `SetStore` 即可。

---

## 10. 已知限制与后续方向

| 限制 | 影响 | 可能的方向 |
|---|---|---|
| 反思判据是关键词匹配 | 措辞刁钻的「假完成」会漏判，换了说法又可能误判 | 换成 LLM 自评（结构化输出 `done: true/false`）或规则+模型两级 |
| 「完成」类中断只能按 Ctrl+C 触发 | 无法从代码里主动要求「停在这一步」 | 暴露 `Session.Ask` 的 ctx 已是现成入口，加 `/stop` 或超时预算即可 |
| `stdoutLineOpen` 是包级全局变量 | 并发多 Agent 输出会串扰 | 每个输出流独立持有行状态 |
| 无 token 预算统计 | 只能按轮数裁剪，长工具输出可能撑爆上下文 | 按 token 估算 + 工具输出截断 |
| `Team` 固定规划者/执行者双角色 | 不能直接表达并行多子 Agent | 角色注册表 + 动态路由 |
| `DelegateTool.steps`/`failures` 不随存档恢复 | 重启后本轮委派计数归零（`CONFIG.md` 中 `/history` 显示「本轮委派」） | 把计数纳入存档元数据 |
| 中途被强制杀死（非 Ctrl+C，如关窗口/断电） | 当前轮未落盘，恢复到最后一次成功保存 | 每次工具结果后追加式落盘（WAL） |
| 没有外部副作用沙箱 | 文件工具只在路径层设限 | 容器/工作树隔离、命令白名单 |

---

## 11. 一句话总结

`agentcore` 的本质是**一个核心源码约 1650 行（连同 9 个离线测试共约 3035 行）的极简 Agent 框架**：`Session` 用「模型 → 工具 → 观察」的循环掌握控制权，通过 `Tool` / `ApprovalFunc` / `Store` / `OnDelta` / `ContextTool` 五个插槽把外部能力反向接进来；`Team` 则把「委派」本身也变成一种工具，从而让多 Agent 协作成为同一套循环的自然延伸；中断收尾与反思重试都建立在同一组不变式（工具配对、步数有界、裁剪有界）之上。
