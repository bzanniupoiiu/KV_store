#ifndef __KVSTORE_H__
#define __KVSTORE_H__

#define BUFFER_LENGTH		512

typedef int (*RCALLBACK)(int fd);

struct conn_item {
	int fd;
	
	char rbuffer[BUFFER_LENGTH];
	int rlen;
	char wbuffer[BUFFER_LENGTH];
	int wlen;

	union {
		RCALLBACK accept_callback;
		RCALLBACK recv_callback;
	} recv_t;
	RCALLBACK send_callback;
};
int epoll_entry(void);
int kvstore_request(struct conn_item *item);

#endif