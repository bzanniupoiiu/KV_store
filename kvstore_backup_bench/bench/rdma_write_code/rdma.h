#ifndef __RDMA_WRITE_H__
#define __RDMA_WRITE_H__

#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <pthread.h>
#include <unistd.h>
#include <arpa/inet.h>
#include <rdma/rdma_cma.h>

#define BUFFER_SIZE       (1024 * 1024)   // 1MB chunk: 减少 WR 数量，避免 64KB 串行 completion 拖慢吞吐
#define WRITE_WINDOW      128             // 对齐 ib_write_bw tx-depth，让 QP 始终保持足够在途 WRITE
#define SIGNAL_INTERVAL   64              // 每 64 个 WRITE 只产生 1 个 completion，进一步降低 CQ 压力
#define RDMA_VERBOSE_PROGRESS 0           // benchmark 默认关闭进度打印，避免 stdout 干扰吞吐
#define FILE_NAME_SIZE    256
#define MSG_MAGIC         0x57524954u

#define MSG_META          1   // client -> server: 文件名、大小、checksum
#define MSG_MR_INFO       2   // server -> client: remote_addr + rkey
#define MSG_DONE          3   // client -> server: RDMA_WRITE 全部完成
#define MSG_ACK           4   // server -> client: 校验完成

#define WR_RECV           1
#define WR_SEND           2
#define WR_WRITE          3

typedef struct {
    uint32_t magic;
    uint32_t type;
    uint64_t total_size;
    uint64_t checksum;
    uint64_t remote_addr;
    uint32_t rkey;
    uint32_t name_len;
    char file_name[FILE_NAME_SIZE];
} ctrl_msg_t;

typedef struct conn_manger {
    char *recv_buffer;
    char *send_buffer;
    struct ibv_mr *recv_mr;
    struct ibv_mr *send_mr;
    struct ibv_pd *pd;
    struct ibv_cq *cq;
    struct ibv_comp_channel *channel;
    struct ibv_qp *qp;
    struct rdma_cm_id *cm_id;
} conn_manger_t;

typedef void (*on_completion_t)(struct ibv_wc *wc);

typedef struct cq_params {
    struct ibv_comp_channel *channel;
    on_completion_t on_complete;
} cq_params_t;

static inline char *get_inet_addr_str(struct rdma_cm_id *cm_id)
{
    struct sockaddr_in *addr_in = (struct sockaddr_in *)rdma_get_peer_addr(cm_id);
    return inet_ntoa(addr_in->sin_addr);
}

static inline const char *rdma_basename(const char *path)
{
    const char *p = strrchr(path, '/');
    return p ? p + 1 : path;
}

static inline uint64_t fnv1a64_update(uint64_t h, const void *data, size_t len)
{
    const unsigned char *p = (const unsigned char *)data;
    for (size_t i = 0; i < len; i++) {
        h ^= p[i];
        h *= 1099511628211ull;
    }
    return h;
}

static inline uint64_t fnv1a64(const void *data, size_t len)
{
    return fnv1a64_update(1469598103934665603ull, data, len);
}

static inline void print_progress(const char *role, uint64_t done, uint64_t total)
{
#if RDMA_VERBOSE_PROGRESS
    double pct = total == 0 ? 100.0 : (double)done * 100.0 / (double)total;
    printf("[%s] progress: %llu/%llu bytes (%.2f%%)\n",
           role,
           (unsigned long long)done,
           (unsigned long long)total,
           pct);
    fflush(stdout);
#else
    (void)role;
    (void)done;
    (void)total;
#endif
}

static inline void *alloc_user_buffer(size_t size) //按内存页对齐”的用户态内存，并把这块内存清零，然后返回这块内存的地址
{
    void *ptr = NULL;
    long page_size = sysconf(_SC_PAGESIZE);
    if (page_size <= 0)
        page_size = 4096;

    if (posix_memalign(&ptr, (size_t)page_size, size ? size : 1) != 0) {
        perror("posix_memalign");
        exit(-1);
    }
    memset(ptr, 0, size ? size : 1);
    return ptr;
}

static inline char *read_file_to_memory(const char *path, uint64_t *size_out,
                                 uint64_t *checksum_out)
{
    FILE *fp = fopen(path, "rb");
    if (!fp) {
        perror("fopen input file");
        exit(-1);
    }

    if (fseek(fp, 0, SEEK_END) != 0) {
        perror("fseek");
        exit(-1);
    }
    long long size = ftell(fp);
    if (size < 0) {
        perror("ftell");
        exit(-1);
    }
    rewind(fp);

    char *buffer = (char *)alloc_user_buffer((size_t)size);
    uint64_t checksum = 1469598103934665603ull;
    uint64_t offset = 0;

    while (offset < (uint64_t)size) {
        size_t want = ((uint64_t)size - offset) > BUFFER_SIZE ?
                      BUFFER_SIZE : (size_t)((uint64_t)size - offset);
        size_t n = fread(buffer + offset, 1, want, fp);
        if (n != want) {
            perror("fread");
            exit(-1);
        }
        checksum = fnv1a64_update(checksum, buffer + offset, n);
        offset += n;
    }

    fclose(fp);
    *size_out = (uint64_t)size;
    *checksum_out = checksum;
    return buffer;
}

// wc --> completion queue poller
static inline void *cq_poller(void *arg)
{
    struct ibv_wc wc[10];
    struct ibv_cq *cq;
    void *ctx = NULL;
    cq_params_t *params = (cq_params_t *)arg;
    struct ibv_comp_channel *channel = params->channel;
    on_completion_t on_complete = params->on_complete;
    free(params);

    while (1) {
        if (ibv_get_cq_event(channel, &cq, &ctx) != 0)
            continue;

        ibv_ack_cq_events(cq, 1);
        ibv_req_notify_cq(cq, 0);

        int n;
        while ((n = ibv_poll_cq(cq, 10, wc)) > 0) {
            for (int i = 0; i < n; i++) {
                on_complete(&wc[i]);
            }
        }
    }
    return NULL;
}

static inline void destory_connection(struct rdma_cm_id *cm_id)
{
    conn_manger_t *conn_manger = (conn_manger_t *)cm_id->context;
    if (!conn_manger)
        return;

    rdma_destroy_qp(cm_id);

    ibv_dereg_mr(conn_manger->recv_mr);
    ibv_dereg_mr(conn_manger->send_mr);

    if (conn_manger->cq)
        ibv_destroy_cq(conn_manger->cq);
    if (conn_manger->channel)
        ibv_destroy_comp_channel(conn_manger->channel);
    if (conn_manger->pd)
        ibv_dealloc_pd(conn_manger->pd);

    free(conn_manger->recv_buffer);
    free(conn_manger->send_buffer);

    rdma_destroy_id(cm_id);
    free(conn_manger);
}

static inline void initialize_connection(struct rdma_cm_id *cm_id, on_completion_t on_complete)
{
    struct ibv_pd *pd = ibv_alloc_pd(cm_id->verbs);
    if (!pd) {
        perror("ibv_alloc_pd failed");
        exit(-1);
    }

    struct ibv_comp_channel *channel = ibv_create_comp_channel(cm_id->verbs);
    if (!channel) {
        perror("ibv_create_comp_channel failed");
        exit(-1);
    }

    struct ibv_cq *cq = ibv_create_cq(cm_id->verbs, 8192, NULL, channel, 0);
    if (!cq) {
        perror("ibv_create_cq failed");
        exit(-1);
    }

    if (ibv_req_notify_cq(cq, 0) != 0) {
        perror("ibv_req_notify_cq failed");
        exit(-1);
    }

    cq_params_t *params = malloc(sizeof(cq_params_t));
    params->channel = channel;
    params->on_complete = on_complete;

    pthread_t cq_poller_thread;
    pthread_create(&cq_poller_thread, NULL, cq_poller, params);
    pthread_detach(cq_poller_thread);

    struct ibv_qp_init_attr qp_attr;
    memset(&qp_attr, 0, sizeof(qp_attr));
    qp_attr.send_cq = cq;
    qp_attr.recv_cq = cq;
    qp_attr.qp_type = IBV_QPT_RC;
    qp_attr.cap.max_send_wr = 8192;
    qp_attr.cap.max_recv_wr = 8192;
    qp_attr.cap.max_send_sge = 1;
    qp_attr.cap.max_recv_sge = 1;

    if (rdma_create_qp(cm_id, pd, &qp_attr) != 0) {
        perror("rdma_create_qp failed");
        exit(-1);
    }

    conn_manger_t *conn_manger = (conn_manger_t *)malloc(sizeof(conn_manger_t));
    memset(conn_manger, 0, sizeof(*conn_manger));
    conn_manger->qp = cm_id->qp;
    conn_manger->cm_id = cm_id;
    conn_manger->pd = pd;
    conn_manger->cq = cq;
    conn_manger->channel = channel;
    conn_manger->recv_buffer = (char *)alloc_user_buffer(sizeof(ctrl_msg_t));
    conn_manger->send_buffer = (char *)alloc_user_buffer(sizeof(ctrl_msg_t));

    conn_manger->recv_mr = ibv_reg_mr(pd,
                                      conn_manger->recv_buffer,
                                      sizeof(ctrl_msg_t),
                                      IBV_ACCESS_LOCAL_WRITE);

    conn_manger->send_mr = ibv_reg_mr(pd,
                                      conn_manger->send_buffer,
                                      sizeof(ctrl_msg_t),
                                      IBV_ACCESS_LOCAL_WRITE);

    if (!conn_manger->recv_mr || !conn_manger->send_mr) {
        perror("ibv_reg_mr failed");
        exit(-1);
    }

    cm_id->context = conn_manger;
}

// SEND/RECV control message
static inline int post_send(conn_manger_t *conn_manger)
{
    struct ibv_sge sge;
    memset(&sge, 0, sizeof(sge));
    sge.addr = (uintptr_t)conn_manger->send_buffer;
    sge.length = sizeof(ctrl_msg_t);
    sge.lkey = conn_manger->send_mr->lkey;

    struct ibv_send_wr send_wr, *bad_send_wr = NULL;
    memset(&send_wr, 0, sizeof(send_wr));
    send_wr.wr_id = (uintptr_t)conn_manger;
    send_wr.opcode = IBV_WR_SEND;
    send_wr.send_flags = IBV_SEND_SIGNALED;
    send_wr.sg_list = &sge;
    send_wr.num_sge = 1;

    if (ibv_post_send(conn_manger->qp, &send_wr, &bad_send_wr)) {
        perror("ibv_post_send failed");
        rdma_disconnect(conn_manger->cm_id);
        return -1;
    }
    return 0;
}

static inline int post_recv(conn_manger_t *conn_manger)
{
    memset(conn_manger->recv_buffer, 0, sizeof(ctrl_msg_t));

    struct ibv_sge sge;
    memset(&sge, 0, sizeof(sge));
    sge.addr = (uintptr_t)conn_manger->recv_buffer;
    sge.length = sizeof(ctrl_msg_t);
    sge.lkey = conn_manger->recv_mr->lkey;

    struct ibv_recv_wr recv_wr, *bad_recv_wr = NULL;
    memset(&recv_wr, 0, sizeof(recv_wr));
    recv_wr.wr_id = (uintptr_t)conn_manger;
    recv_wr.sg_list = &sge;
    recv_wr.num_sge = 1;

    if (ibv_post_recv(conn_manger->qp, &recv_wr, &bad_recv_wr)) {
        perror("ibv_post_recv failed");
        rdma_disconnect(conn_manger->cm_id);
        return -1;
    }
    return 0;
}

static inline int post_rdma_write(conn_manger_t *conn_manger,
                           struct ibv_mr *local_mr,
                           char *local_base,
                           uint64_t local_offset,
                           uint64_t remote_addr,
                           uint32_t rkey,
                           uint32_t length,
                           uint64_t wr_id,
                           int signaled)
{
    struct ibv_sge sge;
    memset(&sge, 0, sizeof(sge));
    sge.addr = (uintptr_t)(local_base + local_offset);
    sge.length = length;
    sge.lkey = local_mr->lkey;

    struct ibv_send_wr wr, *bad_wr = NULL;
    memset(&wr, 0, sizeof(wr));
    wr.wr_id = (uintptr_t)wr_id;
    wr.opcode = IBV_WR_RDMA_WRITE;
    wr.send_flags = signaled ? IBV_SEND_SIGNALED : 0;
    wr.sg_list = &sge;
    wr.num_sge = 1;
    wr.wr.rdma.remote_addr = remote_addr + local_offset;
    wr.wr.rdma.rkey = rkey;

    if (ibv_post_send(conn_manger->qp, &wr, &bad_wr)) {
        perror("ibv_post_send RDMA_WRITE failed");
        rdma_disconnect(conn_manger->cm_id);
        return -1;
    }
    return 0;
}

#endif
