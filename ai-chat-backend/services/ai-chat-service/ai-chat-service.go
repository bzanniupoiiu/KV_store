package ai_chat_service

import (
	"ai-chat-backend/pkg/config"
	grpc_client "ai-chat-backend/services/grpc-client"
	"sync"
)

var pool grpc_client.ClientPool //ai-chat-service 的 gRPC 连接池
var once sync.Once				// 保证连接池只初始化一次

type client struct {
	grpc_client.DefaultClient	// 复用 DefaultClient 的 GetPool 能力
}

func GetAiChatServiceClientPool() grpc_client.ClientPool { // 获取 ai-chat-service 的 gRPC 连接池
	once.Do(func() { 
		cnf := config.GetConfig()  			// 读取全局配置
		c := &client{}						// 创建客户端对象
		pool = c.GetPool(cnf.DependOn.AiChatService.Address)// 根据配置中的 ai-chat-service 地址创建连接池
	})
	return pool	// 返回全局连接池
}
