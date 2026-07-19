# ai-chat-backend

HTTP/SSE edge service for the web client. It manages conversation context, access control, and streaming response conversion, then forwards requests to `ai-chat-service` over gRPC. It does not call the model provider directly and does not store the DeepSeek API key.

## Request path

```text
ai-chat-web -> ai-chat-backend:7080 -> ai-chat-service:50055
```

RAG retrieval, semantic caching, evidence gating, and DeepSeek calls are orchestrated by `ai-chat-service`.

## Configuration

Development settings are stored in `dev.config.yaml`:

- `http.ip` / `http.port`: HTTP listen address, default `0.0.0.0:7080`.
- `chat.*`: conversation limits, generation metadata, and assistant description.
- `dependOn.ai-chat-service.address`: core gRPC service address.
- `dependOn.ai-chat-service.accessToken`: internal service token; inject it from a secret manager in production.

`chat.model` is request metadata only. The provider, model, and credentials are controlled by `ai-chat-service`.

## Run

Start `ai-chat-service` first, then run:

```bash
go run cmd/main.go -config dev.config.yaml
```

The frontend development proxy forwards `/api` to port `7080` by default.
