#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <arpa/inet.h>
#include <rdma/rdma_cma.h>
#include <sys/time.h>

#include "rdma.h"

/*
 * client 是 RDMA_WRITE 的发送端。
 * 它先把本机文件完整读到用户态内存 file_buffer，
 * 然后通过 SEND/RECV 获取 server 的 remote_addr/rkey，
 * 最后用 RDMA_WRITE 直接写对端用户态内存。
 */

typedef struct client_context {
    char *file_buffer;
    struct ibv_mr *file_mr;
    uint64_t file_size;
    uint64_t checksum;
    uint64_t current_offset;
    uint64_t total_writes;
    uint64_t completed_writes;
    uint64_t pending_signal_writes;
    int in_flight;
    int done_sent;
    uint64_t remote_addr;
    uint32_t rkey;
    const char *file_path;
    conn_manger_t *conn_manger;
} client_ctx_t;

static int disconnected = 0;
static int client_done = 0;
static double rdma_start_sec = 0.0;
static client_ctx_t g_client_ctx;

static double now_sec(void)
{
    struct timeval tv;
    gettimeofday(&tv, NULL);
    return (double)tv.tv_sec + (double)tv.tv_usec / 1000000.0;
}

static void send_meta(client_ctx_t *ctx)
{
    conn_manger_t *conn = ctx->conn_manger;
    ctrl_msg_t *msg = (ctrl_msg_t *)conn->send_buffer;

    memset(msg, 0, sizeof(*msg));
    msg->magic = MSG_MAGIC;
    msg->type = MSG_META;
    msg->total_size = ctx->file_size;
    msg->checksum = ctx->checksum;
    snprintf(msg->file_name, sizeof(msg->file_name), "%s",
             rdma_basename(ctx->file_path));
    msg->name_len = strlen(msg->file_name);

    printf("[client] SEND META: file=%s size=%llu checksum=0x%llx\n",
           msg->file_name,
           (unsigned long long)msg->total_size,
           (unsigned long long)msg->checksum);

    post_send(conn);
}

static void send_done(client_ctx_t *ctx)
{
    conn_manger_t *conn = ctx->conn_manger;
    ctrl_msg_t *msg = (ctrl_msg_t *)conn->send_buffer;

    memset(msg, 0, sizeof(*msg));
    msg->magic = MSG_MAGIC;
    msg->type = MSG_DONE;
    msg->total_size = ctx->file_size;
    msg->checksum = ctx->checksum;

    printf("[client] SEND DONE: all RDMA_WRITE completed\n");
    post_send(conn);
}

static void send_done_once(client_ctx_t *ctx)
{
    double elapsed;

    if (ctx->done_sent) {
        return;
    }
    ctx->done_sent = 1;

    /*
     * 只有所有 RDMA_WRITE 的本地 completion 都返回后，才发送 DONE。
     * 这保证 server 收到 DONE 时，前面的 RDMA_WRITE 已经按 RC QP 顺序可见。
     */
    elapsed = now_sec() - rdma_start_sec;
    printf("rdma_client bytes=%llu seconds=%.6f MBps=%.2f\n",
           (unsigned long long)ctx->file_size,
           elapsed,
           elapsed > 0.0 ? (double)ctx->file_size / 1024.0 / 1024.0 / elapsed : 0.0);
    fflush(stdout);
    send_done(ctx);
}

static void post_rdma_window(client_ctx_t *ctx)
{
    while (ctx->current_offset < ctx->file_size && ctx->in_flight < WRITE_WINDOW) {
        uint32_t len = (uint32_t)((ctx->file_size - ctx->current_offset) > BUFFER_SIZE ?
                                 BUFFER_SIZE : (ctx->file_size - ctx->current_offset));
        uint64_t writes_in_signal;
        int force_signal;

        ctx->pending_signal_writes++;
        force_signal = (ctx->pending_signal_writes >= SIGNAL_INTERVAL) ||
                       (ctx->current_offset + len >= ctx->file_size);
        writes_in_signal = force_signal ? ctx->pending_signal_writes : 0;

        if (post_rdma_write(ctx->conn_manger,
                            ctx->file_mr,
                            ctx->file_buffer,
                            ctx->current_offset,
                            ctx->remote_addr,
                            ctx->rkey,
                            len,
                            writes_in_signal,
                            force_signal) != 0) {
            return;
        }

        ctx->current_offset += len;
        ctx->in_flight++;
        if (force_signal) {
            ctx->pending_signal_writes = 0;
        }
        if (ctx->current_offset == ctx->file_size ||
            (ctx->current_offset % (64ULL * 1024ULL * 1024ULL)) == 0) {
            print_progress("client-posted", ctx->current_offset, ctx->file_size);
        }
    }

    if (ctx->completed_writes >= ctx->total_writes) {
        send_done_once(ctx);
    }
}

static void on_completion_client(struct ibv_wc *wc)
{
    conn_manger_t *conn = (conn_manger_t *)wc->wr_id;

    if (wc->status != IBV_WC_SUCCESS) {
        if (disconnected)
            return;
        fprintf(stderr, "[client] Work completion error: %s\n",
                ibv_wc_status_str(wc->status));
        return;
    }

    if (wc->opcode == IBV_WC_RECV) {
        ctrl_msg_t *msg = (ctrl_msg_t *)conn->recv_buffer;

        if (msg->magic != MSG_MAGIC) {
            fprintf(stderr, "[client] bad magic: 0x%x\n", msg->magic);
            rdma_disconnect(conn->cm_id);
            return;
        }

        if (msg->type == MSG_MR_INFO) {
            g_client_ctx.remote_addr = msg->remote_addr;
            g_client_ctx.rkey = msg->rkey;

            printf("[client] RECV MR_INFO: remote_addr=0x%llx rkey=%u size=%llu\n",
                   (unsigned long long)g_client_ctx.remote_addr,
                   g_client_ctx.rkey,
                   (unsigned long long)msg->total_size);

            /*
             * 先贴 recv，等待最后 server 发 ACK。
             * 然后开始 RDMA_WRITE 数据面。
             */
            post_recv(conn);
            rdma_start_sec = now_sec();
            post_rdma_window(&g_client_ctx);
            return;
        }

        if (msg->type == MSG_ACK) {
            if (!client_done) {
                client_done = 1;
                printf("[client] RECV ACK: server checksum=0x%llx %s\n",
                       (unsigned long long)msg->checksum,
                       msg->checksum == g_client_ctx.checksum ? "OK" : "MISMATCH");
                double elapsed = now_sec() - rdma_start_sec;
                printf("rdma_client bytes=%llu seconds=%.6f MBps=%.2f\n",
                       (unsigned long long)g_client_ctx.file_size,
                       elapsed,
                       elapsed > 0.0 ? (double)g_client_ctx.file_size / 1024.0 / 1024.0 / elapsed : 0.0);
                rdma_disconnect(conn->cm_id);
            }
            return;
        }

        fprintf(stderr, "[client] unknown msg type: %u\n", msg->type);
        rdma_disconnect(conn->cm_id);
        return;
    }

    if (wc->opcode == IBV_WC_RDMA_WRITE) {
        /*
         * 为降低 CQ 压力，只有每 SIGNAL_INTERVAL 个 WRITE 才请求一次 completion。
         * wr_id 保存本次 completion 覆盖了多少个连续 WRITE。
         */
        uint64_t done_writes = (uint64_t)wc->wr_id;
        if (done_writes == 0) {
            done_writes = 1;
        }
        if (g_client_ctx.in_flight >= (int)done_writes) {
            g_client_ctx.in_flight -= (int)done_writes;
        } else {
            g_client_ctx.in_flight = 0;
        }
        g_client_ctx.completed_writes += done_writes;
        if (g_client_ctx.completed_writes > g_client_ctx.total_writes) {
            g_client_ctx.completed_writes = g_client_ctx.total_writes;
        }
        if (g_client_ctx.completed_writes == g_client_ctx.total_writes ||
            (g_client_ctx.completed_writes % 64ULL) == 0) {
            uint64_t done_bytes = g_client_ctx.completed_writes * (uint64_t)BUFFER_SIZE;
            if (done_bytes > g_client_ctx.file_size) {
                done_bytes = g_client_ctx.file_size;
            }
            print_progress("client-done", done_bytes, g_client_ctx.file_size);
        }
        post_rdma_window(&g_client_ctx);
        return;
    }
}

static void on_connect_established(struct rdma_cm_id *cm_id)
{
    printf("[client] Connection established with %s\n", get_inet_addr_str(cm_id));

    uint64_t file_size = 0;
    uint64_t checksum = 0;
    char *file_buffer = read_file_to_memory(g_client_ctx.file_path, &file_size, &checksum);

    g_client_ctx.file_buffer = file_buffer;
    g_client_ctx.file_size = file_size;
    g_client_ctx.checksum = checksum;
    g_client_ctx.current_offset = 0;
    g_client_ctx.total_writes = (file_size + BUFFER_SIZE - 1) / BUFFER_SIZE;
    g_client_ctx.completed_writes = 0;
    g_client_ctx.pending_signal_writes = 0;
    g_client_ctx.in_flight = 0;
    g_client_ctx.done_sent = 0;
    g_client_ctx.conn_manger = (conn_manger_t *)cm_id->context;

    g_client_ctx.file_mr = ibv_reg_mr(g_client_ctx.conn_manger->pd,
                                      g_client_ctx.file_buffer,
                                      (size_t)g_client_ctx.file_size,
                                      IBV_ACCESS_LOCAL_WRITE);
    if (!g_client_ctx.file_mr) {
        perror("ibv_reg_mr file_buffer failed");
        rdma_disconnect(cm_id);
        return;
    }

    printf("[client] file loaded into user memory: %s size=%llu checksum=0x%llx\n",
           g_client_ctx.file_path,
           (unsigned long long)g_client_ctx.file_size,
           (unsigned long long)g_client_ctx.checksum);

    /*
     * 贴 recv 等 server 回 MR_INFO，然后发送 META。
     */
    post_recv(g_client_ctx.conn_manger);
    send_meta(&g_client_ctx);
}

// ./rdma-client 192.168.32.139 2001 ./big_file
int main(int argc, char *argv[])
{
    if (argc != 4) {
        printf("Usage: %s <server_ip> <server_port> <file_path>\n", argv[0]);
        return -1;
    }

    g_client_ctx.file_path = argv[3];

    struct rdma_event_channel *eventchannel = rdma_create_event_channel();
    struct rdma_cm_id *cm_id;
    if (rdma_create_id(eventchannel, &cm_id, NULL, RDMA_PS_TCP) != 0) {
        perror("rdma_create_id failed");
        return -1;
    }

    struct sockaddr_in client_addr;
    memset(&client_addr, 0, sizeof(client_addr));
    client_addr.sin_family = AF_INET;
    client_addr.sin_port = htons(atoi(argv[2]));
    client_addr.sin_addr.s_addr = inet_addr(argv[1]);

    if (rdma_resolve_addr(cm_id, NULL, (struct sockaddr *)&client_addr, 2000) != 0) {
        perror("rdma_resolve_addr failed");
        return -1;
    }

    struct rdma_cm_event *event;
    while (rdma_get_cm_event(eventchannel, &event) == 0) {
        switch (event->event) {
            case RDMA_CM_EVENT_ADDR_RESOLVED:
                if (rdma_resolve_route(cm_id, 2000) != 0) {
                    perror("rdma_resolve_route failed");
                    return -1;
                }
                break;
            case RDMA_CM_EVENT_ROUTE_RESOLVED:
                initialize_connection(cm_id, on_completion_client);
                if (rdma_connect(cm_id, NULL) != 0) {
                    perror("rdma_connect failed");
                    return -1;
                }
                break;
            case RDMA_CM_EVENT_ESTABLISHED:
                on_connect_established(event->id);
                break;
            case RDMA_CM_EVENT_DISCONNECTED:
                if (!disconnected) {
                    disconnected = 1;
                    printf("[client] disconnected.\n");
                    if (g_client_ctx.file_mr)
                        ibv_dereg_mr(g_client_ctx.file_mr);
                    free(g_client_ctx.file_buffer);
                    destory_connection(event->id);
                }
                rdma_ack_cm_event(event);
                return 0;
            default:
                printf("[client] Unhandled event: %d\n", event->event);
                break;
        }
        rdma_ack_cm_event(event);
    }

    return 0;
}
