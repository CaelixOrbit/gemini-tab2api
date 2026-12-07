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

单个 EXE 内嵌扩展。没有 `ext_registered` 时，程序解包扩展并写入私有 `bridge-bootstrap.json`，再用临时浏览器打开 `about:blank`，通过本机 DevTools WebSocket 将扩展注册到隔离 Profile。临时浏览器退出后写入空标记；后续启动保留扩展目录，只原子替换 bootstrap。

正式浏览器用同一个 Profile，只带 `--user-data-dir`、`--no-first-run`、`--no-default-browser-check` 和 Gemini URL。调试参数只用于临时注册，不带入常驻进程，以避免触发 Gemini 的 BotGuard。可直接在正式窗口登录和对话。若 5 秒内扩展未连上，程序会清除标记，关闭浏览器并重新注册、重启一次；再次失败则报错退出。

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
