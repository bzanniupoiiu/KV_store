# knowledge-agent

PDF-only SCI 论文知识服务。生产链路固定为 GROBID -> 结构化切块 -> BGE-M3 1024 维向量 -> Qdrant Top-20 -> BGE reranker -> 严格证据门控。

## 目录

| 文件/目录 | 责任 |
| --- | --- |
| `grobid_client.py` | 调用 GROBID Fulltext API，并把 TEI XML 转成论文结构 |
| `paper_chunker.py` | 按摘要/章节/段落切分父子块，保存页码和内容类型 |
| `qdrant_store.py` | 本地或服务模式 Qdrant 持久化索引 |
| `reranker.py` | `BAAI/bge-reranker-v2-m3` 精排 |
| `paper_repository.py` | SQLite 保存论文、入库任务和 chunk 元数据 |
| `document_ingest.py` | PDF-only 入库编排与命令行入口 |
| `agent_core.py` | Top-20 召回、阈值、rerank、证据与 prompt 编排 |
| `server.py` | 上传、任务状态、论文列表、evidence 和 ask API |
| `sci_paper/` | 上传和手动放置的 PDF 论文目录 |

## 入库过程

1. 校验 `.pdf` 后缀、`%PDF-` 文件签名和上传大小。
2. 计算 SHA-256，前 32 位作为稳定 `paper_id`。
3. GROBID `/api/processFulltextDocument` 返回 TEI XML。
4. 提取标题、作者、DOI、摘要、层级章节、正文块和可获得的页码标记。
5. 按章节切块：目标 380 tokens、最大 480、重叠 60；不会跨章节拼接。
6. embedding 输入包含论文标题、章节路径和原文，BGE-M3 输出并归一化为 1024 维。
7. 同一 `paper_id` 在 Qdrant 中采用先删除后写入，避免重复 chunk。
8. SQLite 原子更新论文/chunk 元数据，任务状态变为 `READY`。

GROBID 页码来自 TEI page-break 标记，扫描版或版式复杂论文可能无法可靠映射。回答端会显示“页码待校验”，不会编造页码。

## 检索过程

```text
question
  -> BGE-M3 query vector (1024)
  -> Qdrant cosine Top-20
  -> dense_score >= RAG_MIN_DENSE_SCORE
  -> BGE reranker
  -> evidence Top-6
  -> top1 rerank_score >= RAG_MIN_RERANK_SCORE
  -> grounded prompt with [E1]...[E6]
```

没有可靠证据时返回：

```json
{
  "answerable": false,
  "reason": "NO_RELEVANT_EVIDENCE",
  "sources": [],
  "prompt": null
}
```

此分支不会调用 DeepSeek。

## 启动

```bash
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

CPU 环境保持 `RAG_BGE_USE_FP16=0`。支持 CUDA 的环境可设为 `1`，但上线前必须验证模型输出与召回指标。

## 手动批量入库

把论文放进 `sci_paper/` 后执行：

```bash
python document_ingest.py
```

也可以指定一个或多个文件：

```bash
python document_ingest.py sci_paper/paper-a.pdf sci_paper/paper-b.pdf
```

## HTTP API

上传 PDF：

```bash
curl -F "file=@paper.pdf" http://127.0.0.1:8090/v1/papers
```

任务状态：

```bash
curl http://127.0.0.1:8090/v1/ingest-jobs/<job_id>
```

证据检索：

```bash
curl http://127.0.0.1:8090/internal/v1/evidence \
  -H 'Content-Type: application/json' \
  -d '{"question":"论文如何融合光谱和空间信息？","top_k":20,"evidence_top_k":6}'
```

严格问答：

```bash
curl http://127.0.0.1:8090/v1/ask \
  -H 'Content-Type: application/json' \
  -d '{"question":"论文如何融合光谱和空间信息？"}'
```

`/v1/ask` 需要 `DEEPSEEK_API_KEY`；`/internal/v1/evidence` 不需要大模型 key。

## 关键配置

| 环境变量 | 默认值 |
| --- | --- |
| `GROBID_URL` | `http://127.0.0.1:8070` |
| `QDRANT_URL` | `http://127.0.0.1:6333` |
| `QDRANT_COLLECTION` | `sci_paper_chunks_bge_m3_v1` |
| `RAG_EMBEDDING_MODEL` | `BAAI/bge-m3` |
| `RAG_RERANKER_MODEL` | `BAAI/bge-reranker-v2-m3` |
| `RAG_MIN_DENSE_SCORE` | `0.25` |
| `RAG_MIN_RERANK_SCORE` | `0.55` |
| `RAG_MAX_PDF_BYTES` | `104857600` |
| `DEEPSEEK_API_KEY` | 空，必须由运行环境填写 |

默认阈值只是冷启动值。应使用自己的科研问答标注集调参，优先控制错误引用和错误回答，而不是追求命中率。

## 测试

```bash
make check
make test
docker compose config --quiet
```

测试覆盖 GROBID TEI 解析、页码、结构化切块、Top-20 限制、rerank 门控、无证据不调用 LLM，以及真实本地 Qdrant 的写入和过滤检索。
