
---

````markdown
# AICacheDB：面向大模型问答系统的本地语义缓存数据库

> AICacheDB is a local semantic cache database for LLM-based QA systems.  
> It combines an AI assistant microservice stack with a self-developed Redis-compatible VectorKV storage kernel.

---

## 项目简介

AICacheDB 是一个面向大模型问答系统的本地语义缓存数据库，旨在解决大模型应用中重复问题频繁调用公有模型、token 成本高、响应延迟不可控、历史问答难以复用等问题。

系统整体采用 **前后端分离 + 微服务架构 + 自研存储内核** 的设计，包含：

- `ai-chat-backend`：HTTP 接入层，负责前端请求接入与流式响应转发；
- `ai-chat-service`：AI 问答调度核心，负责敏感词校验、缓存查询、token 统计与大模型调用；
- `keywords-filter`：关键词与敏感词过滤服务；
- `openai-api-proxy`：OpenAI-compatible API 代理层，负责鉴权、限流与公有大模型转发；
- `tokenizer`：token 统计服务；
- `VectorKV `：自研高性能键值存储内核，支持语义向量缓存、RESP 协议、持久化、主从复制与 Pipeline。

AICacheDB 的逻辑是：

```text
用户问题
  ↓
优先查询本地语义缓存
  ↓
命中：直接返回历史回答，节省 token
  ↓
未命中：调用公有大模型生成答案
  ↓
将问题、回答、问题向量写入 VectorKV
  ↓
后续相似问题可复用本地缓存
````

---

## 项目定位

AICacheDB 是一个面向大模型问答场景的本地语义缓存系统，其目标是：

* 降低重复问答对公有大模型的调用成本；
* 提升相似问题的响应速度；
* 为 AI 应用提供可控、可观测、可持久化的本地缓存和持久化层；
* 支持高性能 KV 存储、向量检索、主从复制和 Redis RESP 协议访问；
* 在 AI 服务层展示本次消耗 tokens 与缓存节省 tokens，增强成本感知能力。

---

## 项目仓库

```text
https://github.com/bzanniupoiiu/KV_store
```

---

## 技术栈

| 模块      | 技术                                                |
| ------- | ------------------------------------------------- |
| AI 后端接入 | Go, Gin, HTTP Streaming                           |
| 服务间通信   | gRPC                                              |
| 大模型代理   | OpenAI-compatible HTTP API Proxy                  |
| 存储内核    | C, Redis RESP                                     |
| 网络模型    | epoll Reactor, NtyCo Coroutine, io_uring Proactor |
| 存储引擎    | Array, RBTree, Hash, SkipList, VectorKV           |
| 持久化     | RDB, AOF, mmap, io_uring                          |
| 主从复制    | 全量同步 + 增量同步                                       |
| 可观测性    | Prometheus Metrics, Health Check                  |
| 客户端兼容   | redis-cli                                         |

---

# 一、系统总体架构

```text
┌──────────────────────────────┐
│          Web Frontend          │
└───────────────┬──────────────┘
                │ HTTP
                ▼
┌──────────────────────────────┐
│       ai-chat-backend          │
│  - HTTP API                    │
│  - 前端交互                    │
│  - 流式响应转发                │
└───────────────┬──────────────┘
                │ gRPC
                ▼
┌──────────────────────────────┐
│       ai-chat-service          │
│  - 问答调度                    │
│  - 敏感词校验                  │
│  - tokenizer 调用              │
│  - 本地语义缓存查询            │
│  - 公有大模型调用              │
│  - token 成本统计              │
└───────┬────────┬────────┬─────┘
        │        │        │
        │ gRPC   │ HTTP   │ Redis RESP / TCP
        ▼        ▼        ▼
┌────────────┐ ┌────────────────┐ ┌────────────────────┐
│ filter svc │ │ openai-api-proxy│ │   VectorKV / KVStore│
│ 敏感词过滤 │ │ 公有模型代理    │ │ 本地语义缓存数据库  │
└────────────┘ └────────────────┘ └────────────────────┘
```

---

# 二、AI Chat 服务链路

## 2.1 AI Chat 模块说明

AI Chat 层负责将用户问题转化为完整的问答请求流程，包括：

1. 接收前端用户问题；
2. 调用敏感词过滤服务；
3. 调用 tokenizer 估算 token；
4. 优先查询本地 VectorKV 语义缓存；
5. 缓存命中时直接返回历史回答；
6. 缓存未命中时调用公有大模型；
7. 将新问题、新回答和问题向量写入 VectorKV；
8. 在回答中展示来源与 token 消耗信息。

---

## 2.2 缓存命中返回示例

当用户问题命中本地语义缓存时，系统会返回：

```text
【来源：本地向量库语义命中，相似问题：********，score=0.9231】
【本次消耗 tokens：0，缓存节省 tokens：562】
```

当未命中缓存并调用公有大模型时，系统返回：

```text
【来源：公有大模型】
【本次消耗 tokens：562，缓存节省 tokens：0】
```

这种设计使系统具备明确的可观测性：

* 用户知道答案来自本地缓存还是公有大模型；
* 系统可以统计 token 成本；
* 相似问题复用效果可以直接展示。


## 2.2 gRPC 微服务通信

AI Chat 服务链路中，服务间通信主要采用 gRPC：

```text
ai-chat-backend  →  ai-chat-service      ：gRPC
ai-chat-service  →  keywords-filter      ：gRPC
ai-chat-service  →  sensitive-filter     ：gRPC
ai-chat-service  →  tokenizer            ：gRPC / HTTP
ai-chat-service  →  openai-api-proxy     ：HTTP
ai-chat-service  →  VectorKV             ：Redis RESP / TCP
```

---

# 三、VectorKV / KVStore 存储内核

VectorKV 是 AICacheDB 的底层存储内核，基于 C 语言从零实现，兼容 Redis RESP 协议，可以直接使用 `redis-cli` 访问。

它不仅支持传统 KV 操作，还扩展了向量语义缓存能力。

---

## 3.1 核心能力

| 能力                   | 说明                               |
| -------------------- | -------------------------------- |
| RESP 协议兼容            | 支持 redis-cli 直接访问                |
| 多存储引擎                | Array / RBTree / Hash / SkipList |
| 向量缓存                 | 支持 VSET / VGET                   |
| 语义检索                 | 基于余弦相似度进行相似问题匹配                  |
| 持久化                  | RDB + AOF                        |
| 主从复制                 | 全量同步 + 增量同步                      |
| Pipeline             | 支持批量命令处理                         |
| 过期时间                 | 支持 EXPIRE / TTL / SETEX          |
| 大 Key / Binary Value | 基于 RESP 长度前缀，支持空格、换行、二进制数据       |
| 高性能网络模型              | epoll Reactor / NtyCo / io_uring |

---

## 3.2 编译与运行

### 环境依赖

| 组件        | 要求                |
| --------- | ----------------- |
| Linux     | ≥ 5.1，支持 io_uring |
| GCC       | C11               |
| make      | 构建工具              |
| NtyCo     | 已内置               |
| redis-cli | 用于测试 RESP 协议兼容性   |

### 编译

```bash
git clone https://github.com/bzanniupoiiu/KV_store
cd KV_store
make clean && make
```

### 启动

```bash
./bin/kvstore -c kvstore.conf
```

### 客户端访问

```bash
redis-cli -h 127.0.0.1 -p 8888
```

---

# 四、存储引擎设计

KVStore 支持多种存储引擎，可以根据场景进行切换。

| 引擎       | 数据结构                  | 时间复杂度               | 适用场景       |
| -------- | --------------------- | ------------------- | ---------- |
| Array    | 动态数组                  | O(n)                | 小规模数据、教学验证 |
| RBTree   | 红黑树                   | O(log n)            | 有序数据、稳定查找  |
| Hash     | 哈希表                   | O(1)                | 高并发普通 KV   |
| SkipList | 跳表                    | O(log n)            | 有序集合、范围访问  |
| VectorKV | RBTree + Vector Entry | 精确 O(log n)，语义 O(n) | 本地语义缓存     |

---

## 4.1 普通 KV 命令

| 命令     | 功能          |
| ------ | ----------- |
| SET    | 写入普通 KV     |
| GET    | 查询普通 KV     |
| DEL    | 删除          |
| MOD    | 修改          |
| EXIST  | 判断 key 是否存在 |
| EXPIRE | 设置过期时间      |
| TTL    | 查看剩余过期时间    |
| SETEX  | 写入并设置过期时间   |

不同引擎对应命令示例：

```text
Array    : SET / GET / DEL / MOD / EXIST
RBTree   : RSET / RGET / RDEL / RMOD / REXIST
Hash     : HSET / HGET / HDEL / HMOD / HEXIST
SkipList : SKSET / SKGET / SKDEL / SKMOD / SKEXIST
```

---

# 五、VectorKV 语义缓存设计

VectorKV 是本项目区别于普通 KVStore 的核心扩展。

它将一个问答缓存项表示为：

```text
question  →  answer + vector
```

其中：

* `question`：用户问题；
* `answer`：大模型回答；
* `vector`：问题向量；
* `dim`：向量维度；
* `score`：查询时的相似度分数。

---

## 5.1 VSET：写入语义缓存

命令格式：

```bash
VSET <question> <answer> <dim> <vector>
```

示例：

```bash
redis-cli -h 127.0.0.1 -p 8888 \
  VSET "什么是golang" "Golang 是 Google 开发的编程语言" 3 "0.1,0.2,0.3"
```

含义：

```text
question = 什么是golang
answer   = Golang 是 Google 开发的编程语言
dim      = 3
vector   = 0.1,0.2,0.3
```

---

## 5.2 VGET：精确查询

命令格式：

```bash
VGET <question>
```

示例：

```bash
redis-cli -h 127.0.0.1 -p 8888 VGET "什么是golang"
```

返回：

```text
1) "什么是golang"
2) "Golang 是 Google 开发的编程语言"
```

---

## 5.3 VGET：向量相似查询

命令格式：

```bash
VGET <dim> <vector> <threshold>
```

示例：

```bash
redis-cli -h 127.0.0.1 -p 8888 \
  VGET 3 "0.1,0.2,0.3" 0.8
```

返回：

```text
1) "什么是golang"
2) "Golang 是 Google 开发的编程语言"
3) "1.000000"
```

---

## 5.4 轻量级向量检索算法

VectorKV 当前实现的是一个轻量级本地向量检索模块，主要用于 AI 助手中的相似问答缓存。系统通过 `VSET` 写入问题、答案和对应的 32 维向量，通过 `VGET` 根据输入向量进行相似度检索。

当前向量存储与检索流程如下：

```text
RBTree 存储问题 key
  ↓
每个节点 value 指向 vector_entry_t
  ↓
VGET 向量查询时中序遍历整棵红黑树
  ↓
对维度相同的向量计算余弦相似度
  ↓
返回 score 最高且超过 threshold 的结果
````

余弦相似度计算公式如下：

```text
cosine(A, B) = A · B / (|A| × |B|)
```

该方案不依赖第三方向量数据库，存储、检索和持久化逻辑均由系统自研完成。当前版本采用红黑树全量遍历方式完成向量匹配，优点是实现简单、可控性强，适合轻量级本地问答复用场景；不足是查询复杂度仍为 O(n)，更适合作为本地语义缓存，而不是大规模专业向量数据库。后续可进一步替换为 HNSW、IVF 或 ANN 等近似最近邻索引结构。

在 32 维向量写入场景下，使用 `memtier_benchmark` 对 `VSET` 命令进行压测，测试命令如下：

```bash
./memtier_benchmark -s 127.0.0.1 -p 8888 -t 4 -c 50 -n 100000 --hide-histogram --command='VSET __key__ answer_123 32 0.1,0.2,0.3,0.4,0.5,0.6,0.7,0.8,0.9,1.0,0.1,0.2,0.3,0.4,0.5,0.6,0.7,0.8,0.9,1.0,0.1,0.2,0.3,0.4,0.5,0.6,0.7,0.8,0.9,1.0,0.1,0.2'
```

测试结果如下：

```text
VSET: 43751.34 ops/sec，Avg 4.568 ms，p50 3.999 ms，p99 14.527 ms，p99.9 25.215 ms
VGET: 75617.64 ops/sec，Avg 2.642 ms，p50 2.159 ms，p99 9.855 ms，p99.9 20.479 ms
向量查找的性能低，红黑树暂未实现
```

结果表明，在 4 个线程、200 个并发连接下，`VSET` 向量写入吞吐量约为 4.38 万 ops/sec，平均延迟约为 4.57 ms，说明当前轻量级向量写入模块具备较高吞吐能力，可以满足本地问答缓存场景的基本性能需求。



# 六、AI Cache 请求策略

AICacheDB 在 AI Chat 中采用如下缓存策略：

```text
1. 用户输入问题；
2. 系统生成问题向量；
3. 优先执行 VGET question 精确查询；
4. 精确未命中时执行 VGET dim vector threshold 语义查询；
5. 命中则直接返回本地答案；
6. 未命中则调用公有大模型；
7. 将新问题、新回答、新向量通过 VSET 写入主节点；
8. 后续从节点可通过 VGET 读缓存，实现读写分离。
```

在部署上，系统支持：

```text
主节点：负责 VSET 写入
从节点：负责 VGET 查询
```

即：

```text
Write Path : ai-chat-service → VectorKV Master → VSET
Read Path  : ai-chat-service → VectorKV Slave  → VGET
```

---

# 七、网络模型

KVStore 支持三种网络模型。

| 模型       | 技术       | 特点           |
| -------- | -------- | ------------ |
| Reactor  | epoll    | 成熟稳定，适合高并发连接 |
| NtyCo    | 协程       | 同步编程风格，开发友好  |
| Proactor | io_uring | 内核异步 I/O，高性能 |

其中 Reactor 与 NtyCo 模型在项目测试中可支撑百万级并发连接。

基于 `epoll` 实现事件驱动：
基于协程调度实现同步风格的网络编程：
基于 Linux `io_uring` 实现异步 I/O：

---

# 八、持久化机制

KVStore 支持 RDB + AOF 混合持久化。

---

## 8.1 RDB 快照

RDB 通过 `fork` 子进程生成快照，避免阻塞主进程。

```text
主进程继续处理请求
  ↓
子进程遍历存储引擎
  ↓
写入 kvstore.rdb
```

支持：

* Array / RBTree / Hash / SkipList；
* VectorKV 语义缓存；
* mmap 快速加载。

### RDB 加载性能

| 模式   | 耗时     |
| ---- | ------ |
| read | 0.577s |
| mmap | 0.199s |

mmap 加载相较 read 加载明显降低启动恢复耗时。

---

## 8.2 AOF 追加日志

AOF 记录每一条写命令，适合高可靠恢复。

支持两种模式：

| 模式     | 说明                |
| ------ | ----------------- |
| always | 每条写命令立即刷盘，高可靠     |
| no     | io_uring 异步刷盘，高性能 |

AOF 保存的是原始 RESP 命令，因此天然支持：

```text
SET
HSET
RSET
SKSET
VSET
EXPIRE
SETEX
```

当系统重启时，AOF 通过重放 RESP 命令恢复数据。

---

## 8.3 持久化性能

测试命令：

```bash
redis-benchmark -h 127.0.0.1 -p 8888 -n 1000000 -c 200 -d 128 -t SET,GET -q
```

| 操作      |            无持久化 |   AOF(io_uring) |        AOF(fwrite) |          Redis |
| ------- | --------------: | --------------: | -----------------: | -------------: |
| SET/GET | 112422 / 120889 | 111333 / 119161 | 101122 / 115526.80 | 108049 / 99980 |
| PING    |          175642 |       161008.09 |             158647 |         169121 |

---

## 8.4 BGSAVE 性能

测试命令：

```bash
redis-benchmark -h 127.0.0.1 -p 8888 -n 1000000 -c 100 -d 128 -t SET -q
```

| 测试类型  | BGSAVE 间隔 | 写入 QPS |
| ----- | --------: | -----: |
| 低频快照  |  每 100 万条 | 115821 |
| 中低频快照 |   每 10 万条 | 112485 |
| 中频快照  |    每 1 万条 | 109265 |
| 高频快照  |    每 1 千条 | 105898 |

---

# 九、主从复制

KVStore 支持全量同步与增量同步。

---

## 9.1 全量同步

全量同步流程：

```text
从节点发起 SYNC
  ↓
主节点生成 RDB 快照
  ↓
主节点发送 RDB 文件
  ↓
从节点加载 RDB
  ↓
进入增量同步阶段
```

全量同步支持 sendfile 与 RDMA 方案。

| 模式       |          速率 |
| -------- | ----------: |
| sendfile | 190.86 MB/s |
| RDMA     |    134 MB/s |

---

## 9.2 增量同步

增量同步负责实时同步写命令：

```text
SET / DEL / EXPIRE / SETEX
RSET / HSET / SKSET
VSET
```

主节点执行写命令后，将完整 RESP 写命令同步到从节点，从节点重放命令并保持只读。

---

## 9.3 复制性能影响

测试命令：

```bash
redis-benchmark -h 127.0.0.1 -p 8888 -n 1000000 -c 200 -d 128 -t SET -q
```

| 操作  |  关闭同步 |  开启同步 | Redis |
| --- | ----: | ----: | ----: |
| SET | 65923 | 64316 | 63019 |

开启同步后仍保持较高写入吞吐。

---

# 十、Pipeline 性能

测试条件：

```bash
redis-benchmark -h 127.0.0.1 -p 8888 \
  -n 1000000 -c 200 -d 128 -t SET -q -P <batch>
```

| Batch Size | Redis QPS | KVStore QPS | QPS 比值 | Redis p50(ms) | KVStore p50(ms) | 延迟优势               |
| ---------: | --------: | ----------: | -----: | ------------: | --------------: | ------------------ |
|         10 |   821,693 |     851,789 | 1.037x |         1.727 |           1.207 | KVStore 低 0.520 ms |
|         20 | 1,053,741 |   1,658,375 | 1.574x |         3.135 |           1.255 | KVStore 低 1.880 ms |
|         40 | 1,336,898 |   2,352,941 | 1.760x |         5.295 |           2.695 | KVStore 低 2.600 ms |
|         80 | 1,414,427 |   2,369,668 | 1.675x |        10.343 |           4.543 | KVStore 低 5.800 ms |
|        160 | 1,385,042 |   2,680,965 | 1.936x |        12.887 |           9.519 | KVStore 低 3.368 ms |

在 batch=160 时，KVStore QPS 达到 **268.10 万**，约为 Redis **138.50 万 QPS** 的 **1.936 倍**。

---

# 十一、大 Key 与二进制安全

KVStore 基于 RESP 长度前缀协议：

```text
$len
data
```

因此支持：

* value 中包含空格；
* value 中包含换行；
* 二进制数据；
* 超大 key / value；
* 大模型长回答；
* 向量字符串。

这使 VectorKV 能够存储较长的大模型回答内容。

---

# 十二、过期机制

KVStore 支持过期时间机制：

```text
SETEX key seconds value
EXPIRE key seconds
TTL key
```

过期策略：

* 惰性删除；
* 定期扫描；
* AOF 同步过期命令；
* 主从复制同步过期命令。

---

# 十三、内存池

项目实现了不定长内存池，用于降低高并发场景下频繁 `malloc/free` 的开销。

设计特点：

| 机制       | 说明                  |
| -------- | ------------------- |
| 小对象      | 从 block 中分配         |
| 大对象      | 独立分配                |
| 默认 block | 256MB               |
| 目标       | 降低碎片、提高 QPS、提升内存稳定性 |

---

# 十四、性能指标汇总

| 能力                 | 指标                            |
| ------------------ | ----------------------------- |
| Reactor / NtyCo    | 支持百万级并发连接                     |
| RDB mmap 加载        | 100 万数据加载 0.199s              |
| AOF io_uring       | SET/GET 约 111333 / 119161 QPS |
| Pipeline batch=160 | 268.10 万 QPS                  |
| Pipeline 对比 Redis  | 最高 1.936x                     |
| 主从同步 SET           | 开启同步 57316 QPS                |
| 全量同步 sendfile      | 190.86 MB/s                   |
| 全量同步 RDMA          | 134 MB/s                      |

---

# 十五、典型使用场景

AICacheDB 适合以下场景：

* 大模型问答系统本地缓存；
* 企业知识库问答缓存；
* FAQ 智能问答缓存；
* 重复问题高频出现的客服系统；
* 私有化 AI 助手系统；
* 需要降低大模型 token 成本的应用；
* 需要 Redis 协议兼容和向量缓存能力的轻量数据库场景。

---

# 十六、项目目录示例

```text
AICacheDB/
├── ai-chat-backend/        # HTTP 接入层
├── ai-chat-service/        # AI 问答调度服务
├── keywords-filter/        # 敏感词 / 关键词过滤服务
├── openai-api-proxy/       # OpenAI-compatible API Proxy
├── tokenizer/              # Token 统计服务
├── kvstore/                # VectorKV 存储内核
│   ├── kvs_array.c
│   ├── kvs_rbtree.c
│   ├── kvs_hash.c
│   ├── kvs_skiplist.c
│   ├── kvs_vector.c
│   ├── kvs_command.c
│   ├── kvs_persistence.c
│   ├── xdp/
│   └── Persistence/
└── docs/
```

---

# 十七、版本信息

```text
Project Name : AICacheDB
Description  : 面向大模型问答系统的本地语义缓存数据库
Version      : v1.0
Maintainer   : 独立负责人
Period       : 2025/12 - 至今
Repository   : 
```

---



## License
