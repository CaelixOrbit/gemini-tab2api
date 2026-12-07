# Gemini 网页端底层技术参考

本文仅记录从参考源码核对的 Gemini 网页端与 Chromium 底层细节。架构与通信契约一律以 [`docs/protocol.md`](protocol.md) 为准。

## 1. 网络流拦截与解析

### 1.1 MAIN 旁读：匹配、增量读取、错误边界

依据 `packages/extension/src/page-hook.ts`、`tab-protocol.ts`。MAIN 在 `document_start` 包装 `window.fetch` 和 `XMLHttpRequest.prototype.open` / `send`。URL 用 `new URL(input instanceof Request ? input.url : input, location.href)` 解析，失败不跟踪。

| 路径 | 源码匹配条件 |
| --- | --- |
| `processSession` | `url.origin + url.pathname === "https://geminiweb-pa.clients6.google.com/v1/processSession"`，忽略查询和片段，路径大小写及末尾 `/` 不放宽。仅 `GET`（方法转大写比较）：优先 XHR `open` 的参数或 Fetch `init.method`，否则用 `Request.method`，再缺省为 `GET`。输出旁读时固定用上述不带查询的 URL。 |
| `StreamGenerate` | 通用 Hook 先要求 `url.hostname === "gemini.google.com"` 且 `url.href` 匹配下方正则；其中仅 `/StreamGenerate/i.test(url.href)` 进入生成解析。检查的是**整个 `href`**，不是单独的 `pathname`，源码未额外限定 origin、端口、HTTP 方法。 |

通用 Hook 的正则为 `/StreamGenerate|BardFrontendService|batchexecute/i`。两条路径都只解析 **2xx 响应体**；参考源码未提取两者的请求体、请求帧字段或请求凭证，仅旁读页面自身的请求结果。

- **Fetch**：保存原函数，以 `Reflect.apply` 保持 `this` 和参数，返回原 Promise。旁支在 `response.ok` 后读取 `response.clone().body?.getReader()`；每次 `read()` 调用 `TextDecoder.decode(value, { stream: !done })`，包括末次解码刷新，只处理非空片段，`finally` 释放 reader 锁。非 2xx 记录状态码，通用路径另取 `statusText`；原 Promise 拒绝及旁读异常由旁支捕获，不改写原 Promise。`processSession` 将 `DOMException` 的 `AbortError` 归为 `abort`，其余异常为 `error`。
- **XHR**：先调用原 `open`，再在 `WeakMap<XMLHttpRequest, string>` 更新 URL，没匹配则删除旧值；`send` 在原调用前注册 `progress/load/error/abort/timeout`。仅当 `200 <= status < 300` 且 `responseType` 为 `""` 或 `"text"` 时读取 `responseText.slice(offset)`，以新字符串长度推进偏移；`load` 先补读一次，再按状态码结束。终止时移除监听；原 `send` 同步抛错时清理、记录并重抛。
- **边界**：`processSession` 的最终 `Response.url`/`xhr.responseURL` 若非空须再次通过同一 origin + pathname 检查。Fetch 不匹配报错；XHR 只跳过正文读取，`load` 仍独立按状态码判定。其非零非 2xx 状态以 `load` 附状态码标记，与传输 `error/abort/timeout` 区分；通用路径仅对匹配 `/StreamGenerate/i` 的 429 尝试读取 `Retry-After`。旧 Hook 用 `window.postMessage` 发布，`processSession` 的目标为 `location.origin`，通用路径为 `"*"`；两者接收侧均检查 `event.source === window`，前者另检查同源、固定 URL、正安全整数序号及传输类型。旧通用路径的宽松目标不是迁移契约。

### 1.2 `processSession`：双引号字符串 → Base64 → Protobuf

依据 `packages/extension/src/gemini-process-session.ts`、`gemini-reply-buffer.ts`。

1. 不解析外层 JSON。逐块扫描 `"` 的开闭，跨块保留「串内／已转义／超限」状态，`\` 转义下一个字符；未闭合串留待下一个分片。每串上限 `4 * 1024 * 1024` 个 UTF-16 单元，超限清空并跳过至闭引号。串内含 `\` 才补外侧双引号并用 `JSON.parse` 反转义；只接受 `/^[A-Za-z0-9+/_-]+={0,2}$/`，将 `-`/`_` 换成 `+`/`/` 后用 `atob`，逐字符取 `charCodeAt(0)` 为字节。反转义或解码失败即跳过。
2. 二进制消息逐级取 **field number / wire type**：`2/2 → 7/2 → 1/2 → 4/2 → 4/2 → 5/2 → 2/2 → 1/2`。每级保留全部匹配的 length-delimited 字段，按出现顺序展开。tag、长度用至多 5 字节的 uint32 varint；wire 0 跳过至多 10 字节 varint（第 10 字节若存在须 `<= 1`），wire 1/5 分别跳 8/4 字节，wire 2 跳过声明长度。tag `< 8`、不支持的 wire type、截断或越界使当前消息的字段结果作废。
3. 叶子以 `TextDecoder("utf-8", { fatal: true, ignoreBOM: true })` 解码；仅保留有 `/\S/u` 且不含 `/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]/` 的字符串，作为累计 `text` 快照。**`thinking` 的 Protobuf 路径参考源码未提取。**
4. 合并快照时忽略完全重复或「短于已发长度且是前一快照前缀」的值；改写已发前缀报错，未发尾部可改写。以相邻快照的最长公共前缀为上界，另保留最新文本末尾 64 个 UTF-16 单元。自已发位置查找 `[` 或 `<`/词边界后的 `http:`、`https:`、`www.`、`mailto:`；候选界限前无换行，或该行匹配未闭合链接形态时，回退至标记起点，再用 `Intl.Segmenter` 对齐字素簇边界。单次推进少于 16 个单元则暂扣，完成时 `flush()` 输出剩余尾部。

### 1.3 `StreamGenerate`：长度标记、嵌套 JSON、增量

依据 `packages/extension/src/gemini-stream-parser.ts`。

1. 保持跨 chunk 字符串缓冲，等待可能被切开的前缀 `)]}'`，完整匹配后剥离；随后 `trimStart()`。以 `/^(\d+)\r?\n/` 识别长度标记；令 `n` 为数字值、`k` 为数字位数、`start` 为整条标记长度。依次尝试用 `k + n`、`start + n`、`buffer.indexOf("\n", start)` 作结束下标（须 `start < end <= buffer.length`），取第一个能 `JSON.parse(buffer.slice(start, end))` 的结果并消费到 `end`。均失败则等后续 chunk。无长度标记时，只有整个缓冲可解析为数组或对象才消费；不是直接按换行拆分，也未按 UTF-8 字节计数。
2. 递归遍历非 `wrb.fr` 数组中的数组行，`frame[0] === "wrb.fr"` 时取 `frame[2]`，若为字符串再做一次 `JSON.parse`。错误来源包括外层或解包值的 `error` 对象、`frame[0] === "er"` 的错误行（`[1]` 为错误码、`[2]` 为可选消息），以及 `wrb.fr` 的非零数字错误码 `field(frame, 5, 2, 0, 1, 0)`。
3. `field` 下标均为零基：逐级读取数组 `[i]`；仅当末元素是非数组对象，且 `[i]` 为 `null`/`undefined` 或指向该末元素时，改读末元素的 `[i + 1]`（稀疏编码）；任一级不是数组则返回 `undefined`。从解包值取候选 `[4][0]`；以解包值为根，**`text`** 路径为 `[4][0][1][0]`，**`thinking`** 路径为 `[4][0][37][0][0] ?? [4][0][37][0]`，均应用 `field` 规则，只输出字符串。
4. `text` 以累计快照比较：新值包含前一值作为前缀，只输出后缀；相同或回退为前一值的较短前缀时忽略；其他改写报错。`thinking` 仅记录已发 UTF-16 长度，新值变长时 `slice(已发长度)`，相同或较短不发，不校验前缀内容。

### 1.4 会话标识的实证边界

`chat_id`、`response_id`、`choice_id` 的网络字段在两条解析路径中均**未提取**；Hook 自增序号只是本页请求旁读标识。参考代码读取形如 `https://gemini.google.com/app/<id>` 的 `location.href`：须为字符串、以 `https://gemini.google.com/app/` 开头，余串非空且不得匹配 `/[^a-z\d_-]/i`，不接受额外 `/`、查询或片段。`https://gemini.google.com/app` 是无 ID 的入口。依据 `packages/extension/src/tab-protocol.ts`、`content-bridge.ts`。

## 2. 页面 DOM 选择器与交互时序

### 2.1 输入区、发送与停止

依据 `packages/extension/src/gemini-attachments.ts`、`gemini-adapter.ts`。可见元素须有 client rect、计算样式 `visibility === "visible"`，自身及祖先无 `[hidden]`、`[inert]` 或 `[aria-hidden="true"]`；编辑器定位还要求 `isConnected`。按钮通用可用性检查自身及祖先均无 `[disabled]` 或 `[aria-disabled="true"]`。

```css
/* editor */
rich-textarea .ql-editor[contenteditable="true"], rich-textarea [contenteditable="true"], [contenteditable="true"][role="textbox"], textarea[aria-label]
/* upload */
button[aria-label="上传和工具"], button[aria-label="Upload and tools" i], button[aria-label="Upload files and tools" i]
/* send */
button.send-button, button[data-test-id="send-button"], button[aria-label="Send message" i], button[aria-label^="发送"]
/* stop */
button.stop-button, button[data-test-id="stop-button"], button[aria-label^="Stop response" i], button[aria-label^="Stop generating" i], button[aria-label^="停止"]
```

- **编辑器消歧**：唯一可见候选若不是上列 Quill 选择器，且其最近 `.text-input-field`（否则最近 `rich-textarea`）内仍有 `rich-textarea .ql-editor`，不接受。多候选时必须恰有一个可见 Quill；其余候选须与它的最近 `.text-input-field` 相同，有 `rich-textarea` 归属时也须相同，无此归属时必须有共同 `.text-input-field`。其他候选不能在不包含目标编辑器的祖先中拥有发送按钮。
- **composer**：从编辑器的父级向上找，遇到 `html, body, main, [role="main"]` 停止。候选范围须只有一个可见上传按钮、且在其中重查得到同一编辑器；优先最近的含发送选择器的候选，否则取最近候选。发送查询用该范围；未定位到 composer 才用编辑器最近的 `.text-input-field`，两者均无才用 `document`。
- **写入**：正常编辑器定位最多等 12 s。写入前及 `focus()` 后都检查原输入区和可写条件；可见停止按钮或已有草稿／残留附件则不发，不会自动清草稿或附件。`textarea.value.length > 0`、富文本有任意 `textContent`（不 trim）或含 `img, video, iframe, [contenteditable="false"]` 都算草稿。对 `textarea` 直接设 `value = prompt`；对富文本用 `Range.selectNodeContents(editor)`、`window.getSelection()` 的 `removeAllRanges()` / `addRange(range)` 后尝试 `document.execCommand("insertText", false, prompt)`，返回 `false` 才改设 `editor.textContent = prompt`。设 `value`/`textContent` 两个分支都显式派发 `new InputEvent("input", { bubbles: true, data: prompt, inputType: "insertText" })`；`execCommand` 成功时无额外合成事件。参考源码未使用 Quill/Angular 私有接口，也未为文本注入合成 `change` 或按键事件。
- **提交**：最多等 8 s，要求范围内恰一个可见发送按钮、`!button.disabled`、通过通用可用性检查且无可见停止按钮；点击前重读并核对是同一节点，仍满足上述条件。停止操作取第一个可见停止按钮 `.click()`，源码不另检查 disabled；与下节的生成检测不同，也不检查 opacity。

### 2.2 生成、登录与账号限制

- **开始／空闲**：点击发送前记 `performance.now()`；`processSession` 只采纳不早于此刻开始的请求。存在可见停止按钮且该按钮及任何祖先的计算 `opacity` 不为 `"0"`，即 `generating`；否则仅在登录条件满足时判 `idle`，其余未知。已见过 `generating` 即有开始证据；离开 `idle` 立即重置连续空闲计时。
- **完成**（`content-bridge.ts`）：对 `processSession`，提交后约每 100 ms 观察；须有有效正文快照并持续 `idle`，且曾观测停止按钮或已有成功 `load`。自连续空闲起点、最近有效快照变化、完成证据时间（曾见停止按钮取 `idle` 起点，否则取 `load`）三者的最晚值起稳定 **500 ms** 才完成。这是旧源码常量，不替代协议。`StreamGenerate` 若已解析出正文，在成功传输结束时即完成，不等 `idle`。旧整体期限为内容脚本接受本轮处理起 300 s，超时区分「已有正文但未确认完成」与「未收到正文」。
- **登录／就绪**：导航登录 URL 用原字符串 `startsWith("https://accounts.google.com/")`。Gemini 页的登录提示是可见的 `a[href*="accounts.google.com/ServiceLogin"], a[href*="accounts.google.com/signin"], [data-test-id="sign-in-button"]`；无该提示且能定位编辑器才判已登录，常规 DOM 轮询一旦看见提示即报登录错误。旧注入就绪探测在 `tab.status === "complete"` 且无 `pendingUrl` 时核对页面 `location.href` 与目标一致、`performance.timeOrigin` 为有限数值，不等于编辑器已就绪。两个脚本的注入声明见第 3 节。
- **账号受限**（`packages/extension/src/background.ts`）：`new URL(url)` 后，要求 `origin === "https://myaccount.google.com"`、`username`/`password` 均为空、`/^\/restrictions\/[^/]+(?:\/|$)/.test(pathname)`。受限页的 DOM 特征参考源码未提取。

### 2.3 模型胶囊、模型菜单与思考档位

依据 `packages/extension/src/gemini-adapter.ts`。所有标签候选（`aria-label`、`aria-labelledby` 所指元素的 `textContent` 拼接、`innerText`、`textContent`）均 NFKC、折叠空白、trim 并去空值。菜单优先在 `aria-controls` 指向的元素内查询可见项，找不到容器才用 `document`。

- **当前模式**：先取首个可见 `button[data-test-id="bard-mode-menu-button"]`；否则 `button[aria-expanded][aria-label]` 中须仅有一个标签组合匹配 `/(?:模式|模型)(?:选择器|菜单)|选择(?:模式|模型)|\b(?:mode|model) (?:selector|picker|menu)\b/i`。先从 `aria-label` 抽取当前模式（引号内或到中英文标点前），否则取首个符合模式全名的标签：

  ```text
  /(?:当前(?:模式|模型)(?:为|是)?|\bcurrent (?:mode|model)(?: is)?)\s*[:：]?\s*(?:[“"‘']([^”"’']+)[”"’']|([^,，。.!?]+))/i
  /^(?:(?:Gemini )?4 )?(Hydrogen|Neon|Carbon|Auto|自动)(?: (.+))?$/i
  ```

- **选模型**：在主菜单的 `[role="menuitemradio"]` 中按 `data-test-id` 精确匹配：`gemini-4-hydrogen` → `bard-mode-option-56fdd199312815e2`，`gemini-4-neon` → `bard-mode-option-e6fa609c3fa255c0`，须唯一。有 ID 命中但不唯一时不走名称回退；无 ID 命中则以 Hydrogen／Neon 作 `label`，用 ``new RegExp(`(?:^${label}\\b|\\b4 ${label}\\b)`, "i")`` 匹配标签，并排除任一标签匹配 `/\b(?:auto|carbon|upgrade)\b|自动|升级/i` 的项。找到但不可用不点击。已选判断：无胶囊标签时须目标项 `aria-checked="true"`；有标签时要求模型名匹配、若有 suffix 须完整匹配下列档位词，且展开菜单中的目标项不得明确 `aria-checked="false"`。suffix 只帮助认出胶囊，不证明目标档位已选中。
- **选档位**：主菜单须 `aria-expanded="true"`；在其中的 `[role="menuitem"]` 找唯一带 `aria-expanded` 且标签匹配 `/^(?:思考(?:等级|级别)|(?:thinking|reasoning) (?:levels?|effort))(?=$|[\s:：–—-])/i` 的控件。在其弹窗内扫描 `[role="menuitemradio"]`，每项标签只可命中一种档位；先要求目标匹配项唯一，再检查可用，否则报错，不降级：

  ```text
  low     /^(?:low|低)(?=$|[\s:：、–—-])/i
  medium  /^(?:medium|moderate|中(?:等|档)?)(?=$|[\s:：、–—-])/i
  high    /^(?:high|高)(?=$|[\s:：、–—-])/i
  xhigh   /^(?:x[- ]?high|extra[- ]high|very[- ]high|超高|极高)(?=$|[\s:：、–—-])/i
  ```

- **时序**：以 150 ms 轮询控件，首次等主按钮最多 12 s，其余菜单、选项、确认及关闭等待各 5 s。打开时须读到明确的 `aria-expanded`，仅 `false` 时点击，然后等 `true`。旧源码即使模型和档位已经选中也会展开确认，只省选项点击；选模型后用胶囊／选项复核，再展开档位子菜单。选档位后等同一模型下唯一目标项 `aria-checked="true"`；确认期间若自动关闭，按需对主菜单、档位子菜单各重开至多一次。未取消时尝试关掉已展开且可用的主菜单；正常流程须等其明确变为 `false` 才继续。

### 2.4 可选：文件控件的 DOM 注入

依据 `packages/extension/src/gemini-attachments.ts`。在同一 `.text-input-field` 所属 composer 下找 `simplified-input-menu .hidden-uploader > uploader`（不得多于一个）内的 `:scope > input.hidden-file-input[type="file"]`，无 uploader 才查 composer 内的 `input[type="file"]`；不要求控件可见。排除 `:disabled` 或位于 `[inert]`、`[aria-disabled="true"]` 下的控件，并检查 `accept`、`multiple`。双控件时用仅声明 `image/*` 与 `video/*` 的输入接收图片／视频，其余给含 `.txt` 的文档输入。必要时展开上传菜单等控件（100 ms 轮询、3 s 上限）。为各个空控件用 `DataTransfer.items.add(File)` 组装 `input.files = transfer.files`，再逐一校验控件及文件未变，依次派发 `new Event("input", { bubbles: true, composed: true })`、`new Event("change", { bubbles: true })`。

## 3. Windows 受管浏览器与 MV3

### 3.1 浏览器探测、启动和窗口样式

依据 `packages/gateway/src/config.ts`、`browser-manager.ts`、`packages/gateway/scripts/browser-windows.ps1`。自动探测先 Chrome 后 Edge；对每个浏览器依序查以下根目录，再查该浏览器的注册表：

- 根目录：`%ProgramW6432%` → 若无则 `%ProgramFiles%` → 若无则 `C:\Program Files`，随后 `%ProgramFiles(x86)%`（缺省 `C:\Program Files (x86)`），最后 `%LOCALAPPDATA%`（缺省 `<home>\AppData\Local`）。各根目录下分别拼 `Google\Chrome\Application\chrome.exe`、`Microsoft\Edge\Application\msedge.exe`。
- 注册表：`HKCU`、`HKLM /reg:64`、`HKLM /reg:32` 的 `Software\Microsoft\Windows\CurrentVersion\App Paths\<exe>` 默认值；接受 `REG_SZ`/`REG_EXPAND_SZ`，剥外层引号、展开 `%VAR%` 后确认路径存在。显式浏览器路径优先于探测。Chrome 与 Edge 使用各自持久化 Profile，启动参数无品牌分支。

| 模式 | 源码命令行参数及作用 |
| --- | --- |
| 通用 | `--user-data-dir=<profileDir>` 使用持久化受管用户目录、复用浏览器内登录态；`--no-first-run` 跳过首次运行流程；`--no-default-browser-check` 跳过默认浏览器检查。 |
| Windows `hidden`（旧默认） | `--no-startup-window` 不创建启动窗口，`--keep-alive-for-test` 让无初始窗口的进程保持运行；`--window-position=-32000,-32000`、`--window-size=1280,900` 设置屏外坐标和窗口尺寸。`--disable-backgrounding-occluded-windows`、`--disable-renderer-backgrounding`、`--disable-background-timer-throttling` 分别禁用遮挡窗口后台化、渲染进程后台化、后台定时器节流。此分支不附启动页 URL。 |
| Windows `visible` | `--disable-background-mode` 关闭浏览器的后台常驻模式；`--new-window --window-position=0,0 --window-size=1024,640` 打开正常窗口，末尾附 `https://gemini.google.com/app`。 |
| 显式 `headless` | `--disable-background-mode --headless=new`，仅此模式使用 headless，配置的最小预热页数大于零才附启动页 URL。 |
| 可选加载 | `loadExtensionFlag` 为真才附 `--load-extension=<extensionDistDir>`，旧默认关闭。 |

Windows 隐藏路径用真实窗口离屏，而非 headless 或最小化。对受管 PID 的顶层窗口，令 `GWL_EXSTYLE`（`-20`）变为 `(原样式 | WS_EX_TOOLWINDOW) & ~WS_EX_APPWINDOW`（两标志分别为 `0x80`、`0x40000`）。窗口仍与显示器相交时用 `SetWindowPos` 移到 `(-32000, -32000)`，带 `SWP_NOSIZE | SWP_NOZORDER | SWP_NOACTIVATE | SWP_NOOWNERZORDER`；不需移动时加 `SWP_NOMOVE`，样式变化待生效时加 `SWP_FRAMECHANGED`。窗口可见且有 Shell 时还用 `ITaskbarList.DeleteTab(HWND)` 移除任务栏项。登录用正常可见窗口；上述启动代码没有 `--enable-automation` 或远程调试参数，**参考源码未验证这些差异与 Google 风控的因果关系，也不保证不会拦截**。

### 3.2 MV3 静态注入与 WXT 等价声明

参考 `packages/extension/manifest.json`：`manifest_version: 3`，`minimum_chrome_version: "116"`，`permissions: ["tabs", "alarms", "storage", "scripting"]`，`host_permissions: ["https://gemini.google.com/*", "http://127.0.0.1/*", "http://localhost/*"]`。这是旧清单的实值，不是新项目的最小授权结论；`processSession` 的独立请求域名不在此清单里。`content_scripts` 声明如下：

| 脚本 | `matches` | `run_at` | `world` | `all_frames` |
| --- | --- | --- | --- | --- |
| `page-hook.js` | `["https://gemini.google.com/*"]` | `document_start` | `MAIN` | 未声明（默认 `false`，仅顶层） |
| `content-bridge.js` | `["https://gemini.google.com/*"]` | `document_start` | `ISOLATED` | 未声明（默认 `false`，仅顶层） |

旧 `packages/extension/build.mjs` 从两个入口打包独立 IIFE（目标 `es2022`），复制清单。WXT 的等价映射是两个独立 `defineContentScript` 入口，分别设置 `world: "MAIN"` / `"ISOLATED"`，共同设置 `matches: ["https://gemini.google.com/*"]`、`runAt: "document_start"`、`allFrames: false`；保留的授权项在 WXT 的 `manifest` 配置声明。此处只映射声明，不迁移旧构建流程。
