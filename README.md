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

单个 EXE 内嵌扩展。它先在当前环境解包并写入私有 `bridge-bootstrap.json`，再用私有 DevTools 管道把扩展自动装入隔离 Profile，确认扩展 ID 后打开 Gemini。不需要手动装扩展。该管道与业务 WebSocket 分离，不监听调试 TCP 端口；如果浏览器不允许启动握手，程序报错退出。

请在受管 Gemini 标签手动登录 Google 并保持该标签为活动标签。`Gemini extension paired.` 表示扩展已与本机网关配对，并不表示 Google 已登录。关闭受管浏览器或按 Ctrl+C 可退出。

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
