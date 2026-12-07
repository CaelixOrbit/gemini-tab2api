# Gemini Tab2API

MVP 使用受管 Chromium 标签页，把 Gemini 的文本回复转成仅在本机监听的 OpenAI 兼容 API。它不读取 Google 登录凭据，也不复用日常浏览器的资料目录。

## Windows 构建和启动

在仓库根目录执行：

```powershell
npm ci --prefix extension
npm run build --prefix extension
go build -o bin/gemini-tab2api.exe .
.\bin\gemini-tab2api.exe --dev
```

`--dev` 使用独立配置及受管浏览器资料，默认监听 `127.0.0.1:28765`；不加 `--dev` 默认监听 `127.0.0.1:18765`。启动时会显示实际地址、配置路径和运行时解包目录。浏览器默认优先 Chrome，未找到才用 Edge；可在 `config.json` 用 `browser` 或 `browser_path` 显式指定。

单个 EXE 内嵌扩展，并在启动时解包到当前环境、写入私有 `bridge-bootstrap.json`。Windows 首次启动或指定 `--login` 时，先用隔离 Profile 打开不启用调试的登录窗口。手动登录 Google 并看到 Gemini 聊天界面后关闭该窗口；浏览器正常退出后，程序写入空的 `profile_ready`，再用同一 Profile 自动重启并装入扩展。已有标记时跳过登录；需要重新登录时，退出程序后加 `--login` 重启。

第二阶段从 `DevToolsActivePort` 取得回环调试地址，核对扩展 ID 并打开 Gemini 标签后立即断开调试 WebSocket。调试 TCP 监听由浏览器持有，随浏览器退出回收，与业务 WebSocket 分离。`Gemini extension paired.` 只表示扩展已与网关配对。保持受管 Gemini 标签为活动标签；关闭浏览器或按 Ctrl+C 可退出。

## 请求示例（Windows PowerShell）

在另一终端运行。以下使用 Windows `--dev` 默认配置路径；若入口显示不同路径，以入口为准。不需要打印或复制密钥。

```powershell
$config = Get-Content -Raw "$env:LOCALAPPDATA\GeminiTab2API\dev\config.json" | ConvertFrom-Json
$base = "http://127.0.0.1:$($config.port)"
$auth = "Authorization: Bearer $($config.api_key)"

curl.exe -H $auth "$base/v1/models"

'{"model":"gemini-4-neon","messages":[{"role":"user","content":"Say hello."}],"stream":false}' |
  curl.exe -H $auth -H 'Content-Type: application/json' --data-binary '@-' "$base/v1/chat/completions"

'{"model":"gemini-4-neon","messages":[{"role":"user","content":"Say hello."}],"stream":true}' |
  curl.exe -N -H $auth -H 'Content-Type: application/json' --data-binary '@-' "$base/v1/chat/completions"
```
