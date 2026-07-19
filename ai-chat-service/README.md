# ai-chat-service

Go 核心编排服务。请求顺序固定为敏感词校验 -> AICacheDB 语义缓存 -> knowledge-agent 论文证据 -> DeepSeek -> 回写缓存。

## 语义缓存

- 模型：`BAAI/bge-small-zh-v1.5` ONNX。
- 维度：512；ONNX 图内置 CLS pooling 与 L2 normalize，Go 启动时校验模型契约。
- 写入：问题按 document 编码后执行 `VSET`。
- 检索：query 添加中文检索指令后执行 `VSEARCH Top-K`。
- 门控：最低分、Top1/Top2 margin、数字/版本/C++ 等技术实体一致性。
- `最新`、`今天`、`当前`、`实时` 等时效问题绕过缓存。

## RAG 与 DeepSeek

缓存未命中后调用 `knowledge-agent /internal/v1/evidence`。只有 `answerable=true`、prompt 非空且至少有一条 source 时才调用 DeepSeek；否则直接返回证据不足，不消耗大模型 token。

DeepSeek key 只从环境变量读取：

```bash
export DEEPSEEK_API_KEY=
```

运行前填入本机值，不要写回配置文件。

## 导出模型

```bash
python3 -m venv .export-venv
source .export-venv/bin/activate
pip install -r scripts/requirements-export.txt
python scripts/export_bge_small_onnx.py \
  --output models/bge-small-zh-v1.5-onnx
```

`dev.config.yaml` 中的 `kvstore.model_path` 和 `onnx_filename` 必须与导出产物一致。

## ONNX Runtime

Go 侧使用 Hugot 的 ONNX Runtime 后端。Linux x86_64 下载与当前 Go 依赖匹配的 ONNX Runtime 1.24.1：

```bash
mkdir -p runtime/onnxruntime
curl -L https://github.com/microsoft/onnxruntime/releases/download/v1.24.1/onnxruntime-linux-x64-1.24.1.tgz \
  -o /tmp/onnxruntime-linux-x64-1.24.1.tgz
tar -xzf /tmp/onnxruntime-linux-x64-1.24.1.tgz \
  --strip-components=1 -C runtime/onnxruntime
mkdir -p runtime/tokenizers
curl -L https://github.com/daulet/tokenizers/releases/download/v1.25.0/libtokenizers.linux-amd64.tar.gz \
  -o /tmp/libtokenizers.linux-amd64.tar.gz
tar -xzf /tmp/libtokenizers.linux-amd64.tar.gz -C runtime/tokenizers
export ONNXRUNTIME_LIBRARY_PATH="$PWD/runtime/onnxruntime/lib"
export CGO_LDFLAGS="-L$PWD/runtime/tokenizers"
```

运行目录与模型目录均已加入 `.gitignore`，不会把二进制和模型提交到仓库。

## 运行与测试

```bash
go run -tags ORT chat-server/main.go -config dev.config.yaml
go test -tags ORT ./...
```

`tokenizer` 暂不认识新 DeepSeek 模型名时，请求预算会使用保守字符估算，不会阻断问答链路。
