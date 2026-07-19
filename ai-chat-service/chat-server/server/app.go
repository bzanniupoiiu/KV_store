package server

import (
	"context"
	"time"
	"unicode/utf8"

	"ai-chat-service/pkg/config"
	"ai-chat-service/pkg/log"
	"ai-chat-service/pkg/zerror"
	"ai-chat-service/proto"
	"ai-chat-service/services"
	keywords_filter "ai-chat-service/services/keywords-filter"
	keywords_proto "ai-chat-service/services/keywords-filter/proto"
	"ai-chat-service/services/tokenizer"

	"github.com/google/uuid"
	"github.com/sashabaranov/go-openai"
)

const ChatPrimedTokens = 2

// openaiConf 表示本次请求最终使用的大模型配置参数。
type openaiConf struct {
	ApiKey            string
	BaseUrl           string
	Model             string
	MaxTokens         int
	Temperature       float32
	TopP              float32
	PresencePenalty   float32
	FrequencyPenalty  float32
	BotDesc           string
	ContextTTL        int
	ContextLen        int
	MinResponseTokens int
}

// app 是一次聊天请求的工具对象。
// 当前版本已经去掉 Redis 上下文缓存，所以不再保存 contextCache。
type app struct {
	openaiConf *openaiConf
	log        log.ILogger
}

// newApp 创建 app，并合并默认配置和 backend 传来的 ChatParam。
//
// 注意：这里保留第二个参数 _ any，是为了兼容你当前 server.go 里：
// app := s.newApp(in, nil)
//
// 等后面你愿意清理时，也可以把 server.go 里的调用改成 s.newApp(in)，
// 再把这里的第二个参数删掉。
func (s *chatService) newApp(in *proto.ChatCompletionRequest, _ any) *app { //proto.ChatCompletionRequest是grpc的输入 其实就是大模型的参数，先继承这个服务的yaml，再用ai-chat-benchend的参数替代
	conf := &openaiConf{
		ApiKey:            s.config.Chat.ApiKey,
		BaseUrl:           s.config.Chat.BaseUrl,
		Model:             s.config.Chat.Model,
		MaxTokens:         s.config.Chat.MaxTokens,
		Temperature:       s.config.Chat.Temperature,
		TopP:              s.config.Chat.TopP,
		PresencePenalty:   s.config.Chat.PresencePenalty,
		FrequencyPenalty:  s.config.Chat.FrequencyPenalty,
		BotDesc:           s.config.Chat.BotDesc,
		ContextTTL:        s.config.Chat.ContextTTL,
		ContextLen:        s.config.Chat.ContextLen,
		MinResponseTokens: s.config.Chat.MinResponseTokens,
	}

	if in.ChatParam != nil {
		// The backend cannot override the provider model. This service is pinned
		// to the configured DeepSeek model so cache and prompt versions stay stable.
		if in.ChatParam.TopP != 0 {
			conf.TopP = in.ChatParam.TopP
		}
		if in.ChatParam.FrequencyPenalty != 0 {
			conf.FrequencyPenalty = in.ChatParam.FrequencyPenalty
		}
		if in.ChatParam.PresencePenalty != 0 {
			conf.PresencePenalty = in.ChatParam.PresencePenalty
		}
		if in.ChatParam.Temperature != 0 {
			conf.Temperature = in.ChatParam.Temperature
		}
		if in.ChatParam.BotDesc != "" {
			conf.BotDesc = in.ChatParam.BotDesc
		}
		if in.ChatParam.MaxTokens != 0 {
			conf.MaxTokens = int(in.ChatParam.MaxTokens)
		}
		if in.ChatParam.ContextTTL != 0 {
			conf.ContextTTL = int(in.ChatParam.ContextTTL)
		}
		if in.ChatParam.ContextLen != 0 {
			conf.ContextLen = int(in.ChatParam.ContextLen)
		}
		if in.ChatParam.MinResponseTokens != 0 {
			conf.MinResponseTokens = int(in.ChatParam.MinResponseTokens)
		}
	}

	return &app{
		openaiConf: conf,
		log:        s.log,
	}
}

// getOpenaiClient 创建 OpenAI SDK client，用于访问 openai-api-proxy / 智谱兼容接口。
func (a *app) getOpenaiClient() *openai.Client { //创建大模型的客户端，用于创建大模型的SDK（本质上是创建一个可以向baseurl发送ChatCompletion请求的client）
	accessToken := a.openaiConf.ApiKey
	openaiConfig := openai.DefaultConfig(accessToken)
	openaiConfig.BaseURL = a.openaiConf.BaseUrl

	return openai.NewClientWithConfig(openaiConfig) //new一个client
}

// buildChatCompletionRequest 把 backend 发来的 protobuf 请求转换成 OpenAI SDK 请求。
func (a *app) buildChatCompletionRequest( //输入参数，目的是把protobuf请求，转化成openAI SDK可以识别的ChatCompletionRequest
	in *proto.ChatCompletionRequest,
	stream bool,
) (
	req openai.ChatCompletionRequest, //返回值
	tokens int,
	currTokens int,
	currMessage openai.ChatCompletionMessage,
	err error,
) {
	currMessage = openai.ChatCompletionMessage{ //把用户输入 in.Message 包装成 OpenAI 格式的 user 消息。
		Role:    openai.ChatMessageRoleUser,
		Content: in.Message,
	}

	req = openai.ChatCompletionRequest{ //初步构造openai请求
		Model: a.openaiConf.Model, //使用哪个模型
		Messages: []openai.ChatCompletionMessage{ //消息
			currMessage,
		},
		MaxTokens:        a.openaiConf.MinResponseTokens, //最大生成多少tokens
		Temperature:      a.openaiConf.Temperature,       //随机性
		TopP:             a.openaiConf.TopP,              //采用范围
		PresencePenalty:  a.openaiConf.PresencePenalty,   //存在惩罚因子
		FrequencyPenalty: a.openaiConf.FrequencyPenalty,  //频率惩罚因子
		Stream:           stream,                         //是否流式返回
	}

	tokens, currTokens, req.Messages, err = a.rebuildMessages(currMessage) //重建消息列表并计算token
	if err != nil {
		a.log.Error(err)
		return
	}

	req.MaxTokens = a.openaiConf.MaxTokens - tokens
	if req.MaxTokens <= 0 {
		err = zerror.NewByMsg("请求消息超限")
		a.log.Error(err)
		return
	}

	return
}

// rebuildMessages 重建 OpenAI 消息列表。
// 当前版本只包含：
// 1. system botDesc，可选
// 2. 当前用户问题
func (a *app) rebuildMessages(
	currMessage openai.ChatCompletionMessage,
) (
	tokens int,
	currTokens int,
	messages []openai.ChatCompletionMessage,
	err error,
) {
	var sysMessage openai.ChatCompletionMessage
	botTokens := 0

	if a.openaiConf.BotDesc != "" {
		sysMessage = openai.ChatCompletionMessage{
			Role:    openai.ChatMessageRoleSystem,
			Content: a.openaiConf.BotDesc,
		}

		botTokens = a.messageTokens(&sysMessage)
	}

	currTokens = a.messageTokens(&currMessage)

	if currTokens > a.openaiConf.MaxTokens-a.openaiConf.MinResponseTokens-botTokens-ChatPrimedTokens {
		err = zerror.NewByMsg("请求消息超限")
		a.log.Error(err)
		return
	}

	tokens = currTokens + botTokens + ChatPrimedTokens

	messages = []openai.ChatCompletionMessage{currMessage}
	if botTokens > 0 {
		messages = append([]openai.ChatCompletionMessage{sysMessage}, messages...)
	}

	return
}

func (a *app) messageTokens(message *openai.ChatCompletionMessage) int {
	tokens, err := tokenizer.GetTokens(message, a.openaiConf.Model)
	if err == nil && tokens > 0 {
		return tokens
	}
	// The tokenizer service can lag behind newly released DeepSeek model names.
	// A conservative rune estimate keeps the request usable while still enforcing
	// the configured context budget.
	if err != nil {
		a.log.Warning(err)
	}
	return utf8.RuneCountInString(message.Content)/2 + 4
}

func (a *app) buildChatCompletionResponse(msg string) *proto.ChatCompletionResponse { //构造非流式响应
	return &proto.ChatCompletionResponse{
		Id:      uuid.New().String(),
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   a.openaiConf.Model,
		Choices: []*proto.ChatCompletionChoice{
			{
				Message: &proto.ChatCompletionMessage{
					Role:    openai.ChatMessageRoleAssistant,
					Content: msg,
				},
				FinishReason: "stop",
			},
		},
		Usage: &proto.Usage{
			PromptTokens:     0,
			CompletionTokens: 0,
			TotalTokens:      0,
		},
	}
}

// buildChatCompletionStreamResponse 把一小段文本包装成 gRPC 流式响应格式。
func (a *app) buildChatCompletionStreamResponse(id, delta, finishReason string) *proto.ChatCompletionStreamResponse {
	return &proto.ChatCompletionStreamResponse{
		Id:      id,
		Object:  "chat.completion.chunk",
		Created: time.Now().Unix(),
		Model:   a.openaiConf.Model,
		Choices: []*proto.ChatCompletionStreamChoice{
			{
				Index: 0,
				Delta: &proto.ChatCompletionStreamChoiceDelta{
					Content: delta,
					Role:    openai.ChatMessageRoleAssistant,
				},
				FinishReason: finishReason,
			},
		},
	}
}

// buildChatCompletionStreamResponseList 把完整文本拆成字符流。
func (a *app) buildChatCompletionStreamResponseList(id, msg string) []*proto.ChatCompletionStreamResponse {
	list := make([]*proto.ChatCompletionStreamResponse, 0, len([]rune(msg)))

	for _, delta := range msg {
		list = append(list, a.buildChatCompletionStreamResponse(id, string(delta), ""))
	}

	return list
}

// keywords 调用 keywords-filter 服务，找出用户输入中的关键词。
// 当前主流程已经不依赖向量数据库，但这个函数可以先保留，后续做 kvstore 向量检索时可能还会用。
func (a *app) keywords(in *proto.ChatCompletionRequest) []string {
	pool := keywords_filter.GetKeywordsClientPool()
	conn := pool.Get()
	defer pool.Put(conn)

	accessToken := config.GetConfig().DependOn.Keywords.AccessToken
	client := keywords_proto.NewFilterClient(conn)
	ctx := services.AppendBearerTokenToContext(context.Background(), accessToken)

	req := &keywords_proto.FilterReq{
		Text: in.Message,
	}

	res, err := client.FindAll(ctx, req)
	if err != nil {
		a.log.Error(err)
		return []string{}
	}

	return res.Keywords
}

// sensitive 调用敏感词服务。
func (a *app) sensitive(in *proto.ChatCompletionRequest) (ok bool, msg string, err error) {
	pool := keywords_filter.GetSensitiveClientPool()
	conn := pool.Get()
	defer pool.Put(conn)

	accessToken := config.GetConfig().DependOn.Sensitive.AccessToken
	client := keywords_proto.NewFilterClient(conn)
	ctx := services.AppendBearerTokenToContext(context.Background(), accessToken)

	req := &keywords_proto.FilterReq{
		Text: in.Message,
	}

	res, err := client.Validate(ctx, req)
	if err != nil {
		a.log.Error(err)
		return false, "", err
	}

	ok = res.Ok
	if !ok {
		msg = "触发到了知识盲区，请换个问题再问"
	}

	return
}
