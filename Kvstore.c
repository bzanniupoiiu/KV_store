    
#include <stdio.h>
#include "Kvstore.h"




int kvstore_request(struct conn_item *item)
{
    printf("recv : %s\n",item->rbuffer);
}



int main(){
    epoll_entry();
}