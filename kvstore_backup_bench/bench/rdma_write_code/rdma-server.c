#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <arpa/inet.h>
#include <rdma/rdma_cma.h>
#include <sys/time.h>

#include "rdma.h"

/*
 * server 是 RDMA_WRITE 的接收端。
 * 它不会落盘，只会分配一块用户态内存 remote_buffer。
 * client 通过 RDMA_WRITE 直接把文件内容写入这块用户态内存。
 */

static int disconnected = 0;
static char *remote_buffer = NULL;
static struct ibv_mr *remote_mr = NULL;
static uint64_t total_size = 0;
static uint64_t expected_checksum = 0;
static char file_name[FILE_NAME_SIZE] = {0};
static double rdma_start_sec = 0.0;

static double now_sec(void)
{
    struct timeval tv;
    gettimeofday(&tv, NULL);
    return (double)tv.tv_sec + (double)tv.tv_usec / 1000000.0;
}

static void send_mr_info(conn_manger_t *conn)
{
    ctrl_msg_t *msg = (ctrl_msg_t *)conn->send_buffer;
    memset(msg, 0, sizeof(*msg));
    msg->magic = MSG_MAGIC;
    msg->type = MSG_MR_INFO;
    msg->total_size = total_size;
    msg->remote_addr = (uint64_t)(uintptr_t)remote_buffer;
    msg->rkey = remote_mr->rkey;

    printf("[server] SEND MR_INFO: remote_addr=0x%llx rkey=%u size=%llu\n",
           (unsigned long long)msg->remote_addr,
           msg->rkey,
           (unsigned long long)msg->total_size);
    fflush(stdout);

    rdma_start_sec = now_sec();
    post_send(conn);
}

static void send_ack(conn_manger_t *conn, uint64_t actual_checksum)
{
    ctrl_msg_t *msg = (ctrl_msg_t *)conn->send_buffer;
    memset(msg, 0, sizeof(*msg));
    msg->magic = MSG_MAGIC;
    msg->type = MSG_ACK;
    msg->total_size = total_size;
    msg->checksum = actual_checksum;

    post_send(conn);
}

static void on_completion_server(struct ibv_wc *wc)
{
    conn_manger_t *conn = (conn_manger_t *)wc->wr_id;

    if (wc->status != IBV_WC_SUCCESS) {
        if (disconnected) {
            printf("[server] Client disconnected.\n");
        } else {
            fprintf(stderr, "[server] Work completion error: %s\n",
                    ibv_wc_status_str(wc->status));
        }
        return;
    }

    if (wc->opcode == IBV_WC_RECV) {
        ctrl_msg_t *msg = (ctrl_msg_t *)conn->recv_buffer;

        if (msg->magic != MSG_MAGIC) {
            fprintf(stderr, "[server] bad magic: 0x%x\n", msg->magic);
            rdma_disconnect(conn->cm_id);
            return;
        }

        if (msg->type == MSG_META) {
            total_size = msg->total_size;
            expected_checksum = msg->checksum;
            snprintf(file_name, sizeof(file_name), "%s", msg->file_name);

            printf("[server] RECV META: file=%s size=%llu checksum=0x%llx\n",
                   file_name,
                   (unsigned long long)total_size,
                   (unsigned long long)expected_checksum);

            remote_buffer = (char *)alloc_user_buffer((size_t)total_size);
            remote_mr = ibv_reg_mr(conn->pd,
                                   remote_buffer,
                                   (size_t)total_size,
                                   IBV_ACCESS_LOCAL_WRITE | IBV_ACCESS_REMOTE_WRITE);
            if (!remote_mr) {
                perror("ibv_reg_mr remote_buffer failed");
                rdma_disconnect(conn->cm_id);
                return;
            }

            printf("[server] user memory allocated: addr=%p size=%llu\n",
                   remote_buffer,
                   (unsigned long long)total_size);

            send_mr_info(conn);

            /*
             * 继续贴 recv，等待 client 在全部 RDMA_WRITE 完成后发 DONE。
             */
            post_recv(conn);
            return;
        }

        if (msg->type == MSG_DONE) {
            /*
             * 完成机制：
             * client 会等所有 RDMA_WRITE completion 到达后，才通过 SEND 发 DONE。
             * RC QP 保证同一 QP 上 RDMA_WRITE 在 DONE 前完成并对本端内存可见。
             */
            uint64_t actual_checksum = fnv1a64(remote_buffer, (size_t)total_size);
            printf("[server] RECV DONE: file=%s size=%llu\n",
                   file_name,
                   (unsigned long long)total_size);
            printf("[server] checksum actual=0x%llx expected=0x%llx %s\n",
                   (unsigned long long)actual_checksum,
                   (unsigned long long)expected_checksum,
                   actual_checksum == expected_checksum ? "OK" : "MISMATCH");

            print_progress("server", total_size, total_size);
            if (rdma_start_sec > 0.0) {
                double elapsed = now_sec() - rdma_start_sec;
                printf("rdma_server bytes=%llu seconds=%.6f MBps=%.2f\n",
                       (unsigned long long)total_size,
                       elapsed,
                       elapsed > 0.0 ? (double)total_size / 1024.0 / 1024.0 / elapsed : 0.0);
                fflush(stdout);
            }
            send_ack(conn, actual_checksum);
            return;
        }

        fprintf(stderr, "[server] unknown msg type: %u\n", msg->type);
        rdma_disconnect(conn->cm_id);
    }
}

static void on_connection_request(struct rdma_cm_id *cm_id)
{
    initialize_connection(cm_id, on_completion_server);

    struct rdma_conn_param conn_param;
    memset(&conn_param, 0, sizeof(conn_param));

    if (rdma_accept(cm_id, &conn_param) != 0) {
        perror("rdma_accept failed");
        exit(-1);
    }
}

static void on_connect_established(struct rdma_cm_id *cm_id)
{
    conn_manger_t *conn = cm_id->context;

    /*
     * 先贴一个 recv，等待 client 发送 META。
     */
    if (post_recv(conn) != 0) {
        rdma_disconnect(cm_id);
        return;
    }
}

// ./rdma-server 192.168.32.139 2001
int main(int argc, char *argv[])
{
    if (argc != 3) {
        printf("Usage: %s <server_ip> <server_port>\n", argv[0]);
        return -1;
    }

    struct rdma_event_channel *eventchannel = rdma_create_event_channel();
    struct rdma_cm_id *cm_id;

    if (rdma_create_id(eventchannel, &cm_id, NULL, RDMA_PS_TCP) != 0) {
        perror("rdma_create_id failed");
        return -1;
    }

    struct sockaddr_in server_addr;
    memset(&server_addr, 0, sizeof(server_addr));
    server_addr.sin_family = AF_INET;
    server_addr.sin_port = htons(atoi(argv[2]));
    server_addr.sin_addr.s_addr = inet_addr(argv[1]);

    if (rdma_bind_addr(cm_id, (struct sockaddr *)&server_addr) != 0) {
        perror("rdma_bind_addr failed");
        return -1;
    }

    if (rdma_listen(cm_id, 10) != 0) {
        perror("rdma_listen failed");
        return -1;
    }

    printf("[server] listening on %s:%s\n", argv[1], argv[2]);

    struct rdma_cm_event *event;
    while (rdma_get_cm_event(eventchannel, &event) == 0) {
        if (event->event == RDMA_CM_EVENT_CONNECT_REQUEST) {
            on_connection_request(event->id);
        } else if (event->event == RDMA_CM_EVENT_ESTABLISHED) {
            printf("[server] connection established\n");
            on_connect_established(event->id);
        } else if (event->event == RDMA_CM_EVENT_DISCONNECTED) {
            disconnected = 1;
            if (remote_mr)
                ibv_dereg_mr(remote_mr);
            free(remote_buffer);
            destory_connection(event->id);
            printf("[server] disconnected\n");
        }
        rdma_ack_cm_event(event);
    }

    return 0;
}
