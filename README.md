# Benchend-AI-Chat-Server

> 面向后端开发工程师的 AI 问答服务端  
> Backend-engineer-oriented AI assistant server with semantic cache, LLM proxy, token accounting and gRPC microservices.

---

## 1. 项目简介

**Benchend-AI-Chat-Server** 是一个面向后端开发工程师的 AI 问答服务端，聚焦 Linux 网络编程、Go/gRPC、MySQL、Redis、Nginx、KV 存储、并发编程、eBPF、io_uring、RDMA 等后端技术问题。

项目采用 **Go 微服务 + OpenAI-compatible API Proxy + 本地语义缓存 AI-CacheDB** 的架构，用于解决后端技术问答场景中的重复提问、token 成本高、响应延迟不可控、历史回答难以复用等问题。

核心目标：

- 面向后端开发问题提供专业 AI 问答服务；
- 支持公有大模型代理调用与本地 mock 调试；
- 支持敏感词过滤、token 统计、流式响应；
- 支持本地语义缓存命中，减少重复调用大模型；
- 支持主写从读的缓存访问模式；
- 支持 Prometheus 指标统计与服务健康检查。

---

## 2. 为什么专用于后端开发工程师？

普通 AI 助手通常面向泛化对话，而后端开发问题具有强工程约束：

```text
请写一个红黑树代码
请写一个红黑树代码（C++版本）
请用 Go 实现一个 gRPC 登录服务
请解释 epoll Reactor 模型
请排查 Redis 主从复制延迟问题
````

这些问题往往包含：

* 编程语言约束：C / C++ / Go / Python / Java；
* 技术组件约束：Redis / MySQL / Nginx / gRPC / eBPF / io_uring；
* 实现方式约束：线程安全、异步、非阻塞、主从复制、持久化；
* 问题意图约束：解释原理、写代码、排查 bug、性能优化。

因此，Benchend-AI-Chat-Server 不只做普通文本缓存，而是面向后端技术问题构建语义缓存链路，避免将"主题相似但实现约束不同"的问题错误复用同一答案。

---

## 3. 系统架构

```text
Web Frontend
    ↓ HTTP / Streaming
ai-chat-backend
    ↓ gRPC
ai-chat-service
    ├── keywords-filter       # 敏感词 / 关键词过滤
    ├── tokenizer             # token 估算
    ├── openai-api-proxy      # 公有大模型代理
    ├── mock-openai-api       # 本地 mock 大模型
    └── AI-CacheDB              # 本地语义缓存数据库
```

模块说明：

| 模块                 | 说明                                       |
| ------------------ | ---------------------------------------- |
| `ai-chat-backend`  | HTTP 接入层，负责前端请求、接口鉴权、流式响应转发              |
| `ai-chat-service`  | AI 问答核心服务，负责调度、缓存查询、大模型调用与结果聚合           |
| `keywords-filter`  | 独立敏感词过滤服务，基于 gRPC 调用                     |
| `openai-api-proxy` | OpenAI-compatible API 代理，支持鉴权、限流、健康检查与转发 |
| `mock-openai-api`  | 本地 mock 大模型服务，用于开发和联调                    |
| `tokenizer`        | token 统计服务，用于估算消耗和缓存节省                   |
| `AI-CacheDB`         | 本地语义缓存数据库，支持 `VSET/VGET`                 |

---

## 4. 核心请求流程

```text
1. 用户输入后端技术问题；
2. ai-chat-backend 接收 HTTP 请求；
3. ai-chat-backend 通过 gRPC 调用 ai-chat-service；
4. ai-chat-service 调用 keywords-filter 做敏感词校验；
5. tokenizer 估算 prompt tokens；
6. 生成问题向量；
7. 优先查询 AI-CacheDB 本地语义缓存；
8. 命中：直接返回缓存答案，并展示节省 tokens；
9. 未命中：调用 openai-api-proxy 请求公有大模型；
10. 将问题、回答、向量写入 AI-CacheDB；
11. 返回答案、来源、消耗 tokens 和缓存节省 tokens。
```

命中缓存返回示例：

```text
【来源：本地向量库语义命中，相似问题：请写一个红黑树代码，score=0.9231】
【本次消耗 tokens：0，缓存节省 tokens：562】
```

未命中缓存返回示例：

```text
【来源：公有大模型】
【本次消耗 tokens：562，缓存节省 tokens：0】
```

---

## 5. 语义缓存设计

Benchend-AI-Chat-Server 将语义缓存分为两层：

```text
Embedding Layer
    负责把后端技术问题转换为向量

AI-CacheDB Storage Layer
    负责保存 question / answer / vector，并通过 VSET / VGET 访问
```

### 5.1 向量模型选择

当前系统支持两类向量方案：

| 方案                   | 用途     | 说明                                       |
| -------------------- | ------ | ---------------------------------------- |
| Hash Embedding       | 本地链路验证 | 无需模型服务，适合快速验证 VSET/VGET、主写从读和 token 统计链路 |
| Code Embedding Model | 生产推荐   | 面向代码检索和后端技术问答，能更好地区分语言、框架、实现约束           |

推荐生产链路使用面向代码检索的开源 Embedding 模型，用于后端技术问题的向量化。原因是后端问题不仅要看文本相似度，还要理解语言、框架、版本、实现方式等约束。

示例：

| 问题 A             | 问题 B                 | 是否建议复用缓存 | 原因              |
| ---------------- | -------------------- | -------- | --------------- |
| 请写一个红黑树代码        | 请写一个红黑树代码            | 是        | 完全相同            |
| 请写一个红黑树代码        | 请写一个红黑树代码（C++版本）     | 否 / 谨慎命中 | B 明确要求 C++ 版本   |
| 解释 epoll Reactor | 用 C 实现 epoll Reactor | 否        | 一个是原理解释，一个是代码实现 |
| Redis 主从复制原理     | Redis 主从复制性能优化       | 否 / 低相似度 | 问题意图不同          |
| Go gRPC 登录服务     | Go gRPC 注册服务         | 可部分复用    | 技术栈相同，但业务接口不同   |

---

## 6. AI-CacheDB 集成

AI-CacheDB 是外部本地语义缓存数据库，项目地址：

```text
https://github.com/bzanniupoiiu/AICacheDB
```

Benchend-AI-Chat-Server 只依赖 AI-CacheDB 的两个核心命令：

| 命令     | 用途               |
| ------ | ---------------- |
| `VSET` | 写入问题、回答、向量       |
| `VGET` | 按问题精确查询或按向量相似度查询 |

### 6.1 VSET：写入缓存

```bash
VSET <question> <answer> <dim> <vector>
```

示例：

```bash
VSET "请写一个红黑树代码" "这里是红黑树实现..." 32 "0.1,0.2,0.3,..."
```

### 6.2 VGET：精确查询

```bash
VGET <question>
```

示例：

```bash
VGET "请写一个红黑树代码"
```

### 6.3 VGET：语义查询

```bash
VGET <dim> <vector> <threshold>
```

示例：

```bash
VGET 32 "0.1,0.2,0.3,..." 0.80
```

---

## 7. 主写从读缓存策略

Benchend-AI-Chat-Server 支持主写从读的缓存访问方式：

```text
Read Path:
ai-chat-service → AI-CacheDB Slave → VGET

Write Path:
ai-chat-service → AI-CacheDB Master → VSET
```

推荐配置：

```go
masterKV := kvstore.NewKVStore("192.168.32.131:8888", "192.168.32.131:8888")
slaveKV  := kvstore.NewKVStore("192.168.32.133:8888", "192.168.32.133:8888")
```

业务逻辑：

```text
1. 读取缓存时访问 Slave；
2. 写入新问答时访问 Master；
3. Master 通过主从复制同步到 Slave；
4. Slave 承担主要查询流量。
```

---

## 8. AI-CacheDB 测试数据

### 8.1 测试环境

| 项目   | 配置                |
| ---- | ----------------- |
| 测试工具 | memtier_benchmark |
| 服务地址 | 127.0.0.1:8888    |
| 线程数  | 4                 |
| 连接数  | 50                |
| 总请求数 | 100000            |
| 向量维度 | 32                |
| 向量格式 | float 字符串，逗号分隔    |

### 8.2 VSET 写入测试

```bash
./memtier_benchmark \
  -s 127.0.0.1 \
  -p 8888 \
  -t 4 \
  -c 50 \
  -n 100000 \
  --hide-histogram \
  --command='VSET __key__ answer_123 32 0.1,0.2,0.3,0.4,0.5,0.6,0.7,0.8,0.9,1.0,0.1,0.2,0.3,0.4,0.5,0.6,0.7,0.8,0.9,1.0,0.1,0.2,0.3,0.4,0.5,0.6,0.7,0.8,0.9,1.0,0.1,0.2'
```

| Type |   Ops/sec | Avg Latency(ms) | p50(ms) | p99(ms) | p99.9(ms) |
| ---- | --------: | --------------: | ------: | ------: | --------: |
| VSET | 43,751.34 |           4.568 |   3.999 |  14.527 |    25.215 |

### 8.3 VGET 查询测试

| Type |   Ops/sec | Avg Latency(ms) | p50(ms) | p99(ms) | p99.9(ms) |
| ---- | --------: | --------------: | ------: | ------: | --------: |
| VGET（精确查找） | 75,617.64 |           2.642 |   2.159 |   9.855 |    20.479 |
| VGET（向量查找） |  |           |    |   |     |
测试结论：

* `VSET` 写入吞吐约 4.38 万 ops/sec；
* `VGET` 查询吞吐约 7.56 万 ops/sec；
* 当前性能可满足本地后端问答缓存场景；
* 后续可扩展 TopK、向量分桶、HNSW 或 IVF 等近似检索结构。

---

## 9. 技术栈

| 方向       | 技术                                |
| -------- | --------------------------------- |
| 后端语言     | Go                                |
| HTTP 接入  | Gin / HTTP Streaming              |
| 服务通信     | gRPC                              |
| 大模型代理    | OpenAI-compatible API Proxy       |
| 语义缓存     | AI-CacheDB / Redis RESP             |
| 敏感词过滤    | keywords-filter gRPC service      |
| Token 统计 | tokenizer service                 |
| 可观测性     | Prometheus Metrics / Health Check |
| 部署       | Docker / 配置文件 / 日志滚动              |
| 本地调试     | mock-openai-api                   |

---

## 10. 编译与运行

### 10.1 启动 AI-CacheDB

```bash
git clone https://github.com/bzanniupoiiu/AICacheDB
cd AICacheDB
make clean && make
./bin/kvstore -c kvstore.conf
```

### 10.2 启动 OpenAI API Proxy

```bash
cd openai-api-proxy
go run main.go -config dev.config.yaml
```

### 10.3 启动敏感词服务

```bash
cd keywords-filter
go run filter-server/main.go -config dev.config.yaml
```

### 10.4 启动 AI Chat Service

```bash
cd ai-chat-service
go run chat-server/main.go -config dev.config.yaml
```

### 10.5 启动 AI Chat Backend

```bash
cd ai-chat-backend
go run cmd/main.go -config dev.config.yaml
```

---

## 11. 配置示例

```yaml
server:
  ip: 0.0.0.0
  port: 50055

chat:
  base_url: "http://localhost:8084/v1"
  model: "glm-4-flash"
  max_tokens: 4096
  temperature: 0.8
  top_p: 0.9

kvstore:
  master_addr: "192.168.32.131:8888"
  slave_addr: "192.168.32.133:8888"

dependOn:
  sensitive:
    address: "localhost:50053"
  keywords:
    address: "localhost:50054"
  tokenizer:
    address: "http://localhost:3002"
```

---

## 12. 适用场景

Benchend-AI-Chat-Server 适用于：

* 后端开发 AI 助手；
* C/C++/Go 技术问答；
* 代码解释与代码生成；
* 后端面试题问答；
* Linux 网络编程答疑；
* 数据库与中间件问题问答；
* 本地语义缓存实验；
* 大模型 token 成本优化；
* 私有化 AI Chat 服务搭建。

---

## 13. 项目状态

```text
Project Name : Benchend-AI-Chat-Server
Storage Core : AI-CacheDB / AICacheDB
Language     : Go
Version      : v1.0
Status       : In Development
Maintainer   : raoyipeng
```

