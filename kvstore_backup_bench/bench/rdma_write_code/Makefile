CC ?= gcc
CFLAGS ?= -O2 -Wall -Wextra -Werror
LDLIBS := -lrdmacm -libverbs -lpthread

all: rdma-server rdma-client

rdma-server: rdma-server.o
	$(CC) $(CFLAGS) -o $@ $^ $(LDLIBS)

rdma-client: rdma-client.o
	$(CC) $(CFLAGS) -o $@ $^ $(LDLIBS)

rdma-server.o: rdma-server.c rdma.h
	$(CC) $(CFLAGS) -c rdma-server.c

rdma-client.o: rdma-client.c rdma.h
	$(CC) $(CFLAGS) -c rdma-client.c

clean:
	rm -f *.o rdma-server rdma-client
