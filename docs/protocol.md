# Gemini 网页桥接技术协议

本文档为 `gemini-tab2api` 的核心架构与通信契约规范，供 **Go 网关（Wails 后端）**、**WXT 浏览器扩展** 及 **托管浏览器管理模块** 共同遵循。项目定位为纯本机（`127.0.0.1`）高性能编程 Agent 桥接器，采用全新轻量化设计，无历史兼容包袱。

## 1. 总体架构与双环境隔离

### 1.1 系统拓扑与数据流

```text
OpenAI 客户端 ── 本机 HTTP / SSE ── Go Gateway（Wails 进程内）
                                       │ 本机 WebSocket (/ws)
                                       ▼
                              MV3 Background SW
                                       │ Chromium 扩展 Port / 顶层文档
                                       ▼
                               Content Script (ISOLATED)
                                  │ 操作输入框、发送/停止按钮
                                  └──── MAIN Hook（响应旁读）◄── 页面自身 Fetch / XHR ──► Gemini Web
```

**核心设计原则：**

1. **零凭证提取**：受管浏览器是唯一持有 Google 登录态并访问 Gemini 会话的组件。不读取 Cookie、不提取网页内部 Token，所有同源鉴权均由浏览器原生托管。
2. **原生发包与无侵入旁读**：由受管页面自身发起请求；注入页面主世界的 `MAIN Hook` 旁路读取原始响应流并经 `window.postMessage` 递交给隔离环境的 `Content Script`，完整保留未渲染的 Markdown 与 LaTeX 源码。
3. **单一状态中枢**：`Background SW` 负责维护标签页池与租约调度；Go 网关负责多轮上下文路由、工具调用编解码、OpenAI 协议序列化及 SQLite 路由索引持久化。

### 1.2 代码模块划分

| 模块路径 | 核心职责 |
| :--- | :--- |
| `main.go` | 解析启动参数，嵌入前端、扩展与图标资源。 |
| `internal/app` | 管理 Wails 生命周期与托盘，协调浏览器、扩展和网关启动及退出。发布时通过 `internal/app.Version` 注入版本号。 |
| `internal/logs` | 保存当前环境的应用和网关诊断事件，管理文件轮转与最近记录。 |
| `internal/desktop` | 向控制面板提供运行状态、安装 Chromium、显示和隐藏浏览器、复制连接信息及退出等操作。 |
| `internal/env` | 解析环境目录与默认端口，管理单实例锁。 |
| `internal/storage` | 读写 `config.json`，同步扩展及配对信息，使用 SQLite 保存身份与会话路由。 |
| `internal/browser` | 安装并托管 Chromium。Windows 通过 Job Object 管理进程树并支持显示和隐藏浏览器窗口，Unix 使用进程组。 |
| `internal/gateway` | 基于 Go 标准库与 `github.com/coder/websocket` 提供 OpenAI HTTP/SSE 接口、本地 WebSocket 调度中心、内存并发锁与有界等待队列、以及工具编解码。 |
| `extension/` | 基于 WXT 构建的 Chromium MV3 扩展。构建产物 `extension/.output/chrome-mv3/` 内嵌进发行版单文件可执行程序，运行期解包至环境私有目录，**构建产物内不含任何密钥**。 |
| `frontend/` & Wails v3 | React/TypeScript 桌面控制面板通过 Wails 绑定访问 `internal/desktop`。 |

### 1.3 轻量双环境运行分流（`prod` / `dev`）

开发构建可通过 `--dev` 启用独立的调试环境。发行构建只提供生产环境。两个环境分别使用独立的数据目录。

| 隔离项 | 生产环境（默认 `prod`） | 开发调试（`--dev`） |
| :--- | :--- | :--- |
| **默认监听端点** | `http://127.0.0.1:18765` | `http://127.0.0.1:28765` |
| **状态根目录** | `<用户数据目录>/GeminiTab2API/prod/` | `<用户数据目录>/GeminiTab2API/dev/` |
| **OS 单实例锁** | Windows 使用 `gemini-tab2api-prod`，Unix 使用环境目录中的 `instance.lock` | Windows 使用 `gemini-tab2api-dev`，Unix 使用环境目录中的 `instance.lock` |
| **扩展发现方式** | 读取本环境解包扩展内的私有 `bridge-bootstrap.json` | 同左（独立目录与独立密钥） |

- 用户数据根目录：Windows 取 `%LocalAppData%`，macOS 取 `~/Library/Application Support`，Linux 取 `$XDG_DATA_HOME`（缺省 `~/.local/share`）。
- Windows 和 macOS（x64、ARM64）以及 Linux x64 使用当前环境 `browser/` 下的独立 Chromium。缺失时等待用户点击安装，下载并解压官方快照。
- Linux ARM64 优先使用系统 Chromium。缺失时，用户点击安装后通过 `pkexec` 请求系统授权，分别调用 Debian 的 apt-get、Ubuntu 的 snap、Fedora 的 dnf 或 Arch 的 pacman。其他发行版需手动安装，点击重试后重新探测。
- Chromium 通过 `--user-data-dir` 使用当前环境的 `profile/`，通过 `--load-extension` 自动加载同环境的 `extension/`。Snap 版改用 `~/snap/chromium/common/GeminiTab2API/<模式>/` 下的这两个目录，配置和数据库路径保持不变。
- 解包时根据后台脚本的 SHA-256 摘要生成 `background-<前 16 位十六进制摘要>.js` 和四段数字版本号。脚本与配对文件就绪后，再写入 `manifest.json` 的 `background.service_worker` 和 `version`，避免 Chromium 沿用旧的 MV3 后台脚本。清单的 `key` 保持不变，扩展 ID 与网关校验的来源一致。该版本号仅用于区分本地解包脚本，不保证递增。
- 启动时先取得 OS 级单实例锁，加载配置并确认 Chromium 可用，再绑定回环端口、准备扩展与当前环境的 `bridge-bootstrap.json`，最后启动浏览器。端口被占用时报告错误。

## 2. 安全边界与本地认证协议

### 2.1 Gateway ↔ Extension 私有化部署与单步密钥认证

1. **无密钥通用包**：嵌入发行版可执行文件内的扩展包不包含任何硬编码密钥或端口配置。
2. **动态生成凭据**：首次初始化时为当前环境生成实例 UUID 并写入 SQLite，每次启动时重新生成配对密钥。
   - 环境安装 UUID（`instanceId`）
   - 256 位本地配对密钥 `pairingKey`（64 位小写 hex）
3. **私有 Bootstrap 注入**：每次启动将通用扩展就地同步到当前环境的私有目录，不删除目录，并原子写入受当前桌面用户 ACL 保护的 `bridge-bootstrap.json`：
   ```json
   {
     "protocol": 1,
     "env": "prod",
     "instanceId": "9ea55198-5a0d-4ada-83c6-ed4c12af3676",
     "wsUrl": "ws://127.0.0.1:18765/ws",
     "pairingKey": "<64-hex-chars>"
   }
   ```
   该文件仅由 `Background SW` 通过 `runtime.getURL("bridge-bootstrap.json")` 读取，严禁列入 `web_accessible_resources`，不暴露给 `Content Script` 或任何网页。
4. **单步密钥认证**：
   - WebSocket 仅监听回环地址 `127.0.0.1`，握手时强制校验 `Origin` 必须匹配已登记的 `chrome-extension://<extensionId>`。
   - 扩展连接后直接发送 `ext:hello` 携带 `pairingKey`、`instanceId` 与 `capabilities`；网关使用常量时间比对（`crypto/subtle.ConstantTimeCompare`）校验通过后，分配本次连接 UUID `connectionId` 并回复 `gw:hello_ack`（总超时 `5 s`）。

### 2.2 OpenAI HTTP 接口鉴权

- 初始化时自动生成高熵随机 `api_key`（独立于扩展配对密钥）存入 `config.json`，并在桌面 GUI 面板中提供一键复制按钮，防止本机其他网页跨站调用本地端口。
- `/v1/models` 与 `/v1/chat/completions` 统一强制校验 `Authorization: Bearer <api_key>` 请求头，采用常量时间比对。
- 仅绑定 `127.0.0.1`，不开放 CORS。日志与内存历史严禁输出 Bearer Token、配对密钥、对话原文、附件内容或工具参数。

## 3. Gemini 网页交互与原始流截取

### 3.1 页面交互流程（Content Script）

1. **前置检查与动态模型探测**：
   - **登录态**：若页面跳转至 `https://accounts.google.com/` 或存在可见登录按钮，立即通知后台进入 `gemini_login_required` (401) 状态。
   - **登录就绪与可用模型探测**：检测到跳转回 Gemini 且输入框就绪时，扩展展开一次模型下拉菜单（`bard-mode-menu-button`），扫描所有可点击的 `menuitemradio` 选项（过滤不可用及升级引导项）并映射为标准桥接模型 ID 列表 `availableModels`，随后立即向后台主动推送 `ext:status`（`access: "ready"`, `availableModels`）。
   - **账号限制**：若导航至 `https://myaccount.google.com/restrictions/...`，触发受限闩锁，清空队列并拒绝新请求（`gemini_account_restricted`, 403），引导用户在可见窗口中处理。
2. **模型与思考档位按需选择**：
   - 先读取当前页面模型胶囊显示的模型与思考档位状态，**若已与目标模型及档位一致，直接跳过下拉菜单操作**。
   - 仅在需要切换时展开 `bard-mode-menu-button` 菜单，通过 `data-test-id` 或名称选中目标模型与思考档位并确认 `aria-checked="true"`。显式请求 `gemini-auto` 时按名称选择 Auto 模型并跳过思考档位子菜单；除该显式请求外，若页面无目标档位选项则返回错误，绝不静默降级为 Auto。
3. **附件上传**：
   - 定位 `.ql-editor[contenteditable]` 所属输入区的上传组件与隐藏 `<input type="file">`（若分离为媒体与文档双控件，则按 MIME 自动分流）。
   - 通过 `DataTransfer` 挂载 `File` 列表并触发 `input` 与 `change` 事件，轮询核验预览卡片数量、文件名及缩略图就绪且无 loading 指示器（超时 `60 s`）。
4. **文本注入与提交**：
   - 如果上一轮在同一页面、同一会话 URL 上刚成功结束，且其选中的响应流还未关闭，续聊写入前先等该流结束，最迟等到上一轮成功后的 2.5 秒。重检页面和任务归属后再继续。
   - 确认输入框无残留草稿后写入文本，定位唯一可用发送按钮并触发点击。进入 `confirm_submit` 阶段，若 12 秒内未确认提交，返回 `503 gemini_submit_unconfirmed`，不自动重发。

### 3.2 MAIN Hook 响应旁读与流解析

`MAIN Hook` 在页面主世界重写 `window.fetch` 与 `XMLHttpRequest`：保持原调用与返回值不变，通过 `response.clone()`（流式 `TextDecoder`）或 XHR `responseText` 增量截取响应，仅向 `location.origin` 发送 `window.postMessage` 事件（过滤一切敏感请求头与凭证）。

- **主路径（MVP 必选）：`processSession`（Protobuf over Base64 流）**
  - 匹配条件：`origin + pathname === "https://geminiweb-pa.clients6.google.com/v1/processSession"` 的 2xx `GET` 响应。
  - 同一接口允许预先建立 GET 响应流。MAIN 用 POST 表单的 `ofs` 区分初始化（`0`）、发送正文（`1`）和收尾（`2`），无法识别时标为未知。`ofs = 0` 且 `count >= 2` 的合并批次包含正文，按正文 POST 处理。
  - MAIN 在内存中按 `SID` 与 `gsessionid` 的组合分配页面内局部通道编号，传给 ISOLATED 用于配对。网关只接收匹配结果、GET 流序号等时序信息，不接收局部通道编号。原始通道标识和 POST 正文均不离开 MAIN。
  - 解析规则：增量扫描双引号字符串（单串上限 `4 MiB`），反转义并 `atob` 解码为二进制后，沿 Protobuf wire 路径 `2 → 7 → 1 → 4 → 4 → 5 → 2 → 1` 提取 `length-delimited` 字节流并以严格 UTF-8 解码为累计正文快照（该路径仅含正文，不含思考过程）。
- **预留兼容扩展位：`StreamGenerate`（长度分帧 JSON 流，首版暂不实现）**
  - 扩展内部消息保留 `endpoint` 枚举字段以便后续扩展。若未来需兼容未切流账号，可按需挂载 `hostname === "gemini.google.com"` 且路径匹配 `/StreamGenerate/i` 的解析器（剥离 `)]}'` 前缀与 `^(\d+)\r?\n` 长度帧，从 `wrb.fr` 提取正文及思考字段）。

### 3.3 尾部观察缓冲与链接防篡改暂扣（Reply Buffer）

针对 Gemini 网页端在流式生成过程中会对末尾 URL 进行自动补全和超链接改写的特性，输出缓冲器对累计正文快照执行轻量边界保护：

- **尾部观察窗口**：保留最末尾 `64` 个 UTF-16 单元留在本地缓冲队列中暂不发出，仅释放前面的稳定前缀，并通过 `Intl.Segmenter` 对齐至字素簇（Grapheme Cluster）边界。
- **链接动态保护**：未闭合的 Markdown 链接与裸 HTTP(S) 网址跨越观察窗口时，暂扣范围随链接增长，不按固定字符数截断。确认边界后再释放稳定内容。
- **流式一致性**：每次收到累计快照时，已发送的前缀必须保持一致。尚在缓冲区内的改写以最新快照为准。若改写触及已发送前缀，扩展发送 `gemini_network_reply_inconsistent`，网关停止输出正文，不保存续聊检查点。尚未开始 SSE 时返回 HTTP 502；已开始时发送错误帧并以 `[DONE]` 结束。客户端应丢弃本次结果，可改用非流式请求重试。
- **最终快照**：流式请求正常完成时通过 `flush()` 释放未发送的剩余文本。非流式请求不发送中间版本，仅在完成时使用最终正文快照，避免将不同版本的片段拼接到一起。

### 3.4 完成判定条件

点击后观察到正文 POST，且它与同一通道中的活跃 GET 配对成功，即可确认提交。随后只允许该通道的 GET 作为候选，仍需获得有效正文才能锁定回复流。配对本身不产生正文。初始化、收尾或未知 POST 均不足以确认提交。

顶层仅有一个空字段 `.1` 的帧记为 ACK。它只表示观察到确认帧，不能据此确认提交、判断生成已开始、认定收到正文或结束等待。

提交后，若当前仍有效的候选流在同一条 `.2.7.1.4.4` 消息中同时带有 `.2.1`、`.2.2`、`.5.1` 的会话、回复及候选标识（分别以 `c_`、`r_`、`rc_` 开头，后接 16 位小写十六进制），且对应的 `.5.2.1` 正文字段长度为零，也可确认生成已开始。扩展内部仅传递布尔标记，不上报标识值。该证据只用来确认提交，不选定回复流、不产生正文、不作为完成信号。单独的空正文或仅观察到请求开始均不满足条件。

若消息已确认发送，所有候选响应流都在取得有效正文前中断，且页面连续空闲 5 秒、期间没有新候选流，扩展会提前结束等待，返回 `504 gemini_reply_unavailable`，日志原因记为 `empty_stream_interrupted`。这项判断不改变其他超时设置，也不会自动重发。

仅信任原始网络流作为正文来源，不抓取网页渲染后的 DOM 文本。已选中的 `processSession` 流取得有效正文后，若传输正常 `load`、曾观察到停止按钮、检测到有效 Done，或满足以下完整末帧条件，仍需等待页面回到 `idle` 且正文稳定 `120 ms`，才执行 `flush` 并结束本轮生成。若超时仍未捕获到有效网络输出，直接报错（`gemini_reply_timeout` / `gemini_reply_unavailable`）。

有效 Done 要求已选流的同一候选中同时存在有效正文与 `.2.7.1.1 = 1`。单独的元数据帧保留此前的 Done 状态。若后续新正文没有该标记，则此前的 Done 失效。明确的传输错误仍作为失败处理，其他流的 Done 不参与当前回复完成判断。

完整末帧条件要求已选流在非空正文后出现长度为零的 Protobuf 字段 `.2.7.1.4.4.52`，下一帧仅包含长度为零的顶层字段 `.4`，且该流以明确的 HTTP 2xx 和 `abort` 结束。后续正文、其他帧或未解析完的字符串会使该证据失效。单独的中断、空帧或其他流的末帧均不能证明回复完成。

## 4. 附件处理、长文本转文件与客户端工具调用

### 4.1 附件归一化与大小预算

- **仅支持内联 Base64 附件**：解析 `messages[].content` 中的 `text`、`image_url`（仅接受 `data:image/...;base64,...`，支持 PNG/JPEG/WebP/GIF 并校验文件头魔数）与 `file`（支持标准 Base64 / Data URI，校验显示文件名合法性）。明确拒绝 `http(s)://` 远程图片链接与 `file_id`（返回 `400`），网关不主动发起外网附件下载。
- **全局字节预算**：HTTP 请求体上限 `64 MiB`；单次派发所有附件解码后总计上限 `32 MiB`；序列化后的 WebSocket 下行消息上限 `60 MiB`。

### 4.2 长 Prompt 自动转单个 `.txt` 附件

- **触发阈值**：完整的逻辑 Prompt 由 `<messages>`、启用时的 `<functions>` 和末尾的工具调用规则组成。用 `utf8.RuneCountInString` 统计 Unicode 字符，严格超过 `128,000` 才转换；等于或低于阈值时，提示词格式和附件行为不变。`usage` 仍按逻辑 Prompt 的字符数估算，工具定义只计一次。
- **虚拟文件**：用一个 UTF-8 `text/plain` 附件保存完整的 `<messages>` 和启用时的 `<functions>`，不写入磁盘，也不把工具调用规则重复放进文件。文件名为 `gt2a_context_mN_hhhhhh.txt`：`N` 是请求中 `messages` 数组的长度，包含所有角色，不单独计内容块或工具调用，也不补零；`hhhhhh` 是实际文件内容的 SHA-256 前 3 字节的小写十六进制。与用户附件重名时按现有规则去重，输入框引用最终文件名。
- **输入框内容**：以 ``The conversation history and available <functions> are provided in the attached file `gt2a_context_m5_a1b2c3.txt`. Read it carefully and respond to the latest turn.`` 起首，替换为实际文件名。启用工具时，在末尾保留带本轮实际开闭标签的工具调用规则和完整示例，与内联提示词使用同一规则；若在规则前重复 `<functions>` 会超过字符阈值，则只在附件中保留本轮选定版本的工具定义（完整版或简版）。无工具或 `tool_choice: "none"` 时不附加工具定义或调用规则。
- **附件槽位**：保留本轮用户附件及原有顺序，虚拟文件追加在末尾。转换需要在 10 个附件槽位中保留 1 个，因此最多允许 9 个用户附件；没有空槽时返回 HTTP `400 invalid_attachment`。不转换时仍可带 10 个用户附件。转换不放宽 HTTP 请求体和 WS 任务各自的 64 MiB 限额。

### 4.3 客户端工具调用（`tool_calls`）编解码协议

网页版 Gemini 不直接接收 OpenAI `tools` 参数。网关将对话和工具定义写入提示词，从模型的可见正文中解析工具调用；工具完全由客户端执行，网关和扩展不执行工具。

1. **对话输入**：每轮请求（包括只有一条 `user` 消息的请求）都使用 `<messages>`，按原顺序放入 `system`、`developer`、`user`、`assistant`、`tool` 角色的 `<message role="…">`。正文置于 CDATA，文本 part 以换行拼接。全量发送历史且本轮启用工具时，`assistant` 的历史调用统一使用本轮确定的 `<gt2a_tool_calls_<id>>...</gt2a_tool_calls_<id>>` 标签序列化，使整段历史与本轮调用指令保持一致；本轮未启用工具时，历史调用回退使用固定 `<gt2a_tool_calls>...</gt2a_tool_calls>` 块。调用块放在同一条消息的正文之后，不写调用 ID；有调用且 `content` 为 `null` 或省略时，仅写调用块。历史参数按名称排序，JSON 字符串写成 `type="string"`，其他 JSON 值写成 `type="json"`。工具结果使用 `<message role="tool" call_id="…">`，其中 `call_id` 来自客户端的 `tool_call_id`。属性中的 `& < > " '` 使用 XML 实体；CDATA 中的字面 `]]>` 写作 `]]]]><![CDATA[>`。
2. **工具清单与调用约束**：只接受名称合法且不重复的 `function` 工具。启用工具时，在 `</messages>` 后以 `<functions><![CDATA[...]]></functions>` 附上工具数组，完整版每项包含 `name`、`description`、`parameters`（缺省 `{}`），最后追加不包裹在 XML 里的调用规范。`tools: null` 视为未提供工具。未提供 `tool_choice` 或其值为 `null` 时，有工具默认为 `auto`，无工具默认为 `none`。`auto` 允许零个或多个调用，`required` 要求至少一次调用且必须提供工具；`parallel_tool_calls` 默认为 `true`，为 `false` 时一轮最多一个 `<call>`。指定函数时，只下发该函数并要求恰好调用一次。无工具或 `tool_choice: "none"` 时，不发工具清单或调用规则，也不解析回复中的工具块。不合法的工具清单或选择分别返回 HTTP `400 invalid_tools` 或 `400 invalid_tool_choice`。
   - **简版格式**：只省略工具顶层 `description` 和 `parameters` 的标准 JSON Schema 节点上的 `description` 注解。`properties`、`$defs` 等字典中的名称不删，`required`、`enum`、`const`、`default`、`examples` 和未知扩展数据不递归修改，也不展开 `$ref`。每轮的调用规则、允许列表和校验仍使用完整定义。
   - **发送与刷新**：首次、空白页、未确认续聊、缺少刷新状态、模型变化或完整有效工具列表变化时发完整版。指纹基于本轮 `tool_choice` 筛选后的完整定义（含说明），不参与路由匹配。仅在同一对话确认续聊、模型和指纹相同、连续成功的简版不足 16 轮且累计字符加本轮增量正文不超过 `196,000` 个 Unicode 字符时，才发简版。
   - **计数与长文本**：成功简版将本轮增量消息正文（含工具结果）和可见回复计入累计，不计历史、附件占位、XML 或工具清单；单独提交的工具结果算一轮。完整版成功后计数清零，无工具的成功回复清空刷新状态，失败或取消不推进。4.2 的 `128,000` 字符阈值按本轮实际准备发送的内容计算，虚拟文本附件与输入框使用相同版本的工具清单。
3. **输出格式**：工具调用标签 ID（`tool_tag_id`）持久化绑定在每条 Gemini 网页对话（`conversation_url`）上。启用工具时，若确认续聊命中且该会话已绑定非空 `tool_tag_id`，则直接复用该 ID；若为新建空白 `/app`、并发分叉/回退或该会话尚未绑定 `tool_tag_id`，则取本轮请求 UUID 的首段（8 位小写十六进制）作为 `tool_tag_id` 并在本轮成功后持久化锁定，生成标签名 `gt2a_tool_calls_<id>`。实际开闭标签和完整示例随提示词给出，不得自行生成标识或沿用其他会话、轮次的标签。只在可见正文中输出一个调用块，用 `xml` 代码围栏包住整个块，包括动态开闭标签。起始和结束围栏都使用三个反引号，围栏与开闭标签各从行首独占一行。普通正文放在围栏外。历史调用仍按第 1 项序列化，不加围栏。不在思考内容中输出调用块，也不添加调用 ID。不调用工具时直接正常回复。`type="string"` 的 CDATA 保留真实换行、引号和反斜杠，不做 JSON 转义；`type="json"` 的 CDATA 必须是合法 JSON 值。函数和参数应来自 `<functions>`。URL 参数和命令行中的网址应保留为纯 URL，不转换成 Markdown 链接。需要写入文档等内容的 Markdown 保持原样。提示词只允许模型输出 `type="string"` 或 `type="json"`；网关解析时对 `type` 去除两端空白并转小写，`string`、`text`、空值和省略的 `type` 按纯文本处理，其余类型统一按 JSON 解析，解析失败直接返回 HTTP `502 invalid_tool_call`，不降级为字符串。
   ````text
   ```xml
   <gt2a_tool_calls_a1b2c3d4>
   <call name="summarize">
   <arg name="topic" type="string"><![CDATA[line one
   line two]]></arg>
   <arg name="options" type="json"><![CDATA[{"short":true}]]></arg>
   </call>
   </gt2a_tool_calls_a1b2c3d4>
   ```
   ````
4. **流式状态机**：仅解析 `channel: "text"`。正文状态下只在线首识别本轮精确的开闭标签；可能匹配的尾部跨增量暂扣，不匹配则原样放行。历史固定标签、其他轮次标签及正文中的行内引用不触发工具解析，不回退到旧标记。遇到本轮开标签后缓冲至本轮闭标签；解析器仍兼容无围栏的调用块和原有内外围栏格式，仅对已匹配的工具块处理围栏。普通围栏示例仍作为正文下发。网关不自动改写参数中的链接。参数以完整的 `]]></arg>` 为结束边界，CDATA 中的字面标签不截断调用块，分段转义还原成 `]]>`。块必须闭合、非空且唯一，可包含多条符合约束的 `<call>`；函数须在允许列表内，同一调用的参数名不得重复，JSON 参数须合法。必须调用但未识别到本轮调用块时报 HTTP `502 tool_call_required`；本轮孤立闭标签、未闭合或重复的本轮块，以及块内其他格式错误报 `502 invalid_tool_call`。若 SSE 已开始，则发送错误帧和 `[DONE]`。
5. **OpenAI 响应**：校验通过后为每个调用生成 `call_<32位hex>`，将参数序列化为 `function.arguments` JSON 字符串，保留块外正文。流式先发 `assistant` 角色，再发正文及带索引的 `delta.tool_calls`，最后以空 `delta` 和 `finish_reason: "tool_calls"` 结束；按需发送 `usage`，之后发 `[DONE]`。非流式将调用写入 `message.tool_calls`；只有调用没有正文时 `content` 为 `null`。无工具调用时仍以 `finish_reason: "stop"` 结束。

## 5. 多轮会话路由与存储设计

### 5.1 会话路由协议

网页精确会话 URL（`https://gemini.google.com/app/<id>`）是可靠续聊的路由锚点。续聊索引不存储聊天原文，使用联合键 **`(namespace_id, prefix_hash) → conversation_url`** 定位现有会话：

1. **联合定位键定义**：
   - **`namespace_id`**：非空 `prompt_cache_key` 记为 `"pc:<val>"`；未提供或为空时，命名空间为空串。
   - **`prefix_hash`**：按顺序序列化消息所得的 SHA-256 十六进制指纹，包含角色、正文、原始附件内容和工具调用/结果。只在非空后缀之前的最后一条 `assistant` 消息边界查找，不能仅凭命名空间或当前活动页面续聊。`tools`、`tool_choice`、模型和思考档位均不入键，仅改变这些设置不触发新分支。

2. **当前实现：多标签页续聊和检查点**：
   - **先确认页面，再选择发送内容**：网关按 `max_concurrency` 维护并发请求槽位；扩展为每个请求绑定一个受管 Gemini 标签页，每个标签页独占一个独立浏览器窗口且窗口内严格只有一个活动标签页。前缀命中且目标 `conversation_url` 未被占用时，确认该标签已打开指定的精确 URL；未命中或准备阶段无法确认命中页时，在该标签上打开或重载空白 `/app`。同一 `conversation_url` 已被占用时，网关跳过复用并自动新开空白对话标签页并发分叉。登录或权限错误不当作续聊命中。若连空白页也无法确认，不发送任何提示词。
   - **确认命中才发后缀**：命中且页面确认后，仅序列化发送边界后的消息；空白页发送全量。增量包含所有新增 `tool` 消息，可供模型按前一条已确认回复中工具调用 ID 的顺序关联结果。两种方式均保留本轮工具定义、约束、附件和 4.2 的长文本处理；文件名中的消息数仍取原请求总条数。
   - **失效与推进**：续聊任务派发前删除该 URL 的旧检查点。流式与非流式都在可见正文和工具调用校验完成后，用客户端收到的规范 `assistant` 消息（包括工具调用 ID、参数和工具型回复的 `null` 正文）续算同一指纹。仅成功且取得精确 URL 时，在成功终帧前原子将 `(namespace_id, new_full_hash)` 指向该 URL，并确保每个 URL 只保留当前检查点。新会话没有精确 URL 时仍返回回复，但不登记路由；续聊终态 URL 不一致、失败或取消时不登记。

3. **当轮工具调用校验**：启用工具时，网关在向客户端输出 `tool_calls` 前，按 4.3 用本轮 `tools` 和 `tool_choice` 确定的允许列表校验模型本轮可见正文中的调用。若工具名不在允许列表内，拒绝工具块并报 `invalid_tool_call`，不将其作为 `tool_calls` 下发，也不推进成功路由指针。历史工具调用不受本轮允许列表约束；未启用工具时仍按 4.3，不解析回复中的工具块。

4. **标签页池与并发隔离（已实现）**：
   - **分支并存与并发隔离**：主 Agent 与并发子 Agent（如共享同一 `prompt_cache_key` 的多个 `explore` 任务）因历史消息前缀不同，各自生成独立的 `prefix_hash`，天然隔离到不同网页标签页互不干扰；用户在客户端修改历史消息时亦自动开启新分支且**绝不关闭或销毁同命名空间下的旧标签页**。
   - **目标 URL 忙碌自动分叉**：并发互斥锁由 Go 网关在内存中维护（`map[string]bool`），粒度绑定在具体的 `conversation_url` 上。同一命名空间下的不同分支可在 `max_concurrency` 配额内完全并行执行；若极短时间内多个请求命中相同的路由键且目标 `conversation_url` 正被占用，后到请求自动跳过复用并**新开一个空白对话标签页并发执行**，不返回 `409`。
   - **标签页管理范围**：独立 Chromium 里所有与扩展建立连接的 Gemini 对话页都由同一标签页池管理，包括用户手动打开的页面。扩展按当前连接重建内存池，不持久化标签页名单。关闭标签页不会删除 SQLite 的续聊检查点。
   - **预热和回收**：扩展按分钟维护标签页池。`min_warm_tabs` 默认 1，设为 0 可关闭主动预热。`max_warm_tabs` 默认 8，预热下限不超过上限。`idle_tab_timeout_ms` 默认 300000（5 分钟），达到空闲时限后按需回收。需要新开页面且已达上限时优先回收最久未活动的空闲页。回收保留最后一个主页面，并跳过有草稿、正在生成或被请求占用的页面。

### 5.2 SQLite 数据库结构（`state.sqlite3`）

环境初始化时打开当前环境的数据库，创建缺失的表。SQLite 仅保存实例标识、路由、前缀指纹与必要元数据，不保存聊天原文。SQLite 连接配置如下。

```sql
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;
```

**事务规范**：所有数据库写入必须在短事务内完成，**严禁在持有数据库事务期间等待网络 I/O、WebSocket 响应或 UI 操作**。成功回复有可登记的精确 URL 时，在向客户端发送 HTTP 成功终帧**之前**提交新检查点。

| 表名 | 核心字段与索引说明 |
| :--- | :--- |
| `meta` | 用 `instance_id` 保存当前环境的实例 UUID。 |
| `conversations` | `conversation_id` (PK), `conversation_url`, `model`, `effort`, `tool_tag_id`, `state` (`ready`/`retired`), `created_at`, `updated_at`。建 `UNIQUE(conversation_url)`。 |
| `route_pointers` | `(namespace_id, prefix_hash)` 联合主键，`conversation_id` (唯一 FK)，`updated_at`。`tool_refresh_json` 随检查点记录完整工具定义指纹、连续简版轮数及累计字符数，不参与路由。续聊所需 ID 来自已经匹配的前缀。过期清理属于后续设计。 |
| `request_log`（后续设计） | `request_id` (PK), `model`, `effort`, `stream`, `http_status`, `error_code`, `duration_ms`, `created_at`。仅存脱敏统计摘要供 GUI 面板查看。 |

### 5.3 桌面设置与配置文件（`config.json`）

```json
{
  "silent_start": false,
  "close_to_tray": true,
  "capture_failures": false,
  "port": 18765,
  "api_key": "<auto-generated-high-entropy-key>",
  "browser_mode": "hidden",
  "max_concurrency": 6,
  "max_queued": 6,
  "min_warm_tabs": 1,
  "max_warm_tabs": 8,
  "idle_tab_timeout_ms": 300000,
  "queue_timeout_ms": 30000,
  "run_timeout_ms": 330000,
  "default_model": "gemini-4-neon",
  "default_effort": "high"
}
```

- `capture_failures` 对应「接入与设置 → 异常诊断 → 异常响应留存」。配置缺失时，开发环境默认开启，正式环境默认关闭。两者各自保存设置，切换后立即生效。详见 7.4。
- API Key 在编辑时可读取或生成草稿，常规状态轮询不返回密钥。保存成功后新请求立即使用新密钥，已通过鉴权的请求继续运行。保存失败时继续使用原密钥。
- 开机自启保存在当前用户的系统登录项中，Windows 使用当前用户的 Run 项，macOS 使用 LaunchAgent，Linux 使用 XDG Autostart。开发与正式环境使用不同登录项，开发环境额外传递 `--dev`。开启自启需要从固定位置运行构建产物，移动程序后应重新设置。
- Windows 和 macOS 支持托盘。`silent_start` 决定启动时是否隐藏主面板，缺少 Chromium 时仍显示安装界面。`close_to_tray` 决定关闭主面板时收起到托盘还是退出。无托盘的平台忽略这两项，关闭主面板直接退出。明确点击退出程序始终停止网关。
- 清除浏览器数据只清理受管 Chromium 的用户目录，不删除网关配置、数据库、运行日志和 Chromium 程序文件。检查更新仅由用户手动触发，查询 `CaelixOrbit/gemini-tab2api` 的 GitHub 最新正式 Release。开发版只展示版本信息和发布页链接。
- 正式版检查到更高版本后，用户点击下载才调用 `StartUpdate`。后端依据已确认的标签、操作系统与架构，从同一 Release 下载 `checksums.txt` 和对应的 `.exe`、`.zip` 或 `.tar.gz`，核对 SHA-256 后暂存更新。校验值来自同一发布源，用于核对文件完整性。
- `UpdateStatus` 返回 `state`、`percent`、`version`、`error`。状态依次为 `idle`、`downloading`、`verifying`、`ready`、`installing`，下载、校验或安装失败进入 `failed`，可重试。下载完成后必须由用户点击重启并调用 `RestartToUpdate` 才替换程序。正常退出时取消下载并清理未安装的暂存文件。已安装的更新等待网关关闭、单实例锁释放后启动。

## 6. Gateway ↔ Extension 完整通信协议与浏览器生命周期

### 6.1 WebSocket 消息格式与生命周期

- **传输规范**：单条完整的 WebSocket Text Frame 对应一个 UTF-8 JSON 对象（不支持二进制帧与批量数组）。每环境同一时刻仅允许一个活跃的扩展连接；若扩展重连，先使旧 `connectionId` 失效并终止其未完成请求，再接纳新连接。
- **心跳保活**：网关每 `20 s` 发送带递增正整数 `nonce` 的 `gw:ping`，SW 必须回复相同 `nonce` 的 `ext:pong`；超过 `60 s` 未收到匹配 `pong` 则主动断开并触发指数退避重连（`1 s` 起步，最大 `60 s`，带随机抖动）。
- **续聊能力**：`ext:hello` 声明 `resumeConversations`，由 `gw:hello_ack` 确认。未声明能力的旧扩展不会收到准备或聊天任务；聊天请求返回 `503 extension_upgrade_required`，提示重载扩展并刷新受管 Gemini 页。
- **按请求准备标签页**：`gw:prepare_chat` 请求已匹配的精确会话 URL，未命中时省略 URL。扩展为每个请求从标签页池中选择或新建一个独立窗口标签页（窗口内严格只有一个活动标签页），确认目标文档；找不到目标或短时导航不能确认时，准备空白 `/app` 并以该 URL 回复 `ext:chat_ready`。网关据此选择全量或后缀，并只发一次带同一确认 URL 的 `gw:chat_request`。扩展派发前核对已绑定的标签页和文档，内容脚本在点击前再核对 URL。任务发出后如果确认失效，则终止请求，不换页重发。
- **执行进度**：扩展可在收到 `gw:chat_request` 后发送 `ext:chat_progress`，报告当前页面阶段、`document.visibilityState` 和 `document.hasFocus()`。阶段取值为 `page_ready`、`editor`、`model`、`effort`、`attachments`、`input`、`send_button`、`click`、`confirm_submit`、`wait_response` 或 `receiving`，可跳过不适用的阶段。网关只接受当前连接中已派发、未结束的对应请求，忽略未知阶段和无效状态。进度仅供诊断，不延长超时、不转发给 API 客户端，也不影响旧扩展。
- **网络诊断**：`ext:network_stats` 在请求派发后上报累计快照，网关按连接和请求 ID 匹配，以最近一次有效快照替换旧值。统计不延长超时，不转发给客户端，也不改变取消和回复处理。
  - 请求与解析计数为 `requests`（本次执行期间观察到的不同 processSession 请求总数，包含提交前的请求）、`fetch_requests`、`xhr_requests`、`chunks`、`bytes`、`tokens`、`too_long`、`bad_base64`、`no_leaf`、`bad_utf8`、`empty_text`、`filtered_control`、`matched`。
  - 采集和输出计数为 `early`、`accepted`、`snapshots`、`dropped_snapshots`、`rejected_texts`、`texts`、`deltas` 和 `output_bytes`。已有点击时间时，`early` 统计请求开始时间早于点击超过 30 毫秒的次数，恰好提前 30 毫秒仍在容差内。尚无点击时间时，已观察到的请求均计入 `early`。`snapshots` 是通过候选流判定的快照数，包含 `rejected_texts`，其中有效文本计入 `texts`。提交前或非候选流的快照计入 `dropped_snapshots`。另有布尔值 `saw_stop`、可选数字 `selected_id` 和 `first_text_ms`（从点击到首段文本的毫秒数）。
  - 保留原有 30 毫秒容差。对早于容差窗口的 GET，扩展按以下两种本地证据补收候选流，不依赖诊断上报。原始偏移和 `early` 计数保留，因此同一请求可能同时计入 `early` 和 `accepted`。
    - **同页时序**：`xhr_send` 或 `fetch` 与 `before_click` 的 `origin` 必须相同，请求的 `seq` 必须更大、`now` 不得更早，且其 `origin + now` 必须与该请求的 `startedAt` 完全一致。仅凭这类时序补收不确认提交，也不选定回复流。
    - **同通道配对**：提前建立的 GET 仍处于活跃状态，且与点击后的正文 POST 匹配时，补收该流并确认提交，候选范围限定到该通道。最终仍依有效正文选流。
  - `rewrites` 记录累计改写次数。`last_rewrite_start` 和 `last_rewrite_length` 为可选非负整数，分别表示最近一次改写在上一份快照中的起点与被替换长度，按 UTF-16 代码单元计算。`emitted_rewrite` 表示是否改写了已发出的前缀。不记录正文片段。
  - `offsets_ms` 记录前五个请求开始时间相对于扩展点击标记的跨环境偏移，四舍五入到毫秒。容差判断使用原始值。数组 `ends` 最多记录五项，每项包括数字 `id`、`bytes`、`matched`、可选状态码 `status`、传输方式 `transport`（`fetch` 或 `xhr`）、结束原因 `reason`（`load`、`abort`、`error`、`timeout`）和可选跳过原因 `skip`（`urlMismatch` 或 `nonTextResponseType`）。不保留自定义字段、请求地址、正文或异常文本。
- **发送时序**：`ext:timing` 仅用于诊断。每次请求按网页主环境（MAIN）的事件序号 `seq` 升序排列，最多记录 128 个事件。事件顺序按采样时刻判断，不能用消息到达网关的顺序代替。
  - `timing` 包含 `seq`、`kind`、`main`，可选 `streamId`、`transport`（`xhr` 或 `fetch`）、`matched`、`isolated`、`received`。事件类型为 `input_start`、`input_end`、`button_ready`、`before_click`、`click`、`after_click`、`xhr_open`、`xhr_send`、`fetch`、`post_init`、`post_prompt`、`post_close`、`post_unknown`、`first_chunk`、`first_text`、`ack`、`done`、`end`。
  - 匹配成功时，在后到的 `post_prompt` 或 `xhr_send` / `fetch` 事件上标注 `matched: true` 和对应的 GET `streamId`。普通 POST 阶段无需 `streamId`。`ack`、`done` 必须携带所属 GET 的 `streamId`。
  - `main` 为网页采样，`isolated` 为扩展隔离环境（ISOLATED）发起同步标记时的采样，`received` 为扩展异步收到请求通知时的采样。每份采样的 `origin`、`now`、`wall` 分别取自 `performance.timeOrigin`、`performance.now()` 和 `Date.now()`。跨环境比较使用 `origin + now`，单位为毫秒。
- **终态唯一性**：`ext:chat_ready`、`ext:chat_progress`、`ext:network_stats`、`ext:timing` 和 `ext:capture` 均为非终态。准备失败可以直接返回 `ext:stream_error` 或 `ext:request_cancelled`；流式增量最终以 `ext:stream_done`、`ext:stream_error` 或 `ext:request_cancelled` 之一收尾。续聊成功必须报告与准备时相同的精确 URL。
- **网页额度**：扩展只观察可见的输入卡片额度条，以 `quota: { reached: boolean, resetAt?: number }` 上报，不传页面文案。`resetAt` 是可确认的本地重置时刻（Unix 毫秒）。正常回复仍按原终态成功完成并保存检查点；观察到额满时可在终态同帧携带 `quota`，网关先记录后结束本轮，不取消在途回复。切离页面、普通加载、断连或重置时刻已过均不解封；仅在受管浏览器中的可用输入区确认额度条消失并上报 `access: "ready"` 和 `quota.reached: false` 时恢复。`gw:prepare_chat` 到达时，后台在导航或刷新前向当前内容脚本实时查询一次额度；目标页已是当前页时不刷新，导航后在确认页面就绪后再等约 2 秒复查一次（上一轮结束 5 秒内的请求同样复查）；查到额满就直接返回 `429 rate_limit_exceeded`，不进入派发。

| 方向 / 消息 `type` | 载荷字段定义（`?` 表示可选省略） |
| :--- | :--- |
| **E→G `ext:hello`** | `protocol: 1`, `env: "prod" \| "dev"`, `instanceId: string`, `pairingKey: string`, `capabilities: string[]`（`singleTabText`, `resumeConversations`） |
| **G→E `gw:hello_ack`** | `connectionId: string`, `capabilities: string[]`（确认支持的能力）, `limits: { maxConcurrency, maxQueued, minWarmTabs, maxWarmTabs, idleTabTimeoutMs, maxChatBytes, maxReplyBytes, queueTimeoutMs, runTimeoutMs }` |
| **G→E `gw:get_status`** | 无额外字段（主动查询当前标签页状态） |
| **E→G `ext:status`** | `access: "unknown" \| "ready" \| "login_required" \| "restricted"`, `quota?: { reached: boolean, resetAt?: number }`, `availableModels?: string[]`, `tabs: { id: number, state: "opening" \| "idle" \| "leased", conversationUrl?: string }[]` |
| **G→E `gw:ping` / E→G `ext:pong`** | `nonce: number` |
| **G→E `gw:prepare_chat`** | `requestId: string`, `conversationUrl?: string`（可省略或为已匹配的精确会话 URL） |
| **E→G `ext:chat_ready`** | `requestId: string`, `conversationUrl: string`（确认的精确会话 URL 或 `https://gemini.google.com/app`） |
| **G→E `gw:chat_request`** | `requestId: string`, `model: string`, `reasoningEffort: string`, `stream: boolean`（为 false 时也必须传递）, `captureFailures?: boolean`, `prompt: string`, `attachments?: { filename, mime_type, base64 }[]`, `conversationUrl: string`（同准备确认） |
| **E→G `ext:chat_progress`** | `requestId: string`、`stage: string`（见执行进度）、`visibility: "visible" \| "hidden"`、`focused: boolean` |
| **E→G `ext:capture`** | `requestId: string`、`streamId: number`、`transport: "xhr" \| "fetch"`、`kind: "raw" \| "text" \| "truncated"`、`data: string`（见 7.4） |
| **E→G `ext:timing`** | `requestId: string`、`timing: object`（见发送时序） |
| **E→G `ext:network_stats`** | `requestId: string`、`network: object`（见网络诊断） |
| **G→E `gw:abort_request`** | `requestId: string`（取消准备或执行） |
| **E→G `ext:stream_delta`** | `requestId: string`, `channel: "text"`, `delta: string` |
| **E→G `ext:stream_done`** | `requestId: string`, `source: "network"`, `conversationUrl?: string`（无有效 URL 的新会话可省略）, `quota?`（同 `ext:status`，终态仅上报额满） |
| **E→G `ext:stream_error`** | `requestId: string`, `code: string`, `message: string`, `httpStatus?: number`, `retryAfterSec?: number`, `quota?`（同上） |
| **E→G `ext:request_cancelled`** | `requestId: string`、`quota?`、`recycle?: "closed" \| "failed"`（仅在尝试回收标签页时上报） |

### 6.2 扩展内部三层通信（SW ↔ Content ↔ MAIN）

- **SW ↔ Content Script**：使用长连接顶层 Port（`chrome.runtime.connect({ name: "gemini-tab2api-tab" })`），通过 `port.sender.{tab.id, frameId, documentId, url}` 识别顶层文档。`tab:ready` 上报当前 URL 及 `resumeConversations: true`；`run_chat` 针对准备时绑定的文档并携带确认 URL，`abort_chat` 和 `tab:event` 沿用同一 `requestId`。
- **MAIN Hook ↔ Content Script**：使用 `window.postMessage` 通信并严格校验 `event.source === window` 与 `event.origin === location.origin`，事件格式为 `{ source: "__GEMINI_TAB2API_NET__", id, endpoint: "process_session" | "stream_generate", transport: "fetch" | "xhr", phase: "request" | "chunk" | "snapshot" | "end", ... }`。

### 6.3 并发队列、背压与取消收敛

- **并发入口与背压**：网关按 `max_concurrency`（默认 `6`）并发派发，最多排队 `max_queued`（默认 `6`）个请求；队列满或等待超时返回 `429 bridge_busy`。同一 `conversation_url` 的并发命中由网关内存互斥锁处理，后到请求自动新开空白对话标签页分叉，不返回 `409`。
- **额满停发**：网关在入队、唤醒、准备和派发前检查已知额度，额满时返回 `429 rate_limit_exceeded`，不试发请求；扩展在导航、上传和实际点击前也检查。`Retry-After` 优先使用可信未来重置时刻的剩余秒数（向上取整），未知或已过时时用 `60` 秒作为重试提示，不视为恢复。
- **取消收敛**：扩展每次准备导航最多等待约 `15 s`，网关等待准备确认最多 `20 s`（不含 WS 写入）。取消或准备超时后，网关用同一 `requestId` 发送 `gw:abort_request`。扩展按该请求的租约取消准备或向对应页面发送 `abort_chat`。已经提交的请求在 `5 s` 内尝试停止生成，无法确认停止时只回收该请求的标签页。只有 `ext:request_cancelled` 表示取消确认，`recycle` 的 `closed` 和 `failed` 分别表示关闭标签页成功和失败。省略时不推断回收结果。
- **取消隔离**：客户端断开后，网关丢弃该请求的后续增量，写入取消帧最多等待 `5 s`，写入成功后另等 `7 s`。收到终态、扩展实际断线或确认超时后，释放对应的会话 URL 锁和并发名额并唤醒排队请求。单次确认超时不会断开共享扩展连接。正常终态与取消发生竞争时不误报为取消成功，释放后忽略该请求的迟到消息。
- **账号受限**：当前扩展上报 `access: "restricted"` 后，网关拒绝新对话，唤醒并清空排队请求，结束尚未完成的在途请求。统一返回 `gemini_account_restricted`（403），已开始推流时通过 SSE 错误帧通知客户端。扩展负责停止对应页面上的实际任务。网关保留 WebSocket 连接，等待页面状态更新后被动恢复，不发送探测对话，也不自动重放原请求。普通额度耗尽只阻止新的派发，不取消其他进行中的任务。

### 6.4 受管浏览器窗口状态机与无缝后台切换

托管浏览器的窗口可见性由 `internal/browser` 统一维护，**`hidden` 与 `visible` 状态之间的切换必须基于同一浏览器进程的操作系统窗口句柄（显示或移出屏幕/隐藏）完成，严禁重启浏览器进程**，以防止中断在途请求或丢失预热标签页状态。

```text
启动浏览器 → login_visible → hidden ↔ visible
浏览器进程退出 → browser_restarting → 重新启动浏览器
启动失败 → browser_start_failed → 退避后重试
退出程序 → stopped
```

- **进程恢复**。用户关闭受管浏览器导致进程退出，或浏览器异常退出时，网关保留原监听地址并等待扩展重新连接。应用进入 `browser_restarting` 并自动重启浏览器，原连接中断的请求不会重发。若启动失败，面板显示 `browser_start_failed`。短时间内连续失败会逐步延长下一次尝试前的等待时间，日志中的 `retry_after_ms` 以毫秒计。退出程序时停止重试和网关，不再启动浏览器。
- **`login_visible`（引导登录态）**：用户首次启动或触发重新登录时，以正常可见窗口启动并打开 `https://gemini.google.com/app`。此阶段 WXT 扩展检测到页面从 `accounts.google.com` 跳回且输入框就绪（`access: "ready"`）时，必须**立即主动推送**一次 `ext:status` 消息（不等待定时轮询）。Go 网关收到 `access: "ready"` 且当前处于 `login_visible` 时，自动调用系统窗口隐藏 API 将浏览器转入 `hidden` 状态。
- **`hidden`（默认后台运行态）**：浏览器窗口处于隐藏/屏外非焦点状态（保持渲染活跃，不使用 `--headless` 参数），在后台静默接收 API 请求与维持标签页池。Go 在检测到 `access: "ready"` 后启动 Windows 离屏窗口助手：把主窗口移出屏幕，并把扩展为并发请求新建的所有工作窗口自动移出屏幕、不占任务栏且不抢焦点。
- **`visible`（前台围观态）**：用户主动切换至前台观看后台执行过程时，将当前受管窗口拉回屏幕中央并置顶，实时展示自动切换档位与发送流式回复的完整过程；用户确认后可随时切换回 `hidden` 继续后台运行。

## 7. OpenAI 兼容 HTTP API 契约

### 7.1 端点列表与支持模型

- **`GET /v1/models`**：支持动态账号能力缓存与静态兜底。若浏览器已完成登录探测且上报了 `availableModels`，则返回当前账号实际可用的模型列表；未启动时返回内置静态桥接模型列表（`gemini-4-hydrogen`、`gemini-4-neon`、`gemini-auto`）。`gemini-auto` 对应网页版 Auto 模式，不操作思考档位子菜单，请求中的 `reasoning_effort` 对该模型被忽略。
- **`POST /v1/chat/completions`**：
  - **支持参数**：`messages`（`system` / `developer` / `user` / `assistant` / `tool`）、`model`、`reasoning_effort`（`none` / `minimal` / `low` / `medium` / `high` / `xhigh`，其中 `none`/`minimal` 映射至最低可用思考档位）、`stream`、`stream_options.include_usage`、`tools`、`tool_choice`、`parallel_tool_calls`、`prompt_cache_key`。
  - **兼容忽略参数**：`max_tokens`、`max_completion_tokens`、`stop`、`temperature`、`top_p`、`presence_penalty`、`frequency_penalty`、`seed`、`user`（解析通过但不中断请求，避免主流 Agent SDK 因默认携带长度或停止词参数而报错）。
  - **显式拒绝参数**：`n > 1`、非文本 `response_format`、`logprobs` 或旧版 `functions`（返回 HTTP `400 unsupported_parameter`）。

### 7.2 响应序列化与错误码规范

- **延迟提交响应头**：网关在收到首个可交付的思考增量（`delta.reasoning_content`）或正文增量（`delta.content`）（非流式则为到达完整终态）前不提交 HTTP `200` 响应头，从而确保早期发生的登录失效、限流或参数错误能返回准确的 HTTP 状态码，同时避免高思考档位首包超时。
- **流式输出（SSE）与 Token 估算**：发送 `Content-Type: text/event-stream; charset=utf-8`，首帧发出 `delta: {"role": "assistant"}`，随后流式输出 `delta.reasoning_content` 或 `delta.content`；若包含工具调用，在完整校验后于尾部一次性发出 `delta.tool_calls`，终止块设置 `finish_reason: "stop"` 或 `"tool_calls"`，按需输出基于字符长度估算的 `usage` 块后以 `data: [DONE]\n\n` 结束。若在 `200` 响应头已发出后发生异常，则发送标准 `{"error": ...}` 数据帧后立即 `[DONE]` 结束流。

| HTTP 状态码 | 错误 `type` | 标准 `code` 与触发场景 |
| :--- | :--- | :--- |
| **400** | `invalid_request_error` | `invalid_json`、`invalid_messages`、`unsupported_model`、`unsupported_reasoning_effort`、`unsupported_parameter`、`invalid_tools`、`invalid_attachment` |
| **401** | `authentication_error` | `invalid_api_key`（本地 Bearer 校验失败，附 `WWW-Authenticate: Bearer`）；`gemini_login_required`（受管浏览器未登录 Google 账号） |
| **403** | `invalid_request_error` | `gemini_account_restricted`（Google 账号受限）、`gemini_access_denied`、`gemini_temporarily_blocked` |
| **409** | `invalid_request_error` | `gemini_conversation_busy`（显式单会话锁占用中） |
| **413** | `invalid_request_error` | `request_too_large`、`attachments_too_large` |
| **429** | `rate_limit_error` | `bridge_busy`（本地并发/队列已满）；`rate_limit_exceeded`（Gemini 上游限流，或检测到网页输入卡片额度已满而未提交，附 `Retry-After`） |
| **502** | `server_error` | `invalid_tool_call`、`tool_call_required`、`gemini_rpc_error`、`gemini_network_ambiguous`、`gemini_network_reply_inconsistent` |
| **503** | `server_error` | `extension_unavailable`、`extension_disconnected`、`gemini_tab_unavailable`、`gemini_ui_unavailable`、`gemini_submit_unconfirmed`、`gemini_attachment_upload_failed` |
| **504** | `server_error` | `bridge_queue_timeout`、`gemini_reply_timeout`、`gemini_reply_unavailable` |

### 7.3 本地诊断日志

- 每个环境使用独立的 `GeminiTab2API/<模式>/logs/` 目录。`gateway.jsonl` 按 JSON Lines 格式写入，每行一个事件，最多写入 5 MiB，轮转后保留 `gateway.1.jsonl` 和 `gateway.2.jsonl` 两份备份。旧的纯文本日志保持原样，不参与写入或读取。无法创建或写入文件时，服务仍继续运行，当前进程可查询内存记录。
- 控制面板调用 `RecentLogs()` 获取包含上次运行在内的最近 500 条记录，按写入时间从旧到新排列。每条记录包含 RFC 3339 格式的 `time`（最高纳秒精度）、级别 `level`（`INFO`、`WARN`、`ERROR`）、事件名 `event`、中文摘要 `message` 和技术详情 `details`。详情使用蛇形命名字段，网络诊断放在 `network` 对象中。`OpenLogDir()` 仅打开当前环境的日志目录，不接收路径。
- 记录 `app.*` 与 `gateway.*` 事件，包括启动、安装 Chromium、网关运行和退出。启动失败只记录失败阶段，不保存原始错误文本或 HTTP 服务内部异常。`gateway.started` 记录实际监听端口。`gateway.chat_received` 记录通过校验的内置模型名，扩展提供的其他模型统一记为 `extension_model`。额度耗尽和恢复只在状态变化时记录。
- 用网关生成的 `request_id` 关联排队、扩展任务和 `gateway.chat_end`；客户端自动重试会有新的 ID。终态记录路由结果、阶段、耗时和 `outcome`。错误写出前记录 `error_code`；`status` 表示逻辑 API 状态，`sse_started=true` 时 HTTP 状态可能已是 200，不能据此判定成功。`checkpoint` 区分 `not_attempted`（未进入保存或无回调）、`saved`、`skipped_no_url`（缺少精确 URL）和 `failed`。
- `RecentLogs()` 在 `gateway.chat_dispatched` 的详情中显示进行中的页面进度，不为每个阶段写入新行。`gateway.chat_end` 保留最后上报的 `last_stage`、`visibility` 和 `focused`。`first_progress_ms` 是从开始派发到收到第一帧进度的时间。`stage_<阶段>_ms` 从网关收到对应进度帧开始计时，到下个阶段或请求结束为止，同一阶段多次出现则累计。耗时包含消息传输及调度影响，最后上报的阶段不一定是失败原因。若未收到有效进度帧，这些字段省略。
- 已派发请求的 `details.network` 随运行进度更新，请求结束或取消时随 `gateway.chat_end` 保留最后快照，不单独写日志行。网关独立统计收到的非空文本增量数 `gateway_deltas` 和 UTF-8 字节数 `gateway_bytes`，可与扩展的 `deltas` 和 `output_bytes` 对照。未收到有效网络快照时只显示两项网关计数。
- `details.timing` 是发送时序摘要。依次优先展示已选流、首个通道匹配的流、首个有正文的流、首个发起的 GET。缺失字段省略，`truncated` 表示时序记录被截断。
  - `stream_id` 是观测流 ID。`before_click_seq`、`click_seq`、`after_click_seq`、`request_seq` 分别为 MAIN 中点击前标记、点击事件、点击后标记及请求的序号。`main_offset_ms` 为 MAIN 内请求与点击前标记的 `now` 之差。`first_chunk_ms` 和 `first_text_ms` 分别从该流请求开始算到首个响应块和首次解码正文。
  - `post_init_seq`、`post_prompt_seq`、`post_close_seq`、`post_unknown_seq` 分别表示本轮首次观察到的各类 POST 序号。其中正文 POST 优先取明确标注与观测流匹配的事件。`channel_matched` 表示是否观察到当前流与正文 POST 匹配。`ack_seq` 和 `done_seq` 只记录当前流首次出现对应帧的序号，已观察到 Done 不代表最终一定成功。
  - `clock_gap_ms` 是点击前标记的 MAIN 时间减去 ISOLATED 发起时间，包含同步调用开销。`delivery_ms` 是 ISOLATED 收到请求通知的时间减去 MAIN 请求时间，包含跨环境时差及消息传递耗时。
  - 若 `offsets_ms` 出现负值，先核对是否为同一条流，再比较 MAIN 序号和 `main_offset_ms`。若 `request_seq` 小于 `before_click_seq`，说明点击前已观察到 GET。再检查是否有点击后的正文 POST 及同通道匹配证据。跨环境偏移为负不能单独证明时钟异常。
- 网页已有回复而客户端未收到时，先确认是否存在扩展快照，再按以下顺序查看同一请求的详情。
  1. 若 `requests` 为零，检查页面网络监听是否生效。若有请求但 `accepted` 为零，对照 `early`、`offsets_ms` 和 MAIN 事件序号检查点击时序及正文 POST 匹配。
  2. 查看 `ends` 的状态码、结束和跳过原因。有字节但 `matched` 为零时，结合 `tokens` 及各项解码失败计数，排查流格式或正文路径变化。
  3. 有匹配但 `snapshots` 为零时，对照 `selected_id` 和 `dropped_snapshots` 检查流归属。若有快照但 `texts` 为零，查看 `rejected_texts`。
  4. 若存在有效文本，对照扩展输出与网关接收的增量数和字节数。若一致，再检查网关终态、`sse_started` 和客户端读取。取消或中断时最后一次快照可能早于最后一个增量，单次差异不能直接证明丢包。
- 扩展事件只记录握手结果、访问状态变化、断开和取消收敛等，不记每次心跳或流式增量。扩展错误只记录受控错误码，已知码与固定消息完全匹配时附上固定诊断标签；网关工具解析错误保留固定理由。不写入请求或回复正文、凭据、工具参数、附件信息明文或完整会话 URL；`request_log` 仍为后续设计。

### 7.4 异常响应留存

启用后，网关在新派发的任务中设置 `captureFailures: true`。扩展通过本地 WebSocket 上报这次执行中观察到的各条 `processSession` 流，包括提前发起和未被选中的流。网关只在内存中暂存这些数据。关闭留存会丢弃在途缓存，重新开启仅影响之后派发的请求。

- **保存条件**：已派发请求出现发送异常、回复抓取或传输失败、超时、工具调用解析失败或改写已输出正文时，保存可用数据。成功完成、限流、登录失效和账号受限均不保存。
- **客户端主动取消**：两个环境均遵循同一规则。仅当已开启留存、已确认提交、留存缓存中有 `raw` 原始响应数据、且所有流始终未解码出任何正文（`matched = 0`）时，才保存取消前的样本。即便解码出的快照全部因关联失败而被丢弃，主动取消时也不保存。若请求自行超时，则按异常规则处理。日志仍将本轮标记为 `cancelled`，已保存的样本可通过 `capture_dir` 定位。
- **文件内容**：每个异常样本在当前环境的 `GeminiTab2API/<模式>/captures/` 下使用独立子目录。`metadata.json` 保存诊断信息，其顶层 `timing_events` 按 MAIN 序号记录已采集的时序事件。`stream-N.raw` 对应响应体文本的连续增量，`stream-N.txt` 对应该流最后一次有效解码的完整正文快照。扩展在终态前发送最终文本，若连接提前中断，可能只有部分响应或元数据。
- **传输与内存**：`raw` 和 `text` 各自按序分片，每片最多 65,536 个 UTF-16 代码单元，不拆分代理对。`truncated` 标记截断。每个请求最多接收 16 条流，原始响应合计最多 32 MiB，解码文本合计最多 8 MiB。网关的留存缓冲总上限为 128 MiB。
- **排查**：展开运行日志中的 `gateway.chat_end`，查看 `capture_dir`、`capture_truncated` 或 `capture_error`。在设置页点击「打开留存目录」后，按子目录名找到样本。日志不包含响应原文。
- **隐私**：样本以明文保存在本机，响应体可能包含对话、代码和敏感内容，不额外记录请求正文、密钥、Cookie、请求头或 URL。请妥善保管，排查结束后手动清理。关闭开关或清除浏览器 Profile 都不会删除已保存的样本。
