#include "vmlinux.h"
#include <bpf/bpf_helpers.h>
#include <bpf/bpf_endian.h>
#include "xdp.h"

char LICENSE[] SEC("license") = "GPL";

/* ring buffer */
struct {
    __uint(type, BPF_MAP_TYPE_RINGBUF);
    __uint(max_entries, 1 << 24);
} events SEC(".maps");

/* 边界检查 */
static __always_inline int bounds_ok(void *ptr, void *end, int size)
{
    return ptr + size <= end;
}

SEC("xdp")
int xdp_filter(struct xdp_md *ctx)
{
    void *data = (void *)(long)ctx->data;
    void *data_end = (void *)(long)ctx->data_end;

    /* ===== ETH ===== */
    struct ethhdr *eth = data;
    if (!bounds_ok(eth, data_end, sizeof(*eth)))
        return XDP_PASS;

    if (eth->h_proto != bpf_htons(ETH_P_IP))
        return XDP_PASS;

    /* ===== IP ===== */
    struct iphdr *ip = (void *)(eth + 1);
    if (!bounds_ok(ip, data_end, sizeof(*ip)))
        return XDP_PASS;

    if (ip->protocol != IPPROTO_TCP)
        return XDP_PASS;

    int ip_len = ip->ihl * 4;
    if (ip_len < sizeof(*ip))
        return XDP_PASS;

    /* ===== TCP ===== */
    struct tcphdr *tcp = (void *)ip + ip_len;
    if (!bounds_ok(tcp, data_end, sizeof(*tcp)))
        return XDP_PASS;

    if (tcp->dest != bpf_htons(8888))
        return XDP_PASS;

    int tcp_len = tcp->doff * 4;
    if (tcp_len < sizeof(*tcp))
        return XDP_PASS;

    /* ===== payload ===== */
    void *payload = (void *)tcp + tcp_len;
    if (payload >= data_end)
        return XDP_PASS;

    int len = data_end - payload;
    if (len <= 0)
        return XDP_PASS;

    if (len > MAX_DATA)
        len = MAX_DATA;

    /* ===== ringbuf ===== */
    struct event *e = bpf_ringbuf_reserve(&events, sizeof(*e), 0);
    if (!e)
        return XDP_PASS;

    e->saddr = ip->saddr;
    e->daddr = ip->daddr;
    e->sport = tcp->source;
    e->dport = tcp->dest;
    e->payload_len = len;

    bpf_probe_read_kernel(e->payload, len, payload);

    bpf_ringbuf_submit(e, 0);

    return XDP_PASS;
}