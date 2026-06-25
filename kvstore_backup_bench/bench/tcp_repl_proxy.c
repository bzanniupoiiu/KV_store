#include <arpa/inet.h>
#include <errno.h>
#include <netinet/in.h>
#include <pthread.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/socket.h>
#include <unistd.h>

#define MAX_CMD (8 * 1024 * 1024)

typedef struct {
    int client_fd;
    char master_ip[64];
    int master_port;
    char slave_ip[64];
    int slave_port;
} worker_arg_t;

static int connect_to(const char *ip, int port)
{
    int fd = socket(AF_INET, SOCK_STREAM, 0);
    struct sockaddr_in addr;
    if (fd < 0) {
        return -1;
    }
    memset(&addr, 0, sizeof(addr));
    addr.sin_family = AF_INET;
    addr.sin_port = htons((uint16_t)port);
    inet_pton(AF_INET, ip, &addr.sin_addr);
    if (connect(fd, (struct sockaddr *)&addr, sizeof(addr)) != 0) {
        close(fd);
        return -1;
    }
    return fd;
}

static int send_all(int fd, const char *buf, int len)
{
    int sent = 0;
    while (sent < len) {
        ssize_t n = send(fd, buf + sent, (size_t)(len - sent), MSG_NOSIGNAL);
        if (n < 0) {
            if (errno == EINTR) {
                continue;
            }
            return -1;
        }
        if (n == 0) {
            return -1;
        }
        sent += (int)n;
    }
    return 0;
}

static int recv_line(int fd, char *buf, int cap)
{
    int nread = 0;
    while (nread < cap - 1) {
        ssize_t n = recv(fd, buf + nread, 1, 0);
        if (n <= 0) {
            return -1;
        }
        nread += (int)n;
        if (buf[nread - 1] == '\n') {
            buf[nread] = '\0';
            return nread;
        }
    }
    return -1;
}

static int parse_int_line(const char *line)
{
    return atoi(line + 1);
}

static int read_resp_command(int fd, char **out, int *out_len, char *cmd_name, int cmd_cap)
{
    char line[128];
    char *buf;
    int argc;
    int off = 0;

    if (recv_line(fd, line, sizeof(line)) <= 0 || line[0] != '*') {
        return -1;
    }
    argc = parse_int_line(line);
    if (argc <= 0 || argc > 1024) {
        return -1;
    }

    buf = (char *)malloc(MAX_CMD);
    if (!buf) {
        return -1;
    }
    off += snprintf(buf + off, MAX_CMD - off, "%s", line);
    cmd_name[0] = '\0';

    for (int i = 0; i < argc; i++) {
        int bulk_len;
        if (recv_line(fd, line, sizeof(line)) <= 0 || line[0] != '$') {
            free(buf);
            return -1;
        }
        bulk_len = parse_int_line(line);
        if (bulk_len < 0 || off + (int)strlen(line) + bulk_len + 2 >= MAX_CMD) {
            free(buf);
            return -1;
        }
        off += snprintf(buf + off, MAX_CMD - off, "%s", line);
        if (recv(fd, buf + off, (size_t)bulk_len, MSG_WAITALL) != bulk_len) {
            free(buf);
            return -1;
        }
        if (i == 0) {
            int copy = bulk_len < cmd_cap - 1 ? bulk_len : cmd_cap - 1;
            memcpy(cmd_name, buf + off, (size_t)copy);
            cmd_name[copy] = '\0';
        }
        off += bulk_len;
        if (recv(fd, buf + off, 2, MSG_WAITALL) != 2) {
            free(buf);
            return -1;
        }
        off += 2;
    }

    *out = buf;
    *out_len = off;
    return 0;
}

static int relay_response(int src_fd, int dst_fd)
{
    char buf[4096];
    ssize_t n = recv(src_fd, buf, sizeof(buf), 0);
    if (n <= 0) {
        return -1;
    }
    return send_all(dst_fd, buf, (int)n);
}

static int discard_response(int fd)
{
    char buf[4096];
    ssize_t n = recv(fd, buf, sizeof(buf), 0);
    return n > 0 ? 0 : -1;
}

static void *worker(void *arg)
{
    worker_arg_t *wa = (worker_arg_t *)arg;
    int master_fd = connect_to(wa->master_ip, wa->master_port);
    int slave_fd = connect_to(wa->slave_ip, wa->slave_port);
    int client_fd = wa->client_fd;

    if (master_fd < 0 || slave_fd < 0) {
        close(client_fd);
        if (master_fd >= 0) close(master_fd);
        if (slave_fd >= 0) close(slave_fd);
        free(wa);
        return NULL;
    }

    while (1) {
        char *cmd = NULL;
        char name[64];
        int cmd_len = 0;
        if (read_resp_command(client_fd, &cmd, &cmd_len, name, sizeof(name)) != 0) {
            break;
        }
        if (send_all(master_fd, cmd, cmd_len) != 0) {
            free(cmd);
            break;
        }
        if (send_all(slave_fd, cmd, cmd_len) != 0 || discard_response(slave_fd) != 0) {
            free(cmd);
            break;
        }
        free(cmd);
        if (relay_response(master_fd, client_fd) != 0) {
            break;
        }
    }

    close(client_fd);
    close(master_fd);
    close(slave_fd);
    free(wa);
    return NULL;
}

int main(int argc, char **argv)
{
    int listen_fd;
    int one = 1;
    struct sockaddr_in addr;

    if (argc != 7) {
        fprintf(stderr, "Usage: %s <listen_port> <master_ip> <master_port> <slave_ip> <slave_port> <bind_ip>\n", argv[0]);
        return 1;
    }

    listen_fd = socket(AF_INET, SOCK_STREAM, 0);
    if (listen_fd < 0) {
        perror("socket");
        return 1;
    }
    setsockopt(listen_fd, SOL_SOCKET, SO_REUSEADDR, &one, sizeof(one));

    memset(&addr, 0, sizeof(addr));
    addr.sin_family = AF_INET;
    addr.sin_port = htons((uint16_t)atoi(argv[1]));
    addr.sin_addr.s_addr = inet_addr(argv[6]);

    if (bind(listen_fd, (struct sockaddr *)&addr, sizeof(addr)) != 0 ||
        listen(listen_fd, 512) != 0) {
        perror("bind/listen");
        return 1;
    }

    while (1) {
        int client = accept(listen_fd, NULL, NULL);
        pthread_t tid;
        worker_arg_t *wa;
        if (client < 0) {
            if (errno == EINTR) {
                continue;
            }
            break;
        }
        wa = (worker_arg_t *)calloc(1, sizeof(*wa));
        if (!wa) {
            close(client);
            continue;
        }
        wa->client_fd = client;
        snprintf(wa->master_ip, sizeof(wa->master_ip), "%s", argv[2]);
        wa->master_port = atoi(argv[3]);
        snprintf(wa->slave_ip, sizeof(wa->slave_ip), "%s", argv[4]);
        wa->slave_port = atoi(argv[5]);
        if (pthread_create(&tid, NULL, worker, wa) == 0) {
            pthread_detach(tid);
        } else {
            close(client);
            free(wa);
        }
    }

    close(listen_fd);
    return 0;
}
