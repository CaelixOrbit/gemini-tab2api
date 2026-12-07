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

`--dev` 使用独立配置及受管浏览器资料，默认监听 `127.0.0.1:28765`；不加 `--dev` 默认监听 `127.0.0.1:18765`。`--browser auto` 优先 Edge，未找到时选 Chrome；`--browser edge` 或 `--browser chrome` 指定浏览器。不传该参数时使用 `config.json` 的 `browser`，也可用 `browser_path` 指定对应的可执行文件。

- **Edge** 自动加载扩展；15 秒内未连接网关则报错退出。
- **Chrome** 纯净启动，3 秒内未连接时会复制解包目录并提示首次手动加载。请在受管 Chrome 打开 `chrome://extensions`，开启【开发者模式】，点击【加载已解压的扩展程序】，粘贴路径（若复制失败则使用终端显示的路径），再刷新 Gemini 标签页。后续启动由同一 Profile 自动加载。

程序每次启动都就地同步内嵌扩展，不重建解包目录。两种浏览器都不带调试或自动化参数，以免触发 Gemini 的 BotGuard。扩展连接后终端显示网关地址、配置路径和解包目录。

## 跨平台构建与发布

先按上面的 npm 命令构建扩展，再从仓库根目录指定目标平台，例如 `CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build .`。

推送 `v*` 标签会触发 GitHub Actions，为 Windows、macOS 和 Linux 分别发布 `amd64`、`arm64` 二进制，共 6 个内嵌扩展的文件和 `checksums.txt`。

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
