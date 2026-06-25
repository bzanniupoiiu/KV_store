# Knowledge Agent

知识库助手服务，负责把本地文档写入独立 RAG 向量索引，并通过检索到的上下文向大模型提问。AICacheDB 只负责历史问答语义缓存，不存放 PDF/HTML/JSON 等知识库 chunk。

## 启动

启动 Agent：

```bash
cd /home/raoyipeng/ai-chat/knowledge-agent
python3 server.py
```

## 接口

写入知识：

```bash
curl -s http://127.0.0.1:8090/ingest \
  -H 'Content-Type: application/json' \
  -d '{"id":"rdma-note","text":"RDMA write full sync sends snapshot bytes directly into slave memory."}'
```

提问：

```bash
curl -s http://127.0.0.1:8090/ask \
  -H 'Content-Type: application/json' \
  -d '{"question":"RDMA 全量同步怎么做？","top_k":3,"threshold":0.1}'
```

## 生产配置

默认生产 embedding 模型改为 `BAAI/bge-small-zh-v1.5`，向量维度为 512。
没有配置真实 embedding 服务时，Agent 会使用 512 维本地哈希 embedding 作为离线占位，方便 smoke test；上线请使用下面任意一种真实 BGE 接入方式。

方式一：接入 OpenAI 兼容 embedding 服务。推荐用 Xinference、vLLM、Text Embeddings Inference 等服务加载 `BAAI/bge-small-zh-v1.5`，Agent 只负责调用 `/v1/embeddings`：

```bash
export AGENT_EMBEDDING_URL=http://127.0.0.1:8001/v1/embeddings
export AGENT_EMBEDDING_MODEL=BAAI/bge-small-zh-v1.5
export AGENT_CHAT_URL=http://127.0.0.1:8001/v1/chat/completions
export AGENT_CHAT_MODEL=gpt-4.1-mini
export OPENAI_API_KEY=your-key
```

方式二：在 Agent 进程内本地加载 BGE。适合单机验证或没有独立 embedding 服务的部署：

```bash
cd /home/raoyipeng/ai-chat/knowledge-agent
pip3 install -r requirements-bge.txt
export AGENT_EMBEDDING_BACKEND=flagembedding
export AGENT_EMBEDDING_MODEL=BAAI/bge-small-zh-v1.5
python3 server.py
```

BGE 用于检索时，文档写入侧保持原文向量化，查询侧会自动加入中文检索指令 `为这个句子生成表示以用于检索相关文章：`。切换到真实 BGE 后，需要重新 `/ingest` 已有知识，让本地 RAG 索引里的向量维度和语义空间保持一致。

## 导入本地文档知识库

默认知识库目录：

```bash
/home/raoyipeng/ai-chat/knowledge-agent/docs
```

支持导入 `.pdf`、`.html`、`.htm`、`.json`、`.txt`、`.md`。PDF 优先使用系统 `pdftotext` 提取 UTF-8 文本；chunk 拆分以回车换行为主，空行会忽略，过短行会合并，过长行会按长度兜底切分。

导入到独立 RAG 索引时会强制使用真实 `BAAI/bge-small-zh-v1.5`，写入 512 维向量。默认索引路径是 `/home/raoyipeng/ai-chat/knowledge-agent/cache/rag_vectors.jsonl`。没有配置外部 embedding 服务时，会默认本地加载 `FlagEmbedding`：

```bash
cd /home/raoyipeng/ai-chat/knowledge-agent
pip3 install -r requirements-bge.txt

export AGENT_EMBEDDING_BACKEND=flagembedding
export AGENT_EMBEDDING_MODEL=BAAI/bge-small-zh-v1.5

python3 ingest_docs.py --docs-dir /home/raoyipeng/ai-chat/knowledge-agent/docs
```

如果你用独立 embedding 服务承载 BGE，则这样导入：

```bash
export AGENT_EMBEDDING_URL=http://127.0.0.1:8001/v1/embeddings
export AGENT_EMBEDDING_MODEL=BAAI/bge-small-zh-v1.5
python3 ingest_docs.py --docs-dir /home/raoyipeng/ai-chat/knowledge-agent/docs
```

如果需要切换索引文件：

```bash
export AGENT_VECTOR_INDEX=/home/raoyipeng/ai-chat/knowledge-agent/cache/rag_vectors.jsonl
python3 ingest_docs.py --docs-dir /home/raoyipeng/ai-chat/knowledge-agent/docs --index-path "$AGENT_VECTOR_INDEX"
```

可调 chunk 参数：

```bash
export AGENT_LINE_CHUNK_MIN_CHARS=300
export AGENT_LINE_CHUNK_MAX_CHARS=1200
```

默认值是 `AGENT_LINE_CHUNK_MIN_CHARS=300`、`AGENT_LINE_CHUNK_MAX_CHARS=1200`。这样仍然优先按回车边界切分，但会把 PDF 提取出来的短行合并成更适合 BGE 检索的段落块。
