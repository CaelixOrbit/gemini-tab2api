# Gemini Tab2API

> 将 Gemini 网页端转换为本地 OpenAI 兼容 API 的跨平台桌面应用。

Gemini Tab2API 通过独立的 Chromium 浏览器和内置扩展，将 Gemini 网页端的对话能力提供给支持 OpenAI Chat Completions 协议的客户端。

只需登录 Google 账号，即可通过本地 API 使用 Gemini，无需申请 Gemini API Key。

## 功能特性

- **OpenAI 兼容** — 支持 Chat Completions 接口，接入各类 AI 客户端与编程 Agent。
- **流式响应** — 实时返回 Gemini 生成的内容。
- **工具调用** — 支持 Function Calling，让 Agent 能够调用外部工具。
- **会话复用** — 自动匹配历史会话，减少重复上下文传输。
- **并发请求** — 自动管理多个浏览器工作窗口，支持并行处理请求。
- **附件上传** — 支持通过网页端上传附件。
- **独立浏览器** — 自动安装 Chromium、加载扩展并管理浏览器生命周期，使用独立的用户数据目录。
- **桌面管理** — 提供图形化管理面板、运行日志、深浅色主题及系统托盘支持。

## 工作原理

```mermaid
flowchart LR
    A[AI 客户端] <-->|OpenAI API| B[本地网关]
    B <-->|WebSocket| C[浏览器扩展]
    C <-->|页面交互| D[Gemini 网页端]
```

本地网关接收客户端请求，通过浏览器扩展操作 Gemini 网页端，并将生成的回复转换为 OpenAI 兼容格式返回给客户端。

## 快速开始

### 1. 下载应用

前往 [Releases](https://github.com/CaelixOrbit/gemini-tab2api/releases) 下载适合你系统的版本。

| 操作系统 | x86_64 | ARM64 |
| --- | --- | --- |
| Windows | `windows-amd64.exe` | `windows-arm64.exe` |
| macOS | `darwin-amd64.zip` | `darwin-arm64.zip` |
| Linux | `linux-amd64.tar.gz` | `linux-arm64.tar.gz` |

### 2. 安装 Chromium

首次启动应用后，点击 **下载并安装 Chromium**，等待安装完成。

应用会自动启动浏览器并加载内置扩展，后续启动无需重复安装。

> Linux ARM64 使用系统 Chromium，若尚未安装，应用会尝试通过系统包管理器进行安装，需要管理员授权。Linux 需要图形桌面环境。

### 3. 登录 Gemini

在自动打开的浏览器中登录 Google 账号，等待管理面板显示 **服务就绪**。

Windows 下浏览器会在登录就绪后自动收起，需要时可通过面板右上角的 **显示浏览器** 重新打开。

### 4. 配置客户端

在应用的 **接入与设置** 页面复制 API 地址和密钥，填入客户端。

| 配置项 | 值 |
| --- | --- |
| 接口类型 | OpenAI Chat Completions |
| Base URL | `http://127.0.0.1:18765/v1` |
| API Key | 从应用面板复制 |

配置完成后即可开始使用。

## API 支持

| 接口 | 说明 |
| --- | --- |
| `GET /v1/models` | 获取可用模型列表 |
| `POST /v1/chat/completions` | 创建对话，支持流式与非流式响应 |

### 可用模型

| 模型 ID | 对应模型 |
| --- | --- |
| `gemini-4-neon` | Gemini 4 Neon |
| `gemini-4-hydrogen` | Gemini 4 Hydrogen |
| `gemini-auto` | 自动选择 |

实际可用模型及使用额度取决于当前登录的 Gemini 账号。

### 调用示例

```bash
curl http://127.0.0.1:18765/v1/chat/completions \
  -H "Authorization: Bearer YOUR_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "gemini-4-neon",
    "messages": [
      {
        "role": "user",
        "content": "你好"
      }
    ],
    "stream": true
  }'
```

## 注意事项

- 本项目依赖 Gemini 网页端，需要能够正常访问 [Gemini](https://gemini.google.com/)。
- 模型访问权限、使用额度及频率限制均受 Gemini 网页端约束。
- Gemini 网页结构发生变化时，部分功能可能暂时失效。

## 免责声明

本项目仅供个人学习、研究与本地开发测试使用。

## 许可证

本项目基于 [MIT License](./LICENSE) 开源。
