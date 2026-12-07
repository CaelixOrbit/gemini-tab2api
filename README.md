# Gemini Tab2API

将已登录的网页版 Gemini 包装为本机 OpenAI 兼容 API（`127.0.0.1`），供本地编程 Agent 调用。

> 仅供个人学习与本机自用，非 Google 官方 API，请勿把网关暴露到公网。

## 快速体验

1. 前往 [Releases](https://github.com/CaelixOrbit/gemini-tab2api/releases) 下载对应平台可执行文件并运行（默认优先自动拉起 Edge 加载扩展；Chrome 首次需按终端提示手动加载一次解包目录）。
2. 在弹出的受管浏览器窗口中登录 Google 账号。
3. 查看终端输出的本地端口与 `config.json` 中的 `api_key`，填入支持 OpenAI Chat Completions 的客户端即可使用（默认地址 `http://127.0.0.1:18765/v1`）。

