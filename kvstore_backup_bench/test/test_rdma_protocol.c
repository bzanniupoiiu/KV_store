#include <stdint.h>
#include <stdio.h>

#include "../rdma.h"

int main(void)
{
    uint32_t imm;
    const char payload[] = "rdma-write-checksum";

    if (RDMA_REPL_WINDOW != 1u) {
        fprintf(stderr, "RDMA_REPL_WINDOW must be 1 for daily reliable stop-and-wait full sync\n");
        return 1;
    }

    if (RDMA_REPL_SLOT_SIZE != 64u * 1024u) {
        fprintf(stderr, "RDMA_REPL_SLOT_SIZE must be 64KB to avoid Soft-iWARP send queue pressure\n");
        return 1;
    }

    if (RDMA_REPL_ACK_EVERY != 1u) {
        fprintf(stderr, "RDMA_REPL_ACK_EVERY must be 1 so every RDMA write is application-acked\n");
        return 1;
    }

    if (RDMA_REPL_CHUNK_SIZE != RDMA_REPL_SLOT_SIZE - (uint32_t)sizeof(rdma_chunk_header_t)) {
        fprintf(stderr, "RDMA_REPL_CHUNK_SIZE must leave room for chunk header\n");
        return 1;
    }

    imm = rdma_imm_pack(0u, RDMA_REPL_CHUNK_SIZE);
    if (rdma_imm_slot(imm) != 0u || rdma_imm_len(imm) != RDMA_REPL_CHUNK_SIZE) {
        fprintf(stderr, "RDMA immediate slot/length encoding is invalid\n");
        return 1;
    }

    if (rdma_fnv1a64(payload, sizeof(payload) - 1) ==
        rdma_fnv1a64(payload, sizeof(payload) - 2)) {
        fprintf(stderr, "RDMA checksum must change when payload length changes\n");
        return 1;
    }

    return 0;
}
