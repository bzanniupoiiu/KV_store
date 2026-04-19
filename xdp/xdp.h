#ifndef __XDP_H
#define __XDP_H


#define ETH_P_IP 0x0800
#define MAX_DATA 1024

/* ringbuf 事件结构 */
struct event {
    __u32 saddr;
    __u32 daddr;
    __u16 sport;
    __u16 dport;
    __u32 payload_len;
    char payload[MAX_DATA];
};

#endif