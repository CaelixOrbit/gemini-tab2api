# Gemini Tab2API

MVP 使用受管 Chromium 标签页，把 Gemini 的文本回复转成仅在本机监听的 OpenAI 兼容 API。它不读取 Google 登录凭据，也不复用日常浏览器的资料目录。

## 构建和启动

在仓库根目录执行：

```powershell
npm ci --prefix extension
npm run build --prefix extension
go build ./...
go run . --dev
```

Go 构建前必须先生成扩展产物。Windows 上若 `go build ./...` 因保留的 `build/ios` 脚手架报缺少 `main`，用 `go build -o bin/gemini-tab2api.exe .` 构建 MVP 本体即可，`go run . --dev` 不受影响。

`--dev` 使用独立配置及受管浏览器资料，默认监听 `127.0.0.1:28765`；不加 `--dev` 默认监听 `127.0.0.1:18765`。启动时会显示实际地址、配置路径和运行时解包目录。浏览器默认优先 Chrome，未找到才用 Edge；可在 `config.json` 用 `browser` 或 `browser_path` 显式指定。

Chrome 正式版自 137 起不再支持通过 `--load-extension` 自动载入；其它版本或品牌也可能不支持。若未自动载入，请在**受管浏览器**的扩展管理页（Chrome 为 `chrome://extensions/`）开启开发者模式，用官方的「加载已解压的扩展程序」选择程序打印的运行时解包目录。不要选择 `extension/.output/chrome-mv3`，它不含本次启动生成的 `bridge-bootstrap.json`。终端出现 `Gemini extension paired.` 后，回到受管窗口的 Gemini 标签，刷新并登录，再保持该标签为活动标签。关闭受管浏览器或按 Ctrl+C 可退出。

## 请求示例（Windows PowerShell）

在另一终端运行。以下使用 Windows `--dev` 默认配置路径；若入口显示不同路径，以入口为准。不需要打印或复制密钥。

```powershell
$config = Get-Content -Raw "$env:LOCALAPPDATA\GeminiTab2API\dev\config.json" | ConvertFrom-Json
$base = "http://127.0.0.1:$($config.port)"
$auth = "Authorization: Bearer $($config.api_key)"

curl.exe -H $auth "$base/v1/models"

'{"model":"gemini-4-neon","messages":[{"role":"user","content":"Say hello."}],"stream":true}' |
  curl.exe -N -H $auth -H 'Content-Type: application/json' --data-binary '@-' "$base/v1/chat/completions"
```
