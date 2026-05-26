//  POST /api/chat-process

package controllers
import (
	"ai-chat-backend/pkg/config"
	"ai-chat-backend/pkg/log"
	"ai-chat-backend/services"
	ai_chat_service "ai-chat-backend/services/ai-chat-service" //定义的grpc接口
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	ai_chat_service_proto "ai-chat-backend/services/ai-chat-service/proto"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	openai "github.com/sashabaranov/go-openai"
	"k8s.io/klog/v2"
)

type ChatService struct { //创建一个ChatService类
	config *config.Config
	log    log.ILogger
}

type ChatCompletionParams struct { //参数
	Model                 string        `json:"model"`
	MaxTokens             int           `json:"max_tokens,omitempty"`
	Temperature           float32       `json:"temperature,omitempty"`
	PresencePenalty       float32       `json:"presence_penalty,omitempty"`
	FrequencyPenalty      float32       `json:"frequency_penalty,omitempty"`
	ChatSessionTTL        time.Duration `json:"chat_session_ttl"`
	ChatMinResponseTokens int           `json:"chat_min_response_tokens"`
}

type ChatMessageRequest struct {//前端请求结构：ChatMessageRequest，这个结构体对应前端发来的http JSON。
	Prompt  string                    `json:"prompt"`
	Options ChatMessageRequestOptions `json:"options"`
}

type ChatMessageRequestOptions struct { //保存上下文
	Name            string `json:"name"`
	ParentMessageId string `json:"parentMessageId"`
}

type ChatMessage struct {//返回给前端的结构：json ChatMessage        grpc--->http
	ID              string                                              `json:"id"`
	Text            string                                              `json:"text"`
	Role            string                                              `json:"role"`
	Name            string                                              `json:"name"`
	Delta           string                                              `json:"delta"`
	Detail          *ai_chat_service_proto.ChatCompletionStreamResponse `json:"detail"`
	TokenCount      int                                                 `json:"tokenCount"`
	ParentMessageId string                                              `json:"parentMessageId"`
}

func NewChatService(config *config.Config, log log.ILogger) (*ChatService, error) {//定义一个chatserver对象(构造函数)
	return &ChatService{
		config: config,
		log:    log,
	}, nil
}

func (chat *ChatService) ChatProcess(ctx *gin.Context) {//ChatProcess方法，具体的业务处理流程 -----HTTP 转 gRPC 的中转站
	payload := ChatMessageRequest{}//这一步是解析前端发来的json，把前端发来的请求解析到payload里面，所以这里只是初始化这个pyload变量
	if err := ctx.BindJSON(&payload); err != nil {//把前端请求体（ctx上下文） JSON 解析到 payload 里。
		klog.Error(err)
		ctx.JSON(200, gin.H{
			"status":  "Fail",
			"message": fmt.Sprintf("%v", err),
			"data":    nil,
		})
		return
	}

	messageID := uuid.New().String()//生成当前用户消息 ID，用来标识这个用户信息

	result := ChatMessage{ //初始化返回结果,这里先创建一个空的 AI 回复结果。ChatMessage是返回给网页的json消息
		ID:              uuid.New().String(),
		Role:            openai.ChatMessageRoleAssistant,
		Text:            "",
		ParentMessageId: messageID,
	}

	aiChatServicePool := ai_chat_service.GetAiChatServiceClientPool() //拿 ai-chat-service 的 gRPC 连接池
	conn := aiChatServicePool.Get()//从连接池里面拿一个连接
	defer aiChatServicePool.Put(conn) //类似于析构函数

	ctx1 := services.AppendBearerTokenToContext(context.Background(), chat.config.DependOn.AiChatService.AccessToken)//把 access token 放进 context，这一步是鉴权相关，如果 token 不对，gRPC 请求可能会被拦截器拒绝

	in := &ai_chat_service_proto.ChatCompletionRequest{ //组装真正的 gRPC 请求前端 HTTP JSON -> backend 内部结构体 ChatMessageRequest -> gRPC protobuf 请求 ChatCompletionRequest
		Id:            messageID,
		Message:       payload.Prompt,
		Pid:           payload.Options.ParentMessageId,
		EnableContext: false,
		ChatParam: &ai_chat_service_proto.ChatParam{ // 传给ai-chat-service的模型参数，从config里面读取
			Model:             chat.config.Chat.Model,
			MaxTokens:         int32(chat.config.Chat.MaxTokens),
			Temperature:       chat.config.Chat.Temperature,
			TopP:              chat.config.Chat.TopP,
			PresencePenalty:   chat.config.Chat.PresencePenalty,
			FrequencyPenalty:  chat.config.Chat.FrequencyPenalty,
			BotDesc:           chat.config.Chat.BotDesc,
			ContextTTL:        int32(chat.config.Chat.ContextTTL),
			ContextLen:        int32(chat.config.Chat.ContextLen),
			MinResponseTokens: int32(chat.config.Chat.MinResponseTokens),
		},
	}
	if in.Pid != "" {
		in.EnableContext = true
	}

	aiChatServiceClient := ai_chat_service_proto.NewChatClient(conn) //这句用连接 conn 创建一个 gRPC client 并发送请求。NewChatClient 是 proto 生成出来的函数。
	stream, err := aiChatServiceClient.ChatCompletionStream(ctx1, in)//第九步：调用 ai-chat-service 的流式接口，ai-chat-bench->ai-chat-service
	if err != nil {
		chat.log.Error(err)
		ctx.JSON(200, gin.H{
			"status":  "Fail",
			"message": fmt.Sprintf("%v", err),
			"data":    nil,
		})
		return
	}
	defer stream.CloseSend()

	firstChunk := true
	ctx.Header("Content-type", "application/octet-stream")//第十步：设置HTTP响应头
	for {
		rsp, err := stream.Recv()
		if errors.Is(err, io.EOF) {//如果收到eof，就说明结束了
			return
		}

		if err != nil {
			klog.Error(err)
			ctx.JSON(200, gin.H{
				"status":  "Fail",
				"message": fmt.Sprintf("OpenAI Event Error %v", err),
				"data":    nil,
			})
			return
		}

		if rsp.Id != "" {
			result.ID = rsp.Id
		}

		if len(rsp.Choices) > 0 {
			content := rsp.Choices[0].Delta.Content
			result.Delta = content
			if len(content) > 0 {
				result.Text += content
			}
			result.Detail = rsp
		}
//下面是grpc->json
		bts, err := json.Marshal(result) //把 result 转成 JSON
		if err != nil {
			klog.Error(err)
			ctx.JSON(200, gin.H{ 
				"status":  "Fail",
				"message": fmt.Sprintf("OpenAI Event Marshal Error %v", err),
				"data":    nil,
			})
			return
		}

		if !firstChunk {
			ctx.Writer.Write([]byte("\n"))
		} else {
			firstChunk = false
		}

		if _, err := ctx.Writer.Write(bts); err != nil { //第十六步：写给前端
			klog.Error(err)
			return
		}

		ctx.Writer.Flush() //Flush，立刻推送
	}
}
