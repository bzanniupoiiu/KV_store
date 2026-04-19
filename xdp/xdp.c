#include <stdio.h>
#include <signal.h>
#include <string.h>
#include <arpa/inet.h>
#include <unistd.h>
#include <fcntl.h>
#include <errno.h>
#include <bpf/libbpf.h>
#include <net/if.h>
#include <linux/if_link.h>
#include <sys/time.h>
#include "xdp.skel.h"
#include "xdp.h"

#define SLAVE_IP   "192.168.32.130"
#define SLAVE_PORT 8000


static volatile int running = 1;

/* ===== WAL 队列（环形缓冲区） ===== */
#define MAX_WAL 100000
#define MAX_CMD_LEN 4096

struct wal_entry {
    int len;
    char data[MAX_CMD_LEN];
};

struct wal_queue {
    struct wal_entry buf[MAX_WAL];
    int head, tail;
};

static struct wal_queue wal;

/* ===== 从机连接 ===== */
static int slave_fd = -1;
static int syncing = 0;          // 1: 缓冲模式, 0: 直接转发模式

/* ===== 信号处理 ===== */
static void sig_handler(int sig) {
    running = 0;
}

/* ===== WAL 入队 ===== */
static void wal_push(const char *data, int len) {
    int next = (wal.tail + 1) % MAX_WAL;
    if (next == wal.head) {
        fprintf(stderr, "WAL full, dropping command\n");
        return;
    }
    struct wal_entry *e = &wal.buf[wal.tail];
    e->len = len < MAX_CMD_LEN ? len : MAX_CMD_LEN;
    memcpy(e->data, data, e->len);
    wal.tail = next;
}

/* ===== 发送数据到从机（带简单重试） ===== */
static int send_to_slave(const char *data, int len) {
    if (slave_fd < 0) return -1;
    int sent = 0;
    while (sent < len) {
        int n = send(slave_fd, data + sent, len - sent, MSG_NOSIGNAL);
        if (n <= 0) {
            if (errno == EINTR) continue;
            close(slave_fd);
            slave_fd = -1;
            return -1;
        }
        sent += n;
    }
    return 0;
}

/* ===== 连接从机（根据源 IP 和固定复制端口） ===== */
static int connect_slave()
{
    if (slave_fd >= 0) {
        close(slave_fd);
        slave_fd = -1;
    }

    struct timeval start;
    gettimeofday(&start, NULL);
    const int timeout_ms = 1000;        // 5秒超时
    const int retry_interval_ms = 100;  // 重试间隔 100ms

    while (1) {
        int fd = socket(AF_INET, SOCK_STREAM, 0);
        if (fd < 0) {
            perror("socket");
            return -1;
        }

        struct sockaddr_in addr;
        memset(&addr, 0, sizeof(addr));
        addr.sin_family = AF_INET;
        addr.sin_port = htons(SLAVE_PORT);
        if (inet_pton(AF_INET, SLAVE_IP, &addr.sin_addr) <= 0) {
            perror("inet_pton");
            close(fd);
            return -1;
        }

        if (connect(fd, (struct sockaddr*)&addr, sizeof(addr)) == 0) {
            slave_fd = fd;
            printf("[SYNC] connected to slave %s:%d\n", SLAVE_IP, SLAVE_PORT);
            return 0;
        }

        close(fd);  // 连接失败，关闭套接字

        struct timeval now;
        gettimeofday(&now, NULL);
        long elapsed_ms = (now.tv_sec - start.tv_sec) * 1000 +
                          (now.tv_usec - start.tv_usec) / 1000;
        if (elapsed_ms >= timeout_ms) {
            fprintf(stderr, "[SYNC] failed to connect to slave %s:%d within %d ms\n",
                    SLAVE_IP, SLAVE_PORT, timeout_ms);
            return -1;
        }

        usleep(retry_interval_ms * 1000);  // 等待后重试
    }
}

/* ===== 解析 RESP 命令的第一个参数（命令名） ===== */
static int get_command_name(const char *payload, int len, char *out, int out_len) {
    // 格式: *<argc>\r\n$<len>\r\n<cmd>\r\n...
    if (len < 4 || payload[0] != '*') return -1;
    const char *p = payload + 1;
    // 跳过 argc 数字
    while (p < payload + len && *p >= '0' && *p <= '9') p++;
    if (p >= payload + len || *p != '\r') return -1;
    p += 2;  // skip \r\n
    if (p >= payload + len || *p != '$') return -1;
    p++;
    int bulk_len = 0;
    while (p < payload + len && *p >= '0' && *p <= '9') {
        bulk_len = bulk_len * 10 + (*p - '0');
        p++;
    }
    if (p >= payload + len || *p != '\r') return -1;
    p += 2;
    if (p + bulk_len + 2 > payload + len) return -1;
    int copy_len = bulk_len < out_len - 1 ? bulk_len : out_len - 1;
    memcpy(out, p, copy_len);
    out[copy_len] = '\0';
    return 0;
}

/* ===== 判断是否为写命令 ===== */
static int is_write_command(const char *cmd) {
    const char *write_cmds[] = {
        "SET", "RSET", "HSET", "SKSET",
        "DEL", "RDEL", "HDEL", "SKDEL",
        "MOD", "RMOD", "HMOD", "SKMOD",
        "EXPIRE", "REXPIRE", "HEXPIRE", "SKEXPIRE",
        "SETEX", "RSETEX", "HSETEX", "SKSETEX","PING",
        NULL
    };
    for (int i = 0; write_cmds[i]; i++) {
        if (strcasecmp(cmd, write_cmds[i]) == 0)
            return 1;
    }
    return 0;
}

/* ===== 事件处理（BPF ringbuf 回调） ===== */
static int handle_event(void *ctx, void *data, size_t len) {
    struct event *e = (struct event *)data;
    char cmd_name[64];

    // 提取命令名
    if (get_command_name(e->payload, e->payload_len, cmd_name, sizeof(cmd_name)) != 0) {
        // 无法解析，忽略
        return 0;
    }

    // 处理 SYNC 命令
    if (strcmp(cmd_name, "SYNC") == 0) {
        printf("[CTRL] SYNC from %s:%d\n",
               inet_ntoa(*(struct in_addr*)&e->saddr), ntohs(e->sport));
        if (connect_slave() == 0) {
            // 清空队列，进入缓冲模式
            wal.head = wal.tail = 0;
            syncing = 1;
        }
        return 0;
    }

    // 处理 FINSYNC 命令
    if (strcmp(cmd_name, "FINSYNC") == 0) {
        printf("[CTRL] FINSYNC, flushing WAL (%d commands)\n",
               (wal.tail - wal.head + MAX_WAL) % MAX_WAL);
        // 发送队列中所有命令
        while (wal.head != wal.tail) {
            struct wal_entry *e = &wal.buf[wal.head];
            if (send_to_slave(e->data, e->len) != 0) {
                fprintf(stderr, "Failed to send command during FINSYNC\n");
                break;
            }
            wal.head = (wal.head + 1) % MAX_WAL;
        }
        syncing = 0;
        return 0;
    }

    // 非控制命令：只处理写命令
    if (!is_write_command(cmd_name)) {
        // 读命令忽略
        return 0;
    }

    // 写命令处理
    if (syncing) {
        // 缓冲模式：入队
        wal_push(e->payload, e->payload_len);
    } else if (slave_fd >= 0) {
        // 直接转发模式
        send_to_slave(e->payload, e->payload_len);
    } else {
        // 没有从机连接，丢弃（或记录）
        fprintf(stderr, "No slave connection, dropping command: %s\n", cmd_name);
    }
    return 0;
}

/* ===== 主函数 ===== */
int main() {
    struct xdp_bpf *skel;
    struct ring_buffer *rb;

    signal(SIGINT, sig_handler);

    // 初始化队列
    memset(&wal, 0, sizeof(wal));

    // 加载 BPF 程序
    skel = xdp_bpf__open_and_load();
    if (!skel) {
        fprintf(stderr, "Failed to open/load BPF skeleton\n");
        return 1;
    }

    // 附加到网卡（示例：lo 和 ens33）
    const char *ifs[] = {"lo", "ens33"};
    for (int i = 0; i < 2; i++) {
        int ifindex = if_nametoindex(ifs[i]);
        if (ifindex == 0) continue;
        if (bpf_xdp_attach(ifindex,
                           bpf_program__fd(skel->progs.xdp_filter),
                           XDP_FLAGS_SKB_MODE, NULL) != 0) {
            fprintf(stderr, "Failed to attach XDP to %s\n", ifs[i]);
        } else {
            printf("[+] Attached XDP to %s\n", ifs[i]);
        }
    }

    // 创建 ring_buffer 消费者
    rb = ring_buffer__new(bpf_map__fd(skel->maps.events), handle_event, NULL, NULL);
    if (!rb) {
        fprintf(stderr, "Failed to create ring buffer\n");
        goto cleanup;
    }

    printf("[*] XDP forwarder running, waiting for commands...\n");
    while (running) {
        ring_buffer__poll(rb, 100);
    }

    ring_buffer__free(rb);
cleanup:
    xdp_bpf__destroy(skel);
    if (slave_fd >= 0) close(slave_fd);
    return 0;
}