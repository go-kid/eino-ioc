# Codeviewer HITL demo

一个可实际运行的 code viewer agent demo：**CLI channel** + **MiniMax (OpenAI-compatible)** +
**ReAct loop** + **ask_user_question** + **read_file 强制审批** + **session 持久化**。

目标仓库是 [`sample/`](sample/)（一个 4 文件的迷你 Go taskboard）。agent 只能通过
`list_files` / `read_file` 观察代码；每次 `read_file` 都被 `approval` middleware 强制拦截，
必须由终端用户逐次 `allowed-once` 才执行。

## 链路

```text
terminal stdin/stdout
  └─ channel/cli.Channel  (REPL / RunOnce, hitl.Responder)
       ├─ answers ask_user_question  (recommended option + number)
       └─ answers approval prompts   (y = allowed-once, else reject)
            │
            ▼
       kernel.Runtime.Run
       session.Plugin → session.JSONLStore   (history load/save)
            │
            ▼
       adkchat.Loop (ADK ChatModelAgent)
       ├─ MiniMax-M4 via agenticopenai
       ├─ tools: list_files, read_file, ask_user_question
       ├─ askuser.Component       → hitl.Questions
       └─ approval.Component      → hitl.Approvals
```

## 文件

- [`main.go`](main.go) — demo entry: flags, workspace-confined tools, ioc wiring, CLI channel
- [`config.example.yaml`](config.example.yaml) — MiniMax config + loop instruction + `eino.approval`
- [`sample/`](sample/) — 被查看的示例仓库
- [`transcripts/live-demo.txt`](transcripts/live-demo.txt) — 本机真实 MiniMax 运行记录（路径脱敏）
- [`transcripts/live-demo-followup.txt`](transcripts/live-demo-followup.txt) — 同 session 第二轮，验证历史加载

## 运行

在 eino-ioc 仓库根目录：

```powershell
# 方式 1：直接设置环境变量（注意不要提交 key）
$env:MINIMAX_API_KEY = '...'
go run ./examples/codeviewer -root examples/codeviewer/sample

# 方式 2：复用本机 eino-partner 的 .env（本机路径，仅为示例）
go run ./examples/codeviewer `
  -env-file X:\experiment\eino-partner\.env `
  -root examples/codeviewer/sample
```

交互式 REPL 输入：

- 普通行 = 一轮用户消息；`/exit` 或 `/quit` 退出
- `[question]`：输入选项编号（多选可用 `1,3`），`o` 自定义答案，空行跳过
- `[approval]`：输入 `y` 只允许本次调用；其他输入（含空行）拒绝

单轮脚本模式（用于自动化/CI 式演示；stdin 行只作为 HITL 回答，多余行忽略）：

```powershell
@('1','y','y','y','y','y','y','y','y') | go run ./examples/codeviewer `
  -env-file X:\experiment\eino-partner\.env `
  -root examples/codeviewer/sample `
  -session demo-live `
  -show-usage `
  -prompt '先问我希望重点看什么（必须用 ask_user_question 并带推荐选项），然后按我的选择读取必要文件，用中文总结这个示例项目的结构和主流程。'
```

`-session` 固定时，下一次执行会通过 `session.Plugin` 从同一个 JSONL 文件加载历史。`-session-dir`
默认为 `<temp>/eino-ioc-codeviewer-demo-sessions`；可用 `-session-dir` 指定目录。

## 常用 flags

| flag | 含义 |
|---|---|
| `-config` | YAML 配置；默认 `examples/codeviewer/config.example.yaml`，支持 `${VAR}` 环境变量展开 |
| `-env-file` | 可选 `.env` 文件；只补齐当前环境未设置的变量 |
| `-root` | 被查看的仓库根目录，默认 `examples/codeviewer/sample` |
| `-prompt` | 非空时执行单轮 `RunOnce`；为空时进入 REPL |
| `-session` | 会话 ID；为空时自动生成 |
| `-session-dir` | session JSONL 存储目录 |
| `-show-reasoning` | 打印模型 reasoning block |
| `-show-usage` | 结束后打印最后一次模型调用的 usage |

## 实测结果

本机 `eino-ioc` + `MiniMax-M4`（`reasoning_effort: low`, `max_completion_tokens: 2048`, quota
从 5h 0% 开始）运行：

- 模型先调用 `ask_user_question`，options 第一项 `recommended: true`，终端高亮 `(recommended)`
- 用户选择 `1`（推荐的结构总览）后，模型调用 `list_files`，再并行发起 4 个 `read_file`
- `approval.Component` 对每次 `read_file` 逐一弹审批：4 次 `y` → 4 次 `allowed-once`
- 模型输出带文件/行号引用的中文总结；本次 `[usage] prompt=3684 completion=672 total=4356`
- 同 session 第二轮（不调用工具）`prompt=4381`，回答正确复述上一轮主流程，说明历史已从 JSONL 加载

完整输出见 [`transcripts/live-demo.txt`](transcripts/live-demo.txt)。

## 说明与限制

- 这是**阻塞式** HITL：审批/提问期间 agent 的 run goroutine 与终端连接保持等待；stdin EOF 时
  审批按 fail-closed 取消，问题按错误返回。
- 工具路径被约束在 `-root` 内（拒绝绝对路径、`..` 和越界 symlink）。
- `read_file` 每次都必须审批；`list_files`、`ask_user_question` 不需要审批。
- 示例未启用 `compact`/dynamic prompt；它们可作为额外 middleware 注册到 `adkchat.Loop`。
- 真实模型调用不进入 CI；`go test ./...` 只跑无密钥的单元/集成测试。
- 本 demo 仍走 ioc 直接装配 `adkchat.Loop` 的静态路径；从 DB 动态创建 agent / 多 agent 路由的新 `agent` 层见根 [README](../../README.md#runtime-agents-definition---factory---registryrouter)。

## 相关实现

- [`channel/cli`](../../channel/cli/cli.go) — 可复用终端 channel + `hitl.Responder`
- [`hitl`](../../hitl/) — `Questions` / `Approvals` seam、answerer、审计
- [`askuser`](../../askuser/) — `ask_user_question` + 显式 `recommended`
- [`approval`](../../approval/) — 工具调用前的强制审批 middleware
