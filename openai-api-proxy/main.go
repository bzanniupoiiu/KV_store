package main

import (
	"flag"
	"fmt"
	"github.com/gin-gonic/gin"
	"openai-api-proxy/pkg/config"
	"openai-api-proxy/pkg/log"
	"openai-api-proxy/routers"
)
// 命令行参数：指定配置文件路径

// 加载配置文件（YAML 格式）。

// 初始化日志系统（支持文件自动切割、级别控制、调用位置打印）。

// 创建 Gin 路由并启动服务。

var (
	configFile = flag.String("config", "dev.config.yaml", "")
)

func main() {
	flag.Parse()// 解析命令行参数
	config.InitConfig(*configFile) // 加载配置文件
	conf := config.GetConfig() // 获取配置对象

	gin.SetMode(conf.Http.Mode)// 设置 Gin 运行模式（debug/release）

	// 初始化日志组件
	log.SetOutput(log.GetRotateWriter(conf.Log.LogPath))// 设置日志输出到自动切割的文件
	log.SetLevel(conf.Log.Level)  // 设置日志级别
	log.SetPrintCaller(true)  	// 打印调用位置（文件名、行号、函数名）

	r := gin.Default()			 // 创建默认 Gin 引擎（自带 Logger 和 Recovery 中间件）                     Gin 是 Go 语言里像“榨汁机”一样的工具——你把水果（HTTP 请求）丢进去，它自动帮你榨出果汁（响应），而你只需要按个按钮（写路由函数）。
	routers.InitRouters(r)		 // 注册路由
	r.Run(fmt.Sprintf("%s:%d", conf.Http.Host, conf.Http.Port))// 启动 HTTP 服务
}
