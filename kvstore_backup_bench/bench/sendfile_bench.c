#define _GNU_SOURCE

#include <arpa/inet.h>
#include <errno.h>
#include <fcntl.h>
#include <netinet/in.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/sendfile.h>
#include <sys/socket.h>
#include <sys/stat.h>
#include <sys/time.h>
#include <unistd.h>

static double now_sec(void)
{
    struct timeval tv;
    gettimeofday(&tv, NULL);
    return (double)tv.tv_sec + (double)tv.tv_usec / 1000000.0;
}

static int send_all(int fd, const void *buf, size_t len)
{
    const char *p = (const char *)buf;
    while (len > 0) {
        ssize_t n = send(fd, p, len, MSG_NOSIGNAL);
        if (n < 0) {
            if (errno == EINTR) {
                continue;
            }
            return -1;
        }
        if (n == 0) {
            return -1;
        }
        p += n;
        len -= (size_t)n;
    }
    return 0;
}

static int recv_all(int fd, void *buf, size_t len)
{
    char *p = (char *)buf;
    while (len > 0) {
        ssize_t n = recv(fd, p, len, 0);
        if (n < 0) {
            if (errno == EINTR) {
                continue;
            }
            return -1;
        }
        if (n == 0) {
            return -1;
        }
        p += n;
        len -= (size_t)n;
    }
    return 0;
}

static int run_server(const char *bind_ip, int port)
{
    int lfd = -1;
    int cfd = -1;
    int one = 1;
    struct sockaddr_in addr;
    char buf[1024 * 1024];
    unsigned long long total = 0;
    unsigned long long expected = 0;
    double start;
    double elapsed;

    lfd = socket(AF_INET, SOCK_STREAM, 0);
    if (lfd < 0) {
        perror("socket");
        return 1;
    }
    setsockopt(lfd, SOL_SOCKET, SO_REUSEADDR, &one, sizeof(one));

    memset(&addr, 0, sizeof(addr));
    addr.sin_family = AF_INET;
    addr.sin_port = htons((uint16_t)port);
    addr.sin_addr.s_addr = inet_addr(bind_ip);

    if (bind(lfd, (struct sockaddr *)&addr, sizeof(addr)) != 0 ||
        listen(lfd, 8) != 0) {
        perror("bind/listen");
        close(lfd);
        return 1;
    }

    cfd = accept(lfd, NULL, NULL);
    if (cfd < 0) {
        perror("accept");
        close(lfd);
        return 1;
    }

    if (recv_all(cfd, &expected, sizeof(expected)) != 0) {
        perror("recv expected");
        close(cfd);
        close(lfd);
        return 1;
    }

    start = now_sec();
    while (total < expected) {
        size_t want = sizeof(buf);
        if (expected - total < want) {
            want = (size_t)(expected - total);
        }
        ssize_t n = recv(cfd, buf, want, 0);
        if (n < 0) {
            if (errno == EINTR) {
                continue;
            }
            perror("recv data");
            close(cfd);
            close(lfd);
            return 1;
        }
        if (n == 0) {
            break;
        }
        total += (unsigned long long)n;
    }
    elapsed = now_sec() - start;

    printf("sendfile_server bytes=%llu seconds=%.6f MBps=%.2f\n",
           total,
           elapsed,
           elapsed > 0.0 ? (double)total / 1024.0 / 1024.0 / elapsed : 0.0);
    fflush(stdout);

    close(cfd);
    close(lfd);
    return total == expected ? 0 : 2;
}

static int run_client(const char *host, int port, const char *path)
{
    int fd = -1;
    int sfd = -1;
    struct stat st;
    struct sockaddr_in addr;
    unsigned long long total;
    off_t off = 0;
    double start;
    double elapsed;

    fd = open(path, O_RDONLY);
    if (fd < 0) {
        perror("open file");
        return 1;
    }
    if (fstat(fd, &st) != 0 || st.st_size < 0) {
        perror("fstat");
        close(fd);
        return 1;
    }
    total = (unsigned long long)st.st_size;

    sfd = socket(AF_INET, SOCK_STREAM, 0);
    if (sfd < 0) {
        perror("socket");
        close(fd);
        return 1;
    }

    memset(&addr, 0, sizeof(addr));
    addr.sin_family = AF_INET;
    addr.sin_port = htons((uint16_t)port);
    addr.sin_addr.s_addr = inet_addr(host);

    if (connect(sfd, (struct sockaddr *)&addr, sizeof(addr)) != 0) {
        perror("connect");
        close(sfd);
        close(fd);
        return 1;
    }

    if (send_all(sfd, &total, sizeof(total)) != 0) {
        perror("send size");
        close(sfd);
        close(fd);
        return 1;
    }

    start = now_sec();
    while ((unsigned long long)off < total) {
        size_t left = (size_t)(total - (unsigned long long)off);
        ssize_t n = sendfile(sfd, fd, &off, left);
        if (n < 0) {
            if (errno == EINTR || errno == EAGAIN) {
                continue;
            }
            perror("sendfile");
            close(sfd);
            close(fd);
            return 1;
        }
        if (n == 0) {
            break;
        }
    }
    elapsed = now_sec() - start;

    printf("sendfile_client bytes=%llu seconds=%.6f MBps=%.2f\n",
           total,
           elapsed,
           elapsed > 0.0 ? (double)total / 1024.0 / 1024.0 / elapsed : 0.0);
    fflush(stdout);

    close(sfd);
    close(fd);
    return (unsigned long long)off == total ? 0 : 2;
}

int main(int argc, char **argv)
{
    if (argc < 4) {
        fprintf(stderr,
                "Usage:\n"
                "  %s server <bind_ip> <port>\n"
                "  %s client <host> <port> <file>\n",
                argv[0],
                argv[0]);
        return 1;
    }

    if (strcmp(argv[1], "server") == 0) {
        return run_server(argv[2], atoi(argv[3]));
    }
    if (strcmp(argv[1], "client") == 0 && argc == 5) {
        return run_client(argv[2], atoi(argv[3]), argv[4]);
    }

    fprintf(stderr, "invalid args\n");
    return 1;
}
