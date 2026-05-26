package grpc_client

import (
	"ai-chat-backend/pkg/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/connectivity"
	"sync"
)
// 连接池接口：拿连接、还连接
type ClientPool interface {//创建一个连接池对象，定义Get和Put两个方法
	Get() *grpc.ClientConn
	Put(*grpc.ClientConn)
}

type clientPool struct {  //创建一个同步对象
	pool sync.Pool
}

// 创建连接池
func NewPool(target string, opts ...grpc.DialOption) (ClientPool, error) {//这个不是构造函数吗？
	return &clientPool{
		pool: sync.Pool{
			New: func() any {
				conn, err := grpc.NewClient(target, opts...)
				if err != nil {
					log.Error(err)
					return nil
				}
				return conn
			},
		},
	}, nil
}

func (c *clientPool) Get() *grpc.ClientConn {
	conn := c.pool.Get().(*grpc.ClientConn)
	if conn.GetState() == connectivity.Shutdown || conn.GetState() == connectivity.TransientFailure {
		conn.Close()
		conn = c.pool.New().(*grpc.ClientConn)
	}
	return conn
}
func (c *clientPool) Put(conn *grpc.ClientConn) {
	if conn.GetState() == connectivity.Shutdown || conn.GetState() == connectivity.TransientFailure {
		conn.Close()
		return
	}
	c.pool.Put(conn)
}
