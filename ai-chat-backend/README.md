# ai-chat-backend

面向前端的 HTTP/SSE 接入层。它负责会话上下文、访问控制和流式响应转换，并通过 gRPC 调用 `ai-chat-service`；不直接调用大模型，也不保存 DeepSeek API Key。

## 调用链

```text
ai-chat-web -> ai-chat-backend:7080 -> ai-chat-service:50055
```

RAG、语义缓存、严格证据门控和 DeepSeek 调用均由 `ai-chat-service` 统一编排。

## 配置

开发配置位于 `dev.config.yaml`：

- `http.ip` / `http.port`：HTTP 监听地址，默认 `0.0.0.0:7080`。
- `chat.*`：会话长度、生成参数和科研助手描述。
- `dependOn.ai-chat-service.address`：核心服务 gRPC 地址。
- `dependOn.ai-chat-service.accessToken`：内部服务访问令牌，生产环境应通过密钥管理系统注入。

`chat.model` 仅用于请求元数据，真实 provider、模型和密钥由 `ai-chat-service` 固定管理。

## 运行

先启动 `ai-chat-service`，再执行：

```bash
go run cmd/main.go -config dev.config.yaml
```

前端开发代理默认把 `/api` 转发到本服务的 `7080` 端口。
