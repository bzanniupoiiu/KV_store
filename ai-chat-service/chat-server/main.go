// 只负责启动服务，不负责处理聊天细节。
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"

	metrics_app "ai-chat-service/chat-server/metrics-app"
	metrics_bus "ai-chat-service/chat-server/metrics-bus"
	"ai-chat-service/chat-server/server"
	"ai-chat-service/interceptor"
	"ai-chat-service/pkg/config"
	"ai-chat-service/pkg/embedding"
	"ai-chat-service/pkg/kvstore"
	"ai-chat-service/pkg/log"
	"ai-chat-service/proto"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"
)

var (
	configFile = flag.String("config", "dev.config.yaml", "")
)

func main() {
	// 1. 解析配置文件参数
	flag.Parse()

	// 2. 初始化 Prometheus 监控
	registry := prometheus.NewRegistry()
	registry.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
	)
	busMetrics := metrics_bus.NewBusMetrics(registry)

	// 暴露 /metrics 监控接口，给 Prometheus 拉取指标
	http.Handle("/metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{}))
	go func() {
		if err := http.ListenAndServe(":8079", nil); err != nil {
			log.Error(err)
		}
	}()

	// 3. 初始化配置文件
	config.InitConfig(*configFile)
	cnf := config.GetConfig()

	// 4. 初始化全局日志
	log.SetLevel(cnf.Log.Level)
	log.SetOutput(log.GetRotateWriter(cnf.Log.LogPath))
	log.SetPrintCaller(true)

	// 5. 初始化业务 logger
	logger := log.NewLogger()
	logger.SetLevel(cnf.Log.Level)
	logger.SetOutput(log.GetRotateWriter(cnf.Log.LogPath))
	logger.SetPrintCaller(true)

	masterAddr := cnf.KVStore.MasterAddr
	slaveAddr := cnf.KVStore.SlaveAddr

	embedder, err := embedding.NewBGESmallEmbedder(
		context.Background(), cnf.KVStore.ModelPath, cnf.KVStore.ONNXFilename,
	)
	if err != nil {
		log.Fatal(err)
	}
	defer embedder.Close()

	kv := kvstore.NewKVStore(
		masterAddr, slaveAddr, embedder, cnf.KVStore.SearchTopK,
		cnf.KVStore.MinScore, cnf.KVStore.MinScoreMargin,
	)

	chatSvc := server.NewChatService(kv, cnf, logger, busMetrics)

	// 8. 监听 gRPC 端口
	lis, err := net.Listen("tcp", fmt.Sprintf("%s:%d", cnf.Server.IP, cnf.Server.Port))
	if err != nil {
		log.Fatal(err)
	}

	// 9. 创建 gRPC Server
	s := grpc.NewServer(
		grpc.UnaryInterceptor(interceptor.UnaryAuthInterceptor),
		grpc.StreamInterceptor(metrics_app.NewStreamMiddleware(registry).WrapHandler()),
	)

	// 10. 注册 Chat gRPC 服务
	proto.RegisterChatServer(s, chatSvc)

	// 11. 注册健康检查服务
	healthCheckSrv := health.NewServer()
	grpc_health_v1.RegisterHealthServer(s, healthCheckSrv)

	// 12. 启动 gRPC 服务
	log.InfoF("ai-chat-service grpc server listening on %s:%d", cnf.Server.IP, cnf.Server.Port)
	if err = s.Serve(lis); err != nil {
		log.Fatal(err)
	}
}
