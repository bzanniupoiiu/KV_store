package main

import (
	"ai-chat-backend/pkg/config"
	"ai-chat-backend/pkg/log"
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"time"

	"ai-chat-backend/pkg/controllers"
	"ai-chat-backend/pkg/middlewares"
	"github.com/gin-gonic/gin"
)

type ChatGPTWebServer struct {//定义一个ChatGPTWebServer类
	config *config.Config
	log    log.ILogger
}

func (r *ChatGPTWebServer) Run(ctx context.Context) error {//ChatGPTWebServer类方法
	go r.httpServer(ctx)
	return nil
}

func (r *ChatGPTWebServer) httpServer(ctx context.Context) {//ChatGPTWebServer  最核心的启动 HTTP 服务逻辑
	chatService, err := controllers.NewChatService(r.config, r.log)//创建聊天处理器
	if err != nil {
		r.log.Fatal(err)
	}

	addr := fmt.Sprintf("%s:%d", r.config.Http.IP, r.config.Http.Port)//打印监听的地址
	r.log.InfoF("ChatGPT Web Server on: %s", addr)
	server := &http.Server{//这个是go语言标准的http server
		Addr: addr,
	}
	entry := gin.Default() //gin路由转发，路由其实就是后端根据地址转发到对应的处理函数
	entry.Use(middlewares.Cors())
	chat := entry.Group("/api") //Gin的 api路由组 实际完整路径就是：POST /api/...
	chat.POST("/chat-process", chatService.ChatProcess)//这个是核心的聊天业务//浏览器输入问题 -> 发请求给后端 POST /api/chat-process-> main.go 里这个路由命中 -> 进入 controllers.ChatProcess

	chat.POST("/config", func(ctx *gin.Context) { ///api/config 接口 
		ctx.JSON(200, gin.H{
			"status": "Success",
			"data": map[string]string{
				"apiModel":   "ChatGPTAPI",
				"socksProxy": "",
			},
		})
	})

	chat.POST("/session", func(ctx *gin.Context) {///api/session 接口
		ctx.JSON(200, gin.H{
			"status":  "Success",
			"message": "",
			"data": gin.H{
				"auth": false,
			},
		})
	})

	chat.GET("/health", func(c *gin.Context) {}) ///api/health 接口

	fs := http.FileServer(http.Dir("www")) //托管前端静态文件
	
	entry.NoRoute(func(ctx *gin.Context) {
		fs.ServeHTTP(ctx.Writer, ctx.Request)
	})
	entry.GET("/", func(ctx *gin.Context) { //返回www/index.html
		http.ServeFile(ctx.Writer, ctx.Request, "www/index.html")
	})
	server.Handler = entry //把 Gin 路由交给 HTTP Server
	go func(ctx context.Context) { //优雅关闭逻辑
		<-ctx.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			r.log.InfoF("Server shutdown with error %v", err)
		}
	}(ctx)
	if err := server.ListenAndServe(); err != http.ErrServerClosed { //启动 HTTP 服务
		r.log.FatalF("Server listen and serve error %v", err)
	}
}

var (
	configFile = flag.String("config", "dev.config.yaml", "")
)

func main() {
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Kill, os.Interrupt)
	defer stop()

	config.InitConfig(*configFile)
	cnf := config.GetConfig()
	fmt.Printf("%+v\n", cnf)

	//初始化日志
	log.SetLevel(cnf.Log.Level)
	log.SetOutput(log.GetRotateWriter(cnf.Log.LogPath))
	log.SetPrintCaller(true)

	logger := log.NewLogger()
	logger.SetLevel(cnf.Log.Level)
	logger.SetOutput(log.GetRotateWriter(cnf.Log.LogPath))
	logger.SetPrintCaller(true)

	webServer := &ChatGPTWebServer{
		config: cnf,
		log:    logger,
	}
	webServer.Run(ctx)
	<-ctx.Done()
}
