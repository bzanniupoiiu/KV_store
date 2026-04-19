#include "kvstore.h"
#include <sys/stat.h>
#include <unistd.h>
#include <time.h>
#include <sys/types.h>
#include <sys/wait.h>
#include <sys/mman.h>
#include <sys/eventfd.h>
#include <liburing.h>
#include <pthread.h>
#include <errno.h>
#include <fcntl.h>
#include <semaphore.h>
#include <stdatomic.h>

// 新增：io_uring 写请求结构
typedef struct aof_write_req {
    struct io_uring_sqe *sqe;
    int len;
    off_t offset;
    char data[];
} aof_write_req_t;

// ---------- io_uring 相关（仅 no 模式使用）----------
static struct io_uring g_uring;
static int g_aof_fd = -1;
static off_t g_aof_offset = 0;
static int g_uring_eventfd = -1;

// ---------- always 模式的 FILE* ----------
static FILE *aof_fp = NULL;

// ---------- 加载标志 ----------
static int loading_aof = 0;




// 无锁环形缓冲区结构（SPSC）
typedef struct aof_ring {
    char **slots;                   // 指向命令数据的指针数组
    size_t *lens;                   // 每条命令的长度
    size_t capacity;
    atomic_size_t write_idx;        // 生产者写位置
    atomic_size_t read_idx;         // 消费者读位置
    sem_t empty_sem;                // 空槽位数信号量
    sem_t filled_sem;               // 已填充槽位数信号量
    int stop;
    pthread_t thread;
    int sync_mode;                  // 0: no (io_uring), 2: always (同步写)
} aof_ring_t;

static aof_ring_t g_aof_ring = {0};

// ---------- 存储引擎外部变量 ----------
#if ENABLE_ARRAY
extern kvs_array_t global_array;
#endif
#if ENABLE_RBTREE
extern kvs_rbtree_t global_rbtree;
#endif
#if ENABLE_HASH
extern kvs_hash_t global_hash;
#endif
#if ENABLE_SKIPLIST
extern kvs_skiplist_t global_skiplist;
#endif

#define AOF_FILE "./Persistence/kvstore.aof"
#define FULL_RDB_FILE "./Persistence/kvstore.rdb"

enum {
    TYPE_ARRAY = 1,
    TYPE_RBTREE = 2,
    TYPE_HASH = 3,
    TYPE_SKIPLIST = 4
};

static int persistence_mode = 2;  // 0:无, 1:RDB, 2:AOF

// ---------- RDB 相关函数（保持不变）----------
static void rdb_write_kv_pair(FILE *fp, int type, const char *key, const char *value, long long expire_ms) {
    int keylen = strlen(key);
    int valuelen = strlen(value);
    fwrite(&type, sizeof(char), 1, fp);
    fwrite(&expire_ms, sizeof(long long), 1, fp);
    fwrite(&keylen, sizeof(int), 1, fp);
    fwrite(key, 1, keylen, fp);
    fwrite(&valuelen, sizeof(int), 1, fp);
    fwrite(value, 1, valuelen, fp);
}

static void rdb_save_rbtree_node(rbtree_node *node, FILE *fp, int type) {
    if (node == global_rbtree.nil) return;
    rdb_save_rbtree_node(node->left, fp, type);
    rdb_write_kv_pair(fp, type, node->key, node->value, node->expire_ms);
    rdb_save_rbtree_node(node->right, fp, type);
}

static int rdb_save_to_fp(FILE *fp) {
    if (!fp) return -1;
#if ENABLE_ARRAY
    for (int i = 0; i < global_array.total; i++) {
        kvs_array_item_t *item = &global_array.table[i];
        if (item->key) {
            rdb_write_kv_pair(fp, TYPE_ARRAY, item->key, item->value, item->expire_ms);
        }
    }
#endif
#if ENABLE_RBTREE
    rdb_save_rbtree_node(global_rbtree.root, fp, TYPE_RBTREE);
#endif
#if ENABLE_HASH
    for (int i = 0; i < global_hash.max_slots; i++) {
        hashnode_t *node = global_hash.nodes[i];
        while (node) {
            rdb_write_kv_pair(fp, TYPE_HASH, node->key, node->value, node->expire_ms);
            node = node->next;
        }
    }
#endif
#if ENABLE_SKIPLIST
    skiplist_node_t *node = global_skiplist.header->forward[0];
    while (node) {
        rdb_write_kv_pair(fp, TYPE_SKIPLIST, node->key, node->value, node->expire_ms);
        node = node->forward[0];
    }
#endif
    return 0;
}

int rdb_save_to_file(const char *filename) {
    FILE *fp = fopen(filename, "wb");
    if (!fp) return -1;
    int ret = rdb_save_to_fp(fp);
    fclose(fp);
    return ret;
}

int rdb_load_files(void) {
    int fd = open(FULL_RDB_FILE, O_RDONLY);
    if (fd < 0) return 0;

    struct stat st;
    if (fstat(fd, &st) != 0 || st.st_size == 0) {
        close(fd);
        return 0;
    }

    char *map = mmap(NULL, st.st_size, PROT_READ, MAP_PRIVATE | MAP_POPULATE, fd, 0);
    close(fd);
    if (map == MAP_FAILED) return -1;

    char *ptr = map, *end = map + st.st_size;
    char *key_buf = NULL, *val_buf = NULL;
    size_t key_cap = 0, val_cap = 0;

    while (ptr < end) {
        if (ptr + 1 + sizeof(long long) > end) break;
        char type = *ptr++;
        long long expire_ms;
        memcpy(&expire_ms, ptr, sizeof(long long));
        ptr += sizeof(long long);

        if (ptr + sizeof(int) > end) break;
        int keylen;
        memcpy(&keylen, ptr, sizeof(int));
        ptr += sizeof(int);
        if (keylen < 0 || ptr + keylen > end) break;
        char *key = ptr;
        ptr += keylen;

        if (ptr + sizeof(int) > end) break;
        int valuelen;
        memcpy(&valuelen, ptr, sizeof(int));
        ptr += sizeof(int);
        if (valuelen < 0 || ptr + valuelen > end) break;
        char *value = ptr;
        ptr += valuelen;

        if (keylen + 1 > key_cap) {
            if (key_buf) kvs_free(key_buf);
            key_buf = kvs_malloc(keylen + 1);
            if (!key_buf) break;
            key_cap = keylen + 1;
        }
        if (valuelen + 1 > val_cap) {
            if (val_buf) kvs_free(val_buf);
            val_buf = kvs_malloc(valuelen + 1);
            if (!val_buf) break;
            val_cap = valuelen + 1;
        }
        memcpy(key_buf, key, keylen);
        key_buf[keylen] = '\0';
        memcpy(val_buf, value, valuelen);
        val_buf[valuelen] = '\0';

        switch (type) {
#if ENABLE_ARRAY
            case TYPE_ARRAY:
                kvs_array_set(&global_array, key_buf, val_buf, expire_ms);
                break;
#endif
#if ENABLE_RBTREE
            case TYPE_RBTREE:
                kvs_rbtree_set(&global_rbtree, key_buf, val_buf, expire_ms);
                break;
#endif
#if ENABLE_HASH
            case TYPE_HASH:
                kvs_hash_set(&global_hash, key_buf, val_buf, expire_ms);
                break;
#endif
#if ENABLE_SKIPLIST
            case TYPE_SKIPLIST:
                kvs_skiplist_set(&global_skiplist, key_buf, val_buf, expire_ms);
                break;
#endif
            default:
                fprintf(stderr, "Unknown RDB type %d\n", type);
                break;
        }
    }

    if (key_buf) kvs_free(key_buf);
    if (val_buf) kvs_free(val_buf);
    munmap(map, st.st_size);
    return 0;
}




// ---------- AOF 后台工作线程（统一处理 always 和 no 模式）----------
static void *aof_worker(void *arg) {
    aof_ring_t *ring = &g_aof_ring;

    if (ring->sync_mode == 2) {
        aof_fp = fopen(AOF_FILE, "a");
        if (!aof_fp) {
            fprintf(stderr, "AOF always worker: failed to open file\n");
            return NULL;
        }
        setbuf(aof_fp, NULL);
    }

    // 批量提交相关变量（仅 no 模式使用）
    #define MAX_BATCH 256
    struct io_uring_sqe *sqe_batch[MAX_BATCH];
    aof_write_req_t *req_batch[MAX_BATCH];
    int batch_count = 0;

    while (!ring->stop) {
        // 1. 非阻塞地尽可能多地收集命令
        while (batch_count < MAX_BATCH) {
            if (sem_trywait(&ring->filled_sem) != 0) {
                break;  // 队列空，退出收集循环
            }
            if (ring->stop) break;

            size_t idx = atomic_fetch_add(&ring->read_idx, 1) & (ring->capacity - 1);
            char *data = ring->slots[idx];
            size_t len = ring->lens[idx];
            if (!data) {
                sem_post(&ring->empty_sem);
                continue;
            }

            // 对于 always 模式，直接处理（保持原逻辑）
            if (ring->sync_mode == 2) {
                fwrite(data, 1, len, aof_fp);
                fflush(aof_fp);
                fsync(fileno(aof_fp));
                kvs_free(data);
                ring->slots[idx] = NULL;
                ring->lens[idx] = 0;
                sem_post(&ring->empty_sem);
                continue;
            }


            // no 模式：为这个命令分配请求结构
            aof_write_req_t *req = (aof_write_req_t*)malloc(sizeof(aof_write_req_t) + len);
            if (!req) {
                printf("// 分配失败，降级同步写\n");
                // 分配失败，降级同步写
                ssize_t n = pwrite(g_aof_fd, data, len,
                                   __sync_fetch_and_add(&g_aof_offset, len));
                (void)n;
                kvs_free(data);
                ring->slots[idx] = NULL;
                ring->lens[idx] = 0;
                sem_post(&ring->empty_sem);
                continue;
            }
            memcpy(req->data, data, len);
            req->len = len;
            req->offset = __sync_fetch_and_add(&g_aof_offset, len);
            req->sqe = NULL;

            // 获取 SQE
            struct io_uring_sqe *sqe = io_uring_get_sqe(&g_uring);
            if (!sqe) {
                printf("// SQE 不足，降级同步写\n");
                ssize_t n = pwrite(g_aof_fd, data, len, req->offset);
                (void)n;
                free(req);
                kvs_free(data);
                ring->slots[idx] = NULL;
                ring->lens[idx] = 0;
                sem_post(&ring->empty_sem);
                continue;
            }

            // 准备写操作
            io_uring_prep_write(sqe, g_aof_fd, req->data, len, req->offset);
            io_uring_sqe_set_data(sqe, req);
            sqe_batch[batch_count] = sqe;
            req_batch[batch_count] = req;
            batch_count++;

            // 清理环形缓冲区槽位并释放原数据
            ring->slots[idx] = NULL;
            ring->lens[idx] = 0;
            sem_post(&ring->empty_sem);
            kvs_free(data);
        }

        // 2. 如果有收集到的请求，批量提交
        if (batch_count > 0) {
            int ret = io_uring_submit(&g_uring);
            if (ret < 0) {
                fprintf(stderr, "io_uring_submit error: %d\n", ret);
                // 提交失败，需要手动释放所有 req 并降级
                for (int i = 0; i < batch_count; i++) {
                    aof_write_req_t *req = req_batch[i];
                    ssize_t n = pwrite(g_aof_fd, req->data, req->len, req->offset);
                    (void)n;
                    free(req);
                }
            } else if (ret != batch_count) {
                fprintf(stderr, "io_uring_submit only submitted %d/%d\n", ret, batch_count);
                // 部分提交失败，未提交的 req 需要降级处理
                for (int i = ret; i < batch_count; i++) {
                    aof_write_req_t *req = req_batch[i];
                    ssize_t n = pwrite(g_aof_fd, req->data, req->len, req->offset);
                    (void)n;
                    free(req);
                }
            }
            batch_count = 0;
        }

        if (batch_count == 0 && !ring->stop) {
            sem_wait(&ring->filled_sem);   // 替代原来的 timedwait
        }
    }




    // 退出前提交剩余请求
    if (batch_count > 0) {
        io_uring_submit(&g_uring);
        // 注意：提交后 req 会在完成回调中释放，这里不需要额外释放
    }

    if (aof_fp) {
        fclose(aof_fp);
        aof_fp = NULL;
    }
    return NULL;
}
// ---------- AOF 加载（mmap）----------
static int aof_load_file(void) {
    FILE *fp = fopen(AOF_FILE, "rb");
    if (!fp) return 0;

    fseek(fp, 0, SEEK_END);
    long file_size = ftell(fp);
    fseek(fp, 0, SEEK_SET);

    int fd = fileno(fp);
    char *map = mmap(NULL, file_size, PROT_READ, MAP_PRIVATE, fd, 0);
    if (map == MAP_FAILED) {
        fclose(fp);
        return -1;
    }

    loading_aof = 1;
    char *ptr = map;
    char *end = map + file_size;
    char *resp = NULL;

    while (ptr < end) {
        size_t cmd_len;
        int ret = resp_parse_one_command(ptr, end - ptr, &cmd_len);
        if (ret <= 0) break;
        kvs_protocol(-1, ptr, cmd_len, &resp);
        if (resp) {
            kvs_free(resp);
            resp = NULL;
        }
        ptr += cmd_len;
    }

    loading_aof = 0;
    munmap(map, file_size);
    fclose(fp);
    return 0;
}

// ---------- 公共 API ----------
int kvs_persistence_get_eventfd(void) {
    if (g_config.appendfsync == 2) return -1;
    return g_uring_eventfd;
}

void kvs_persistence_process_completions(void) {
    if (g_config.appendfsync == 2) return;
    struct io_uring_cqe *cqe;
    unsigned head;
    unsigned count = 0;
    io_uring_for_each_cqe(&g_uring, head, cqe) {
        count++;
        aof_write_req_t *req = (aof_write_req_t *)cqe->user_data;
        if (cqe->res < 0) {
            fprintf(stderr, "AOF write error: %d\n", cqe->res);
        }
        kvs_free(req);
    }
    io_uring_cq_advance(&g_uring, count);
    uint64_t val;
    read(g_uring_eventfd, &val, sizeof(val));
}

int kvs_persistence_init(void) {
    mkdir("./Persistence", 0755);
    if (!g_config.appendonly) return 0;//是否开启aof

    // persistence_mode = 2;
    int mode = g_config.appendfsync;  // 0=no, 2=always

    // 初始化环形缓冲区
    aof_ring_t *ring = &g_aof_ring;
    ring->capacity = AOF_RING_CAPACITY;//65536
    ring->slots = (char **)kvs_malloc(sizeof(char *) * ring->capacity);
    ring->lens = (size_t *)kvs_malloc(sizeof(size_t) * ring->capacity);
    if (!ring->slots || !ring->lens) {
        fprintf(stderr, "Failed to allocate AOF ring buffer\n");
        return -1;
    }
    memset(ring->slots, 0, sizeof(char *) * ring->capacity);
    memset(ring->lens, 0, sizeof(size_t) * ring->capacity);
    atomic_init(&ring->write_idx, 0);//声明为原子变量
    atomic_init(&ring->read_idx, 0);
    sem_init(&ring->empty_sem, 0, ring->capacity);//全空
    sem_init(&ring->filled_sem, 0, 0);//没有满的
    ring->stop = 0;//stop=1代表需要停止了
    ring->sync_mode = mode;

    if (mode == 2) {
        // always 模式：创建后台线程，不使用 io_uring
        if (pthread_create(&ring->thread, NULL, aof_worker, NULL) != 0) {
            perror("pthread_create always");
            return -1;
        }
    } else {
        // no 模式：初始化 io_uring + 后台线程
        if (io_uring_queue_init(MAX_BATCH, &g_uring, 0) < 0) {
            perror("io_uring_queue_init");
            return -1;
        }
        g_uring_eventfd = eventfd(0, EFD_NONBLOCK | EFD_CLOEXEC);
        if (g_uring_eventfd < 0) {
            io_uring_queue_exit(&g_uring);
            return -1;
        }
        if (io_uring_register_eventfd(&g_uring, g_uring_eventfd) < 0) {
            close(g_uring_eventfd);
            io_uring_queue_exit(&g_uring);
            return -1;
        }
        g_aof_fd = open(AOF_FILE, O_WRONLY | O_CREAT | O_APPEND, 0644);
        if (g_aof_fd < 0) {
            close(g_uring_eventfd);
            io_uring_queue_exit(&g_uring);
            return -1;
        }
        g_aof_offset = lseek(g_aof_fd, 0, SEEK_END);

        if (pthread_create(&ring->thread, NULL, aof_worker, NULL) != 0) {
            perror("pthread_create no");
            return -1;
        }
    }
    return 0;
}

void kvs_persistence_close(void) {
    aof_ring_t *ring = &g_aof_ring;
    if (!g_config.appendonly) return;

    // 通知工作线程停止
    ring->stop = 1;
    // 唤醒可能阻塞在 sem_wait 的线程
    sem_post(&ring->filled_sem);
    pthread_join(ring->thread, NULL);

    // 清理环形缓冲区
    for (size_t i = 0; i < ring->capacity; i++) {
        if (ring->slots[i]) {
            kvs_free(ring->slots[i]);
        }
    }
    kvs_free(ring->slots);
    kvs_free(ring->lens);
    sem_destroy(&ring->empty_sem);
    sem_destroy(&ring->filled_sem);

    if (aof_fp) fclose(aof_fp);
    if (g_aof_fd >= 0) close(g_aof_fd);
    if (g_uring_eventfd >= 0) close(g_uring_eventfd);
    io_uring_queue_exit(&g_uring);
}

int kvs_persistence_is_loading(void) {
    return loading_aof;
}

int kvs_persistence_append(const char *cmd, int len) {
    if (loading_aof) return 0;
    if (!g_config.appendonly) return 0;

    aof_ring_t *ring = &g_aof_ring;

    // 等待空槽位
    if (sem_wait(&ring->empty_sem) != 0) {
        return -1;   // 信号量出错
    }
    if (ring->stop) {
        sem_post(&ring->empty_sem);
        return -1;
    }

    // 分配内存并拷贝命令
    char *data = (char *)kvs_malloc(len);
    if (!data) {
        sem_post(&ring->empty_sem);
        return -1;
    }
    memcpy(data, cmd, len);

    // 获取写位置
    size_t idx = atomic_fetch_add(&ring->write_idx, 1) % ring->capacity;
    // 存入槽位（理论上该位置应为空，因为 empty_sem 保证了有空间）
    ring->slots[idx] = data;
    ring->lens[idx] = len;

    // 增加填充槽位信号量，唤醒消费者
    sem_post(&ring->filled_sem);
    return 0;
}

int kvs_persistence_bgsave(void) {
    pid_t pid = fork();
    if (pid < 0) {
        return -1;
    } else if (pid == 0) {
        int ret = rdb_save_to_file(FULL_RDB_FILE);
        _exit(ret == 0 ? 0 : 1);
    } else {
        return 0;
    }
}

int kvs_persistence_load(void) {
    if (persistence_mode == 2) {
        aof_load_file();
    }
    else if (persistence_mode == 1)
    {
        rdb_load_files();
    }
    return 0;
}