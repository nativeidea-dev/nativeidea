# 用 NSGo 构建 NativeIDEA 的 Go 自研后端技术调研

2026 年 11 月 25 日 · NativeIDEA 架构与首版范围

**采用 NSGo 原生工作台和自研 Go 项目服务是可行的。** 在本机，NSGo 编辑器里一处尚未保存的中文修改已经能改变真实 `gopls` 的跨文件跳转结果。在含两个 Go 模块的工作区，Go 客户端也拿到了覆盖调用处和定义处的重命名编辑。Delve 能命中本地程序断点并读出变量。这三项验证足以支持建设本地 Go IDE，接下来的主要投入是保证编辑、保存和重构使用同一份文档版本，并让整套流程在原生窗口中仅凭键盘就能完成。[工作区实验](probe/go_backend_test.go) · [调试实验](probe/debug_test.go)

项目采用 Go 自研后端提供全部本地项目服务。建议首版把项目服务编入桌面程序，在进程内调用 Go 接口，由项目服务按需启动 `gopls`、Go 工具链、Delve 和系统 Git。**macOS 首发、先支持本地 Go 项目、两名全职工程师**均为本报告的排期假设。按此范围估算，内测版需 **10–16 个日历周**。扩展到第二门语言、Agent 工作流和其他桌面系统各有独立的交付条件。

## 1. 调研基线

| 对象 | 核对的版本和事实 |
| --- | --- |
| NativeIDEA | 调研起点是空目录。当前可运行产物是 `docs/research/probe` 中的独立 Go 实验模块。产品窗口、项目服务和安装包属于后续实现。[实验依赖](probe/go.mod) |
| NSGo | 实验固定 `v0.3.0`（`a287494`），模块声明 Go 1.27.3。查阅了编辑器、停靠布局、差异视图、终端、键盘事件和 Gallery 的实现。上游仍将 API 标为早期，升级时应重跑同一组编辑实验。[发布源码][n-tag] · [模块声明][n-module] · [项目说明][n-readme] |
| 实验环境 | Apple M3 Pro，macOS 27.2.1 arm64，Go 1.27.3，`gopls v0.20.0`，Delve 1.27.2，Git 2.54.0。使用本地临时项目，NSGo 编辑实验采用无窗口的 `nsgotest`。 |

## 2. 哪些能力可以直接用，哪些需要自研

NativeIDEA 的目标用户既包括熟悉 IDEA 键位的开发者，也包括同时运行多个编码 Agent、审查其修改的人。前一类用户会首先注意到双击 Shift、Alt+Enter、工具窗口的焦点与跳转返回。后一类用户需要任务、工作树、权限响应和逐轮 diff。NSGo 提供的是实现这些交互的桌面组件，两个用户群的首条开发流程应分别验收。

NSGo 的 `core` 提供响应式状态、布局和事件，`base` 提供编辑器等组件的行为，`ui` 提供可直接使用的外观，`desktop` 对接窗口和菜单。代码编辑器自行绘制可视行，在主光标处使用原生输入控件接收组合输入。macOS、Windows 和 Linux 的文本、输入法与窗口后端不同，无窗口测试之后仍要逐平台验收。[NSGo 分层与平台后端][n-arch] · [编辑器渲染与输入][n-editor]

| 用户动作 | NSGo 可用基础 | Go 项目要补齐的行为与验收点 |
| --- | --- | --- |
| 打开项目、分屏、恢复现场 | `desktop`、`ui.Tree`、`ui.DockArea`，dock 的 JSON 保存停靠方向、尺寸和标签组 | 项目根、惰性目录树、最近文件、标签与文档的关系、每个视图的光标和滚动位置。重启后分屏指向同一文档，外部改名能定位或提示。[停靠布局][n-dock] |
| 双击 Shift 找文件或符号，Find Action，Alt+Enter | `ui.CommandDialog`、命令项、原始键盘事件和焦点作用域 | 建稳定的动作 ID 与上下文，菜单、快捷键和面板共同引用。文件、符号、动作分来源返回后合并。`CommandItem.Shortcut` 只负责显示，单个修饰键也要处理按下与释放。验收终端、输入法和弹层各自的焦点归属。[NSGo 命令项][n-command] · [键盘事件][n-keys] |
| 编辑、补全、诊断、跳转或修复 | `ui/editor`、`editor.Ref`、多光标、撤销、折叠、Chroma 高亮、诊断和补全接口 | 文档版本、LSP 会话、过期响应过滤、自动导入的附加编辑、snippet、导航历史及问题列表。Gallery 示例用正则模拟 TypeScript 响应，生产语义接入要逐项验证。[编辑器接口][n-api] · [Gallery 示例][n-demo] |
| 全项目搜索、重命名、预览修改 | 列表、树、差异视图和 `Ref.Edit` | Go 遍历与搜索、忽略规则、未保存内容优先、按批返回和取消。把 LSP 的文件操作和文本编辑转换成可预览的变更集，提交前重新核对版本。 |
| 运行、测试、定位失败 | 面板、标签、gutter 行标 | 包装 `go run`、`go test -json`，保留工作目录、构建标签、环境和参数。解析包、测试、子测试和编译失败，支持重跑失败项。程序控制台与可交互 shell 分别管理。 |
| 设置断点、单步、查看变量 | 行标、树、当前行装饰 | Go 实现调试适配器协议（DAP）客户端，由 Delve 调试目标程序。处理断点验证、线程、栈帧、变量引用、继续与退出。断点行和变量已实测，单步、重跑和测试调试需要桌面验收。[调试实验](probe/debug_test.go) |
| Git 状态、差异、暂存与提交 | `ui/diff` 解析 unified diff，`ui/commitgraph` 绘制提交图 | 系统 Git 提供工作树、暂存区、历史和提交语义。Go 解析 NUL 分隔的状态输出，将 hunk 与文件原文版本绑定。行级暂存要核对改名、末行无换行及外部改动。[NSGo 差异模型][n-editor] |
| 内置终端 | `base/terminal` 的本地 PTY、Windows ConPTY、libghostty-vt，以及可接入其他传输的 `Options.Conn` | 本地会话优先使用 NSGo 的 PTY。由项目维护 cwd、会话归属和关闭，验证 Ctrl+C、连续输出、中文粘贴、窗口缩放及退出。[终端实现][n-term] |
| Agent 任务与审查 | `ui/chat` 展示流式消息，配合终端和 diff | Go 管会话、取消、worktree、权限回调、每轮改动和恢复。上游部分 Agent 走 ACP，Codex 用 `app-server`，Claude Code 用 stream-json。MCP 另向外部客户端提供 IDE 工具。先完整接通一个提供方，再扩展适配器。[聊天组件][n-chat] |
| 插件、更多语言、数据库、HTTP、Notebook、远程 | NSGo 有主题、本地化、树、表格和可托管 WebView | 上游插件采用 WIT / WASI 组件，兼容存量插件涉及 ABI、宿主能力和 UI 贡献点。Java 深度涉及 JDT LS 扩展。数据库涉及连接与凭据，Notebook 涉及内核会话。远程需编译可独立运行的 Go 项目服务，定义传输、文档版本和重连。各域按真实用例单独估算。 |

## 3. Go 后端的架构与技术选型

建议每个打开的项目拥有一个 `Workspace`。同一文件的多个视图共享文档内容和版本，各自保存选区、滚动与焦点。窗口通过普通 Go 方法发起请求，服务用 `context.Context` 管取消，用带请求号和文档版本的结果交付后台工作。文件读取、解析、搜索与子进程通信在后台运行，最终通过 `Scope.Post` 将结果送回仍然存活的 UI 作用域。这种进程划分省去每次输入的本地 RPC 开销，项目服务接口仍可被后续的远程 Go 进程调用。[NSGo 线程接口][n-post]

```mermaid
flowchart LR
    UI["NSGo 工作台<br/>编辑器、动作、停靠区、Diff"] -->|"Go 方法 / 版本化事件"| WS["Go Workspace<br/>项目生命周期"]
    WS --> DOC["文档与 VFS<br/>缓冲区、写盘、文件监听"]
    WS --> IDX["Go 文件与符号索引<br/>全文搜索、忽略规则"]
    IDX -->|"优先读打开的文档"| DOC
    WS --> LANG["Go LSP 客户端"] --> LSP["gopls 等语言工具"]
    DOC -->|"打开、编辑、保存、关闭"| LANG
    WS --> RUN["Go 运行与调试会话"] --> TOOL["go / Delve"]
    WS --> VCS["Go Git 适配器"] --> GIT["系统 Git"]
    UI --> TERM["NSGo 终端 / 本地 PTY"]
```

| 服务 | 首版实现选择 | 何时扩展 |
| --- | --- | --- |
| 工作区与文件系统 | Go 标准库负责文件、路径、临时文件和目录遍历。文件监听候选 `fsnotify`，需给每个目录注册监听，并补扫新增子目录、处理事件溢出与编辑器自身的原子替换。项目设置、会话恢复数据、可重建索引分别存放。 | 一万文件以上样本测启动、变更风暴和重建，决定扫描并发、持久化与监听策略。[fsnotify 文档][g-fsnotify] |
| 文档与编辑 | Go 持有版本化快照、行起点和磁盘基线。NSGo 的编辑器保存交互状态。小文件可先从全文回调提取最小的单段变化，批量编辑和大文件需保留独立编辑范围。 | `OnChange` 分配在第 5 节已有量测，第一阶段验证在 NSGo 内部事务处增加公开增量回调的成本与维护方式。[编辑提交点][n-onchange] · [编辑器设计][n-editor] |
| 文件、符号和全文搜索 | 以 Go 建文件名索引。`go/parser`、`go/ast`、`go/token` 可从源码提取 Go 声明和大纲，`gopls` 补语义符号。文本检索由 Go 扫描候选文件，以打开文档覆盖磁盘，支持分批和取消。 | 优先验证忽略规则、二进制过滤、未跟踪文件、符号链接、正则语义及内存峰值。若冷启动或常驻内存超预算，再评估 SQLite 等磁盘索引及按内容指纹增量更新。[Go 解析器][g-parser] |
| 语言服务 | 用 stdio 传输 LSP 的 `Content-Length` 消息。实验用 `sourcegraph/jsonrpc2` 做消息编解码，Go 自己管理能力协商、文档同步、诊断、请求取消和进程恢复。 | 以“一个工作区、一个语言配置”管理会话。工具注册描述文件类型、根标记、启动参数及能力。根据各语言的语义和调试夹具决定支持深度。[LSP 规范][g-lsp] |
| 运行、测试、调试 | 共用一份项目 SDK、构建标签和命令工作目录。Go 用 `os/exec` 直接传参数并处理退出。`go test -json` 建测试树，`google/go-dap` 解码调试消息，产品可独立运行 Delve 适配器。 | 覆盖取消整个子进程树、缺少工具、构建失败、多个配置并发。Unix 进程组与 Windows Job Object 分平台验收。[Go 测试事件][g-test] · [DAP 规范][g-dap] |
| 版本控制 | 调系统 Git，读取 `status --porcelain=v2 -z` 与 unified diff，区分工作树→暂存区和暂存区→HEAD。按仓库串行化暂存、提交等写操作，完成后刷新状态。 | 先做文件级暂存与提交，再处理 hunk 级操作、冲突解决和 worktree。差异视图显示用的折叠和行号不能充当写入依据。[Git 状态格式][g-git] · [NSGo 差异视图][n-editor] |

## 4. 最容易出错的四个接口

**编辑事务。** 建议以“文档 ID、基线版本、若干替换范围和新文本”作为一次提交。相邻视图共享一个写入队列。NSGo 公开位置是从零开始的行与 UTF-16 列，内部按字节处理文本。LSP 连接协商位置编码，文件系统和 Go 解析器常用字节位置。换算集中在文档层，保留原文件的 BOM、行尾和尾换行信息。多光标编辑若使用同一旧快照的坐标，发往 LSP 时需按顺序转换，或从后往前应用互不重叠的范围。撤销/重做、IME 提交和补全附加编辑都走同一写入口。打开文档的真实状态变化后，补全和诊断按版本刷新。[NSGo 内部文本模型][n-editor] · [Ref 批量编辑][n-ref] · [LSP 规范][g-lsp]

**保存与多文件写入。** 打开文件时记录磁盘基线，保存前核对外部变化。对同目录临时写入、文件权限、符号链接和各平台的替换语义作显式处理，写盘成功后更新保存版本。收到监听事件时，区分本次写入、干净文档的外部刷新与脏文档的冲突。重命名预览记录每个打开文档的版本和每个关闭文件的磁盘指纹，执行前逐项复核。多文件操作可能部分失败，需要记录已完成项、可恢复的原文及恢复条件，避免回滚覆盖随后发生的新修改。实验已经验证拿到跨模块的编辑计划，真正写入、部分失败恢复和一次撤销整组仍需实现。[跨模块实验](probe/go_backend_test.go)

**LSP 与异步搜索。** 语言服务按 `initialize → initialized → didOpen → didChange → didSave / didClose` 建立状态。Go 客户端应按文档版本先送出增量，再发送依赖它的定义或重命名请求。连接断开时以当前打开的快照重建状态。`go.work` 与 `go.mod` 的根选择影响跨包跳转，项目 SDK、构建标签和环境也应传给运行与测试工具。随处搜索先显示本地动作与文件命中，再合并符号结果。全文搜索只搜索打开文档的当前版本一次，换词取消旧任务，晚到的分批结果按请求号丢弃。[gopls 工作区][g-gopls]

**工具进程和断点。** 每个测试运行、调试会话和终端都要有可关闭的所有者。DAP 的响应和事件可以交错，到达 `stopped` 后才按线程取栈帧，恢复运行后清空上一暂停态的变量引用。本次实验显式协商 DAP 行列从 1 开始，和 NSGo 编辑器的位置在边界换算。终端退出与子进程退出分别处理，窗口关闭时等待子进程收尾。桌面安装测试须覆盖 GUI 启动时的工具路径、缺少工具的可读提示及项目切换后的旧输出。[DAP 规范][g-dap] · [调试实验](probe/debug_test.go) · [NSGo 终端][n-term]

## 5. 本机验证与性能

| 实验 | 输入、断言和观察 |
| --- | --- |
| 中文输入与未保存跳转 | 在含中文和 emoji 的代码行用模拟 IME 把“旧名”改成“新名”。拼音预编辑触发 0 次变更，提交触发 1 次。Go 文档在 UTF-16 第 36 列（从 0 起算）提交增量，拒绝重复的旧版本请求。`gopls` 的定义结果从 `helper.go` 第 3 行变为第 5 行，磁盘仍逐字节保有旧内容。[工作区实验](probe/go_backend_test.go) |
| 保存、测试与 Git | 修改前 `TestValue` 在 `go test -json` 中失败，保存后同一测试通过。系统 Git 的 porcelain v2 输出为 `AM`（新文件早已暂存，工作树又有修改），diff 包含预期删除行和新增行。夹具使用临时文件的直接写入，生产保存事务见第 4 节。[工作区实验](probe/go_backend_test.go) |
| 多模块导航与重命名 | 临时 `go.work` 包含 `app` 和 `arith` 两个模块。禁用模块下载后，真实 `gopls` 从 `app` 跳到 `arith` 的声明。将 `Double` 改为 `Twice` 的响应中，定义与调用各有一个通过范围和替换文本核对的编辑。实验停在预览数据生成处。[跨模块实验](probe/go_backend_test.go) |
| 未保存内容搜索 | 两个文件磁盘上都有旧词，内存中仅改掉其中一个。Go 查询新词只命中该内存文档，查询旧词只命中另一个文件。预先取消的请求返回 `context.Canceled`。大目录遍历中的取消延迟和背压仍待实测。[搜索实验](probe/go_backend_test.go) |
| 真实调试 | 用 `-gcflags=all=-N -l` 构建小程序。Go DAP 客户端设置第 5 行断点并收到 verified，随后停在 `main.main` 第 5 行，求值 `value` 得到 `42`，最后断开。现行实验通过内存连接直连 Delve 1.27.2 的 DAP 服务，系统调试器实际启动夹具。桌面版独立适配器的安装、探测和退出另行验收。[调试实验](probe/debug_test.go) |

**最先要解决的性能问题是全文变更回调。** NSGo 在编辑器内部已经算出变更范围，公开的 `OnChange(string)` 仍会把分块文本拼为一个新字符串。基准在相同文件的第一行交替替换一个 ASCII 字符，关闭高亮与折叠，不建窗口。全文回调只读取长度。每个条件做 3 轮，每轮 30 次，下表取每轮均值的中位数。堆分配表示每次操作累计分配的字节。[回调调用点][n-onchange] · [文本拼接][n-rope] · [可复现基准](probe/editor_bench_test.go)

| 文档大小 | 每次耗时，省略回调 → 读取全文回调 | 每次堆分配，省略回调 → 读取全文回调 |
| --- | ---: | ---: |
| 1 MiB，约 1.6 万行 | 3.66 → 4.10 ms | 1.41 → 6.41 MiB |
| 5 MiB，约 8.2 万行 | 1.49 → 3.16 ms | 1.41 → 26.69 MiB |

同一份 5 MiB 文件每次编辑多分配约 **25.28 MiB**，此时尚未进行前后快照比较、LSP 通信或绘制。1 MiB 和 5 MiB 的行数位于框架“测全部行宽”的 2 万行阈值两侧，所以横向比较应固定文档大小。建议第一阶段直接验证公开增量事件能否覆盖输入、粘贴、多光标、撤销和格式化，然后在真实窗口测按键到绘制的 p95。单次基准数值不能推算整机输入延迟。[行宽策略][n-measure] · [基准源码](probe/editor_bench_test.go)

## 6. 里程碑、成本与验收

假定两名全职工程师并行负责原生工作台和项目服务，至少一人有桌面输入或编辑器经验。下表为顺序累计的日历时间，包含本阶段开发和验收。首版的交付目标是在 macOS 同一窗口里完成一次真实的本地 Go 开发任务。

| 阶段 | 增量 / 累计 | 交付结果与退出条件 |
| --- | --- | --- |
| P0 · 原生编辑链路 | 2–3 周 / 2–3 周 | 从系统对话框开项目，用真实中文输入法在含 emoji 的文件中编辑、保存、重新打开。验候选窗、双 Shift、焦点返回、分屏同文档。对 1/5 MiB 文件测按键到绘制，并决定增量回调的实现。 |
| P1 · 日常编辑与导航 | 3–5 周 / 5–8 周 | 目录树、标签和分屏恢复、Find Action、文件/符号/全文搜索，LSP 补全、诊断、格式化与跳转。分别用单模块和多模块 `go.work` 项目验收。模拟外部改名、脏文件冲突、语言服务退出、快速换词和重开项目。 |
| P2 · 本地开发流程 | 3–5 周 / 8–13 周 | 运行单测 → 定位失败 → 修改 → 重跑通过 → 命中断点、检查变量 → 看 diff、按文件暂存并提交。终端可粘贴、缩放和退出。验证切换项目后输出归属以及停止运行后的子进程清理。 |
| P3 · 可分发内测 | 2–3 周 / **10–16 周** | 跨文件重命名预览、冲突中止、部分失败恢复与整组撤销。用签名安装包验工具发现和终端库加载，在万文件项目上记录性能并回归脏文档恢复。编辑链路若需长期维护 NSGo 分支，在 P0 结束时重估。 |

**性能验收口径。** 对小模块、双模块 `go.work` 和万文件仓库分别记开窗、首文件可输入、首批文件结果、LSP 就绪时间。冷/热缓存分开，连续输入记录 p50/p95，另记空闲 CPU、索引峰值内存和关闭后残留进程。横评时使用同一设备、仓库和语言工具，统计 IDE 以及 `gopls`、调试器等整棵进程树。NativeIDEA 的整机数据以桌面版实测为准。

**其他平台。** Windows 应单测盘符/UNC 的文件 URI、大小写、CRLF、文件替换、ConPTY 和子进程清理。Linux 应在目标发行版实测 GTK 4、输入法、文件监听限额与调试权限。NSGo 上游列出的终端原生库门槛为 macOS 13、Linux glibc 2.28、Windows 10 1809。最终安装包还须结合图形层和工具链验证最低系统版本，测签名产物、库加载与实际包体积。[NSGo 终端分发][n-term] · [NSGo 打包][n-build]

**首版之后的优先级。** 若面向 Agent 用户，下一条验收流程是“创建任务 → 独立 worktree → 实时输出与权限响应 → 审查一轮改动 → 重开任务”。若先扩展语言，选一门与 Go 工具链差异明显的语言，逐项验高亮、导航、重构和调试。插件兼容以一份真实 WIT 插件贯穿加载、授权和原生 UI 贡献点。远程开发以一个 SSH 工作区贯穿启动 Go 服务、路径映射、断网重连和恢复脏缓冲区。这些项目以及数据库、HTTP、Notebook 都需另行排期。

**许可与分发。** NSGo 与 NativeIDEA 均采用 Apache-2.0。若引用第三方代码、快捷键表、图标或翻译，应按实际来源保留适用的版权、许可与 NOTICE，并标明修改。首版依赖清单按实际随包内容生成，包括 NSGo 的第三方组件与 libghostty-vt。系统已有工具和内置分发工具分别统计包体、版本与升级责任。名称和图标另核对商标及第三方授权。[NSGo 许可][n-license] · [NSGo NOTICE][n-notice] · [终端库许可][n-ghost]

## 7. 如何重现实验

在本项目根目录执行以下命令。首条需要 Go 1.27.3、能从 `PATH` 找到的 `gopls` 和 Git。本次使用 `gopls v0.20.0`。第二条通过构建标签启用固定版本的 Delve 库，需要系统允许调试本次测试生成的程序。第三条只运行无窗口编辑器基准。[模块版本](probe/go.mod)

```sh
go -C docs/research/probe test -mod=readonly -count=1 -v .
go -C docs/research/probe test -mod=readonly -tags=delveprobe -run '^TestLocalDelve$' -count=1 -v .
go -C docs/research/probe test -mod=readonly -run '^$' -bench '^BenchmarkEditorChange$' -benchtime=30x -count=3 -benchmem .
```

预期普通测试通过 `TestNativeGoWorkspace`、`TestGoWorkNavigationAndRename`、`TestUnsavedSearch`，调试测试通过 `TestLocalDelve` 并记录断点和局部变量值。当前实验覆盖真实协议、Go 项目工具与无窗口编辑事件。真实桌面输入法、长时间连续编辑、跨文件写入恢复、终端与运行面板集成以及 Windows/Linux 打包是下一阶段验收项。

**本机 Delve 配置事件。** 早期实验给 `dlv` CLI 指定了临时 `XDG_CONFIG_HOME`。Delve 把 `~/.dlv/config.yml` 移入测试临时目录并删除旧目录，测试退出时清理了临时副本。原位置与迁移目标均已检查，Time Machine 没有配置备份目标，数据卷没有列出本地快照，在已检查的 VS Code 与 Cursor 本地历史中也没有找到该文件。原配置尚未恢复，旧目录中其他内容无法确认。仓库内调试实验已改用显式配置的 Delve DAP 库，在此方式下重新通过断点、调用栈与变量断言。[Delve 迁移实现][g-dlvconfig] · [当前调试实验](probe/debug_test.go)

[n-tag]: https://github.com/nsgo-dev/nsgo/tree/a287494396df563f6ae372c53da4ff3cc96b5c08
[n-arch]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/ARCHITECTURE.md
[n-module]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/go.mod
[n-readme]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/README.zh-CN.md
[n-dock]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/base/dock/state.go
[n-command]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/base/command.go#L11-L24
[n-keys]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/core/keys.go#L164-L178
[n-api]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/base/editor/api.go
[n-demo]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/examples/gallery/editor_lsp.go#L14-L25
[n-editor]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/docs/architecture/editor.md
[n-term]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/docs/architecture/terminal.md
[n-chat]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/ui/chat/chat.go
[n-post]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/core/reactive.go#L458-L467
[n-onchange]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/base/editor/editor.go#L287-L328
[n-ref]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/base/editor/ref.go
[n-rope]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/base/editor/rope.go#L110-L123
[n-measure]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/base/editor/editor.go#L19-L27
[n-build]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/docs/public/en/building.md
[n-license]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/LICENSE
[n-notice]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/NOTICE
[n-ghost]: https://github.com/nsgo-dev/nsgo/blob/a287494396df563f6ae372c53da4ff3cc96b5c08/base/terminal/internal/library/LICENSE
[g-fsnotify]: https://pkg.go.dev/github.com/fsnotify/fsnotify
[g-parser]: https://pkg.go.dev/go/parser
[g-lsp]: https://microsoft.github.io/language-server-protocol/specifications/lsp/3.17/specification/
[g-test]: https://pkg.go.dev/cmd/test2json#hdr-Output_Format
[g-dap]: https://microsoft.github.io/debug-adapter-protocol/specification
[g-git]: https://git-scm.com/docs/git-status
[g-gopls]: https://go.dev/gopls/workspace
[g-dlvconfig]: https://github.com/go-delve/delve/blob/v1.27.2/pkg/config/config.go#L219-L242
