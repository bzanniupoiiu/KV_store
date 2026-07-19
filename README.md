# Research Copilot

面向科研日常使用的 PDF 论文问答系统。项目把“历史问答复用”和“论文知识检索”分成两条独立链路：AICacheDB 只保存问答缓存，knowledge-agent 只管理 SCI 论文及证据。

## 核心能力

- 仅接收 PDF 论文，使用 GROBID 解析标题、作者、摘要、章节、正文和页码。
- 按论文结构进行父子块切分，默认目标 380 tokens、上限 480、重叠 60。
- 使用 `BAAI/bge-m3` 生成 1024 维向量，持久化到本地 Qdrant。
- Dense Top-20 召回后使用 `BAAI/bge-reranker-v2-m3` 精排，默认保留 6 条证据。
- 证据不满足阈值时直接拒答，不调用大模型。
- DeepSeek 只能根据带 `[E1]`、`[E2]` 编号的论文原文回答。
- AICacheDB 固定 512 维，只暴露 `VSET` 和 `VSEARCH`；Go 侧运行 `BAAI/bge-small-zh-v1.5`。
- 缓存命中同时经过相似度阈值、Top1/Top2 margin、技术实体和时效问题门控。
- Vue 3 科研工作台支持 PDF 上传、入库进度、文献列表与检索证据查看。

## 请求链路

```mermaid
flowchart LR
    UI["Vue Research Workspace"] --> Backend["ai-chat-backend"]
    Backend --> Service["ai-chat-service"]
    Service --> Filter["keywords-filter"]
    Service --> Cache["AICacheDB: VSEARCH"]
    Cache -->|"可靠命中"| UI
    Cache -->|"未命中"| RAG["knowledge-agent"]
    RAG --> Grobid["GROBID"]
    RAG --> Qdrant["Qdrant / BGE-M3"]
    RAG --> Reranker["BGE reranker"]
    RAG -->|"证据不足"| UI
    RAG -->|"证据通过"| DeepSeek["DeepSeek Chat API"]
    DeepSeek --> Service
    Service -->|"VSET 512-dim"| Cache
    Service --> UI
```

## 模块

| 目录 | 责任 |
| --- | --- |
| `knowledge-agent` | PDF 上传、GROBID 解析、切块、BGE-M3、Qdrant、rerank、evidence API |
| `AICacheDB` | C/RESP 问答向量缓存，固定 512 维 `VSET`/`VSEARCH` |
| `ai-chat-service` | Go 编排层、BGE-small 推理、缓存门控、RAG 调用、DeepSeek 流式调用 |
| `ai-chat-backend` | 前端 HTTP/流式请求到 gRPC 的接入层 |
| `ai-chat-web` | Vue 3 科研工作台 |
| `keywords-filter` | 敏感词过滤 gRPC 服务 |
| `tokenizer` | token 估算；未知 DeepSeek 模型名时 Go 侧自动降级估算 |

## 1. 启动论文知识服务

建议使用 Python 3.10+。首次运行会下载 BGE-M3 和 reranker 模型，需要预留模型磁盘与内存。

```bash
cd knowledge-agent
docker compose up -d

python3 -m venv .venv
source .venv/bin/activate
pip install -r requirements-bge.txt

cp .env.example .env
set -a
source .env
set +a
python server.py
```

默认地址：

- knowledge-agent: `http://127.0.0.1:8090`
- GROBID: `http://127.0.0.1:8070`
- Qdrant: `http://127.0.0.1:6333`

论文会保存到 `knowledge-agent/sci_paper/`，任务、论文和 chunk 元数据保存在 `knowledge-agent/cache/papers.db`。Qdrant 服务模式的数据由 Compose volume 持久化。

上传论文：

```bash
curl -F "file=@/absolute/path/paper.pdf" http://127.0.0.1:8090/v1/papers
curl http://127.0.0.1:8090/v1/ingest-jobs/<job_id>
```

只检索证据：

```bash
curl http://127.0.0.1:8090/internal/v1/evidence \
  -H 'Content-Type: application/json' \
  -d '{"question":"Mamba 如何建模高光谱图像的光谱-空间依赖？","top_k":20,"evidence_top_k":6}'
```

## 2. 启动 AICacheDB

```bash
cd AICacheDB
make
./bin/kvstore -c kvstore.conf
```

向量接口固定为：

```text
VSET <question> <answer> 512 <comma-separated-vector>
VSEARCH 512 <comma-separated-vector> <top-k:1..20> <threshold:-1..1>
```

`VGET` 已移除。AICacheDB 负责候选召回，最终是否命中由 Go 侧进行二次门控。

## 3. 导出 Go 侧 BGE-small ONNX

```bash
cd ai-chat-service
python3 -m venv .export-venv
source .export-venv/bin/activate
pip install -r scripts/requirements-export.txt
python scripts/export_bge_small_onnx.py \
  --output models/bge-small-zh-v1.5-onnx
```

导出的 ONNX 图内置 BGE 官方要求的 CLS pooling 和 L2 normalize。Go 侧还会校验 `embedding_config.json`，拒绝加载误用 mean pooling 的旧模型；检索 query 添加 BGE 指令，写入缓存的问题使用 document 编码。

Go 推理使用 ONNX Runtime 1.24.1 和 `libtokenizers` 1.25.0。下载命令见 `ai-chat-service/README.md`，启动前设置：

```bash
export ONNXRUNTIME_LIBRARY_PATH="$PWD/runtime/onnxruntime/lib"
export CGO_LDFLAGS="-L$PWD/runtime/tokenizers"
```

## 4. 配置 DeepSeek

项目不保存真实密钥。只在运行环境中填写：

```bash
export DEEPSEEK_API_KEY=
```

实际运行前把值填到本机环境变量。默认配置位于 `ai-chat-service/dev.config.yaml`，provider base URL 为 `https://api.deepseek.com`，模型为 `deepseek-v4-flash`。

## 5. 启动应用服务

先启动 AICacheDB、knowledge-agent、keywords-filter 和 tokenizer，再启动核心服务与接入层：

```bash
cd ai-chat-service
go run -tags ORT chat-server/main.go -config dev.config.yaml

cd ../ai-chat-backend
go run cmd/main.go -config dev.config.yaml
```

前端开发模式：

```bash
cd ai-chat-web
pnpm install --frozen-lockfile
pnpm dev --host 0.0.0.0 --port 5173
```

开发代理会把 `/api` 转到 `7080`，把 `/research-api` 转到 `8090`。生产 Nginx 配置将 `/research-api/` 转到宿主机 knowledge-agent。

## API 摘要

| Method | Path | 说明 |
| --- | --- | --- |
| `GET` | `/health` | 知识服务健康检查 |
| `POST` | `/v1/papers` | 上传单个 PDF，返回异步任务 ID |
| `GET` | `/v1/ingest-jobs/{id}` | 查询解析/编码/索引进度 |
| `GET` | `/v1/papers` | 查询已入库论文 |
| `POST` | `/internal/v1/evidence` | Top-20 + rerank 证据检索 |
| `POST` | `/v1/ask` | knowledge-agent 直接调用 DeepSeek 的严格证据问答 |

## 验证

```bash
cd knowledge-agent
make check
make test

cd ../ai-chat-service
go test -tags ORT ./...

cd ../AICacheDB
make
python3 test/test_vector_hnsw.py -v
python3 test/test_vector_qps.py --server-bin ./bin/kvstore \
  --seed-rows 1000 --requests 5000 --concurrency 8

cd ../ai-chat-web
pnpm run build
```

2026-07-18 在当前 Ubuntu 虚拟机上的端到端 RESP 基线（512 维、1000 条种子、8 并发、各 5000 请求）：

| 操作 | QPS | P50 | P95 | P99 |
| --- | ---: | ---: | ---: | ---: |
| `VSET` | 495.07 | 14.373 ms | 30.407 ms | 38.302 ms |
| `VSEARCH Top-5` | 952.80 | 7.463 ms | 15.609 ms | 18.784 ms |

该结果包含 Python 客户端、RESP 编解码、网络和 512 维字符串传输开销，是可复现的工程基线，不代表服务端理论上限。

## 生产注意事项

- 不要提交 `.env`、DeepSeek key、模型缓存、`cache/`、Qdrant volume 或论文原文。
- 为 `/v1/papers` 增加用户鉴权、配额和审计；当前接口适合可信内网。
- 上传端已限制 PDF 后缀、PDF 文件签名和 100 MB 大小，但生产仍应增加恶意文件扫描。
- 修改 embedding 模型、维度、chunk 规则或归一化方式后必须新建 collection 并重新入库。
- 上线前用自己的科研问题集评估 Recall@20、rerank nDCG、拒答准确率、引用正确率和端到端延迟。
