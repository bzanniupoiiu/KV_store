package main

import (
	bytes2 "bytes" // 重命名 bytes 包，用于缓冲区操作
	"encoding/json" // JSON 序列化/反序列化
	"flag" 			// 命令行参数解析
	"fmt"			 // 格式化输出
	"github.com/gin-gonic/gin"  // Web 框架
	"github.com/google/uuid"	 // 生成唯一 ID
	"github.com/sashabaranov/go-openai" // OpenAI API 数据结构定义
	"log"			// 日志记录
	"math/rand"		   // 随机数生成
	"mock-openai-api/middleware" 	// 自定义中间件（认证等）
	"mock-openai-api/pkg/config"	 // 配置管理
	"net/http"			 // HTTP 状态码等
	"time"		  // 时间处理
)
// 命令行参数：配置文件路径，默认 "dev.config.yaml"
var (
	configFile = flag.String("config", "dev.config.yaml", "")
)

func main() {
	flag.Parse()// 解析命令行参数
	config.InitConfig(*configFile)// 初始化配置（读取 YAML 文件）
	cnf := config.GetConfig()

	// 设置 Gin 运行模式（debug/release/test）
	gin.SetMode(cnf.Http.Mode)
	r := gin.Default()
	// 健康检查端点，始终返回 200（空响应）
	r.GET("/health", func(c *gin.Context) {})
	// 全局注册认证中间件（例如校验 API Key）
	r.Use(middleware.Auth())
	// API v1 路由组
	v1 := r.Group("/v1")
	// POST /v1/chat/completions 处理聊天补全请求
	v1.POST("/chat/completions", chatCompletion)
	// 启动 HTTP 服务，监听配置的主机和端口
	err := r.Run(fmt.Sprintf("%s:%d", cnf.Http.Host, cnf.Http.Port))
	if err != nil {
		log.Println(err)
	}
}

// 预定义的模拟回答列表（随机返回其中一条）
var msgList = []string{
	"你好，有什么可以帮助你的吗？",
	"今天的天气是真的很不错，你应该好好的放松一下了？",
	"希望你学习golang，能够找到一份心仪的工作？",
	"饶轶鹏大帅哥~~",
}

// chatCompletion 处理 /v1/chat/completions 请求
// 支持流式（stream=true）和非流式（stream=false）两种模式
func chatCompletion(ctx *gin.Context) {
	// 解析请求体中的 JSON 数据到 OpenAI 定义的请求结构体
	req := openai.ChatCompletionRequest{}
	ctx.ShouldBindJSON(&req)
	// 根据当前时间创建随机数源，并随机选择一条预定义回复
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	index := r.Intn(len(msgList))
	msg := msgList[index]
	// 非流式响应：一次性返回完整内容
	if !req.Stream {
		res := buildChatCompletionResponse(msg)
		ctx.JSON(http.StatusOK, res)
		return
	}
	// 流式响应：逐步发送内容块（Server-Sent Events 格式）
	list := buildChatCompletionStreamResponseList(msg)
	// 设置响应头为流式传输（实际 SSE 应使用 text/event-stream，但示例使用了 octet-stream）
	ctx.Header("Content-type", "application/octet-stream")
	for i := 0; i < len(list); i++ {
		item := list[i]
		// 除了第一个块，每个块前添加换行分隔符（SSE 规范要求每条消息间以两个换行分隔，这里简化处理）
		if i != 0 {
			ctx.Writer.Write([]byte("\n"))
		}
		var buffer bytes2.Buffer
		buffer.WriteString("data: ")// SSE 数据前缀
		bytes, err := json.Marshal(item)
		if err != nil {
			fmt.Println(err)
			break
		}
		buffer.Write(bytes)
		ctx.Writer.Write(buffer.Bytes())
		ctx.Writer.Flush()// 立即刷新缓冲区，将数据发送到客户端
		time.Sleep(time.Millisecond * 100)// 模拟逐字输出延迟
	}
}

// buildChatCompletionResponse 构建非流式响应体
// 参数 msg: 助手的回复内容
// 返回 OpenAI 标准格式的 ChatCompletionResponse
func buildChatCompletionResponse(msg string) openai.ChatCompletionResponse {
	res := openai.ChatCompletionResponse{
		ID:      uuid.New().String(),// 唯一请求 ID
		Object:  "chat.completion",// 对象类型标识
		Created: time.Now().Unix(),  // 创建时间戳
		Model:   "gpt-3.5-turbo-0301", // 模拟使用的模型
		Choices: []openai.ChatCompletionChoice{
			{
				Message: openai.ChatCompletionMessage{
					Role:    openai.ChatMessageRoleAssistant, // 角色为助手
					Content: msg,  // 回复内容
				},
				FinishReason: "stop",
			},
		},
		Usage: openai.Usage{
			PromptTokens:     10,
			CompletionTokens: 20,
			TotalTokens:      30,
		},
	}
	return res
}

func buildChatCompletionStreamResponseList(msg string) []openai.ChatCompletionStreamResponse {
	id := uuid.New().String()
	list := make([]openai.ChatCompletionStreamResponse, 0)
	startRes := buildChatCompletionStreamResponse(id, "", "")
	list = append(list, startRes)
	for _, delta := range msg {
		list = append(list, buildChatCompletionStreamResponse(id, string(delta), ""))
	}
	endRes := buildChatCompletionStreamResponse(id, "", "stop")
	list = append(list, endRes)
	return list
}

func buildChatCompletionStreamResponse(id, delta, finishReason string) openai.ChatCompletionStreamResponse {
	res := openai.ChatCompletionStreamResponse{
		ID:      id,
		Object:  "chat.completion.chunk",
		Created: time.Now().Unix(),
		Model:   "gpt-3.5-turbo-0301",
		Choices: []openai.ChatCompletionStreamChoice{
			{
				Index: 0,
				Delta: openai.ChatCompletionStreamChoiceDelta{
					Content: delta,
					Role:    openai.ChatMessageRoleAssistant,
				},
				FinishReason: finishReason,
			},
		},
	}
	return res
}
