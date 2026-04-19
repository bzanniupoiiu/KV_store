
---

# KVStore 高性能键值存储系统

KVStore 是一个**基于 C 语言实现的高性能键值存储系统**，支持多种网络模型、存储引擎、持久化机制与主从复制，兼容 **Redis RESP 协议**，可直接使用 `redis-cli` 访问。

---

## 项目特性

* **网络模型**：EPOLL Reactor / NtyCo 协程 / io_uring
* **存储引擎**：Array / RBTree / Hash / SkipList
* **协议兼容**：Redis RESP
* **持久化**：RDB + AOF
* **功能特性**：主从复制 / Pipeline / 过期时间
* **数据支持**：大 Key / Binary Value
* **内存优化**：不定长内存池

---

## 编译与运行

### 环境依赖

| 组件    | 要求                 |
| ----- | ------------------ |
| Linux | ≥ 5.1（支持 io_uring） |
| GCC   | C11                |
| make  | 构建工具               |
| NtyCo | 已内置                |

### 获取与编译

```bash
git clone http://gitlab.0voice.com/raoyipeng24/9.1-kvstore.git --recursive
cd 9.1-kvstore
make clean && make
```

### 运行

```bash
./bin/kvstore -c kvstore.conf
```

客户端：

```bash
redis-cli -h 127.0.0.1 -p 8888
```

---

## 网络模型

| 模型       | 技术       | 特点        |
| -------- | -------- | --------- |
| Reactor  | epoll    | 成熟稳定      |
| Proactor | io_uring | 内核异步，高性能  |
| NtyCo    | 协程       | 同步编程，开发友好 |

> Reactor 与 NtyCo 实测支持 **百万级并发连接**

---

## 存储引擎

| 引擎       | 结构   | 复杂度      | 场景   |
| -------- | ---- | -------- | ---- |
| Array    | 动态数组 | O(n)     | 小数据  |
| RBTree   | 红黑树  | O(log n) | 有序   |
| Hash     | 哈希表  | O(1)     | 高并发  |
| SkipList | 跳表   | O(log n) | 有序集合 |

### 引擎测试

```bash
./bin/kvstore -c kvstore.conf
./test/test_engine 127.0.0.1 8888
```

覆盖操作：SET / GET / MOD / EXIST / DEL / EXPIRE / TTL / SETEX
总操作量：**36 万次**
输出 `engine all tests passed!` 表示通过。

---

## 持久化

KVStore 支持 **RDB + AOF 混合持久化**。

### RDB

* fork 子进程生成快照（不阻塞）
* mmap 加速加载

### AOF

* **always**：每次写入立即刷盘（高可靠）
* **no**：io_uring 异步刷盘（高性能）

### AOF性能对比（100w 数据）

测试命令 redis-benchmark -h 127.0.0.1 -p 8888 -n 1000000 -c 200 -d 128 -t SET,GET -q

| 操作 | 无持久化 | AOF(io_uring) | AOF(fwrite) |Redis| 
|--------|---------|---------|----------|----------|
| SET/GET| 100887/102375 | 80088/102627 |  85418/76693   | 81566/92919    | 
| PING   | 102387  |  96103 | 92593  |  95850   |


### BGSAVE 测试： redis-benchmark -h 127.0.0.1 -p 8888 -n 1000000 -c 100 -d 128 -t SET -q

| 测试类型 | BGSAVE间隔 | 写入QPS |  
|---------|-----------|---------|
| 低频快照 | 每100万条 | 130770 |   
| 中低频快照 | 每10万条 | 130361 |   
| 中频快照 | 每1万条 | 104679 |   
| 高频快照 | 每1千条 | 90950 |   
| redis |     | 123304  |   



### RDB 加载

| 模式   | 耗时         |
| ---- | ---------- |
| read | 0.577s     |
| mmap | **0.199s** |

---

## 内存池

不定长内存池：

* 小对象走 block，大对象独立分配
* 减少 malloc/free
* 降低碎片

默认 block：**256MB**

> 高并发下内存更稳定，QPS 更高（优于 malloc / jemalloc）

---

# 主从复制

支持**全量 + 增量同步**

## 全量同步（初次）

流程：

1. 主节点生成 RDB
2. 建立 RDMA 连接
3. 从节点加载数据

| 模式   | 速率         |
| ---- | ---------- |
| sendfile | 190.86 MB/s     |
| rdma  | 134 MB/s |

## 增量同步（实时）

* 写命令实时同步（SET / DEL / EXPIRE 等）
* 从节点只读

### 性能影响
redis-benchmark -h 127.0.0.1 -p 8888 -n 1000000 -c 200 -d 128 -t SET -q

| 操作   | 关闭同步  | 开启同步  |redis|
| ---- | ----- | ----- |------|
| SET  | 59923 | 57316 | 63019|

---

## Pipeline 性能

测试：100 万次 SET


测试条件：1,000,000 次 SET 命令，不同批量大小（Pipeline），使用 `redis-benchmark` 测试。

| Batch Size | Redis QPS | KVStore QPS | QPS 比值 (KVStore/Redis) | Redis p50 (ms) | KVStore p50 (ms) | 延迟优势 |
|-----------|-----------|-------------|---------------------------|----------------|------------------|-----------|
| 1          | 80,802    | 84,168      | 1.042x (+4.2%)            | 0.183          | 0.207            | Redis 低 0.024 ms |
| 10         | 606,428   | 816,327     | **1.346x (+34.6%)**       | 0.375          | 0.263            | KVStore 低 0.112 ms |
| 20         | 1,059,322 | 1,231,527   | **1.163x (+16.3%)**       | 0.399          | 0.431            | Redis 低 0.032 ms |
| 40         | 1,517,451 | 1,572,327   | 1.036x (+3.6%)            | 0.615          | 0.511            | KVStore 低 0.104 ms |
| 80         | 1,156,069 |	1,712,328	|1.481x (+48.1%)	|2.967	|1.063	|KVStore 低 1.904 ms |
| 160        | 1,410,437 | 1,275,510   | 0.904x (-9.6%)            | 4.295          | 1.943            | KVStore 低 2.352 ms |





---

# 大 Key / 二进制支持

基于 RESP 长度前缀：

```
$len
data
```

支持：

* 二进制数据
* 空格 / 换行
* 超大 Key / Value

仅受**内存限制**

---

# 过期机制

* 惰性删除 + 定期扫描
* 自动同步 AOF 与从节点

---



---

**版本**：v2.0
**更新时间**：2026-03-13
**项目地址**：
[http://gitlab.0voice.com/raoyipeng24/9.1-kvstore](http://gitlab.0voice.com/raoyipeng24/9.1-kvstore)

---

