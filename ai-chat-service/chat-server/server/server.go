// 当 ai-chat-backend 调用 ChatCompletionStream 这个 gRPC 接口时，Go 的 gRPC 框架会自动进入这个函数
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"

	metrics_bus "ai-chat-service/chat-server/metrics-bus"
	"ai-chat-service/pkg/config"
	"ai-chat-service/pkg/kvstore"
	"ai-chat-service/pkg/log"
	"ai-chat-service/proto"
	"ai-chat-service/services/tokenizer"

	"github.com/golang/protobuf/jsonpb"
	"github.com/google/uuid"
	"github.com/sashabaranov/go-openai"
)

type chatService struct {
	proto.UnimplementedChatServer

	config     *config.Config
	log        log.ILogger
	store      kvstore.KVStore
	busMetrics *metrics_bus.BusMetrics
}

func NewChatService(store kvstore.KVStore, config *config.Config, log log.ILogger, busMetrics *metrics_bus.BusMetrics) proto.ChatServer {
	return &chatService{
		config:     config,
		log:        log,
		store:      store,
		busMetrics: busMetrics,
	}
}

// ChatCompletion 是非流式接口。
// 当前主流程：
// 1. 敏感词过滤
// 2. 先查 kvstore：key = 用户问题，value = AI 回答
// 3. 命中则直接返回本地缓存
// 4. 未命中则调用公有大模型
// 5. 把公有大模型回答写入 kvstore
func (s *chatService) ChatCompletion(ctx context.Context, in *proto.ChatCompletionRequest) (*proto.ChatCompletionResponse, error) {
	app := s.newApp(in, nil)

	if in.Message == "" {
		return app.buildChatCompletionResponse("输入不能为空"), nil
	}

	// 1. 敏感词过滤
	ok, msg, err := app.sensitive(in)
	if err != nil {
		s.log.Error(err)
		return nil, err
	}
	if !ok {
		return app.buildChatCompletionResponse(msg), nil
	}

	// 2. 查本地向量数据库：先精确查，再语义查
	if cacheHit, hit := s.store.GetAnswerWithMeta(in.Message); hit {
		answer := cacheHit.Answer
		savedTokens := s.estimateAnswerTokens(in, answer)

		source := cacheHit.Source
		if cacheHit.Source == "本地向量库语义命中" {
			source = fmt.Sprintf(
				"%s，相似问题：%s，score=%.4f",
				cacheHit.Source,
				cacheHit.Question,
				cacheHit.Score,
			)
		}

		cacheMsg := answer +
			"\n\n【来源：" + source + "】" +
			"\n【本次消耗 tokens：0，缓存节省 tokens：" + strconv.Itoa(savedTokens) + "】"

		return app.buildChatCompletionResponse(cacheMsg), nil
	}

	// 3. 未命中，调用公有大模型
	client := app.getOpenaiClient()

	// 这里禁用上下文，因为你已经不使用 Redis 了。
	// 如果不禁用，app.buildChatCompletionRequest 在 EnableContext=true 时会尝试读取 contextCache，导致 nil panic。
	reqIn := *in
	reqIn.EnableContext = false

	req, promptTokens, _, _, err := app.buildChatCompletionRequest(&reqIn, false)
	if err != nil {
		s.log.Error(err)
		return nil, err
	}

	resp, err := client.CreateChatCompletion(ctx, req)
	if err != nil {
		s.log.Error(err)
		return nil, err
	}

	if len(resp.Choices) == 0 {
		return nil, fmt.Errorf("public llm returned empty choices")
	}

	answer := resp.Choices[0].Message.Content

	// 4. 写入 kvstore：key = 问题，value = 回答
	if answer != "" {
		if err := s.store.SaveAnswer(in.Message, answer); err != nil {
			s.log.Error(err)
		}
	}

	totalTokens := resp.Usage.TotalTokens
	if totalTokens == 0 {
		totalTokens = promptTokens + resp.Usage.CompletionTokens
	}

	resp.Choices[0].Message.Content = answer +
		"\n\n【来源：公有大模型】" +
		"\n【本次消耗 tokens：" + strconv.Itoa(totalTokens) + "，缓存节省 tokens：0】"

	res := &proto.ChatCompletionResponse{}
	bytes, err := json.Marshal(resp)
	if err != nil {
		s.log.Error(err)
		return nil, err
	}

	if err := jsonpb.UnmarshalString(string(bytes), res); err != nil {
		s.log.Error(err)
		return nil, err
	}

	return res, nil
}

// ChatCompletionStream 是流式接口。in *proto.ChatCompletionRequest 这个就是 backend 发来的请求体。stream proto.Chat_ChatCompletionStreamServer 这个是服务端向客户端持续发送响应的流。
// 当前主流程：
// 1. 敏感词过滤
// 2. 先查 kvstore：key = 用户问题，value = AI 回答
// 3. 命中则模拟流式返回缓存答案
// 4. 未命中则调用公有大模型流式接口
// 5. 大模型回答结束后，写入 kvstore
func (s *chatService) ChatCompletionStream(in *proto.ChatCompletionRequest, stream proto.Chat_ChatCompletionStreamServer) error {
	app := s.newApp(in, nil)

	if in.Message == "" {
		return s.sendTextAsStream(app, stream, "输入不能为空")
	}

	// 1. 敏感词过滤
	ok, msg, err := app.sensitive(in)
	if err != nil {
		s.busMetrics.ErrQuestionsTotalCounter.Inc()
		s.log.Error(err)
		return err
	}

	if !ok {
		s.busMetrics.SensitiveQuestionsTotalCounter.Inc()
		return s.sendTextAsStream(app, stream, msg)
	}

	// 2. 查本地向量数据库：先精确查，再语义查
	if cacheHit, hit := s.store.GetAnswerWithMeta(in.Message); hit {
		answer := cacheHit.Answer
		savedTokens := s.estimateAnswerTokens(in, answer)

		source := cacheHit.Source
		if cacheHit.Source == "本地向量库语义命中" {
			source = fmt.Sprintf(
				"%s，相似问题：%s，score=%.4f",
				cacheHit.Source,
				cacheHit.Question,
				cacheHit.Score,
			)
		}

		cacheMsg := answer +
			"\n\n【来源：" + source + "】" +
			"\n【本次消耗 tokens：0，缓存节省 tokens：" + strconv.Itoa(savedTokens) + "】"

		return s.sendTextAsStream(app, stream, cacheMsg)
	}

	// 3. 未命中，调用公有大模型
	client := app.getOpenaiClient()

	// 这里禁用上下文，因为你已经不使用 Redis 了。
	reqIn := *in
	reqIn.EnableContext = false

	req, promptTokens, _, _, err := app.buildChatCompletionRequest(&reqIn, true)
	if err != nil {
		s.busMetrics.ErrQuestionsTotalCounter.Inc()
		s.log.Error(err)
		return err
	}

	chatStream, err := client.CreateChatCompletionStream(stream.Context(), req)
	if err != nil {
		s.busMetrics.ErrQuestionsTotalCounter.Inc()
		s.log.Error(err)
		return err
	}
	defer chatStream.Close()

	completionContent := ""
	resultID := ""

	// 4. 边接收公有大模型流式响应，边转发给 backend
	for {
		resp, err := chatStream.Recv()
		if err != nil && err != io.EOF {
			s.busMetrics.ErrQuestionsTotalCounter.Inc()
			s.log.Error(err)
			return err
		}
		if err == io.EOF {
			break
		}

		if resultID == "" {
			resultID = resp.ID
		}

		if len(resp.Choices) > 0 {
			completionContent += resp.Choices[0].Delta.Content
		}

		res := &proto.ChatCompletionStreamResponse{}
		bytes, err := json.Marshal(resp)
		if err != nil {
			s.busMetrics.ErrQuestionsTotalCounter.Inc()
			s.log.Error(err)
			return err
		}

		if err := jsonpb.UnmarshalString(string(bytes), res); err != nil {
			s.busMetrics.ErrQuestionsTotalCounter.Inc()
			s.log.Error(err)
			return err
		}

		if err := stream.Send(res); err != nil {
			s.busMetrics.ErrQuestionsTotalCounter.Inc()
			s.log.Error(err)
			return err
		}
	}

	if resultID == "" {
		resultID = uuid.New().String()
	}

	// 5. 统计回答 token
	resultTokens := s.estimateAnswerTokens(in, completionContent)//completionContent就是answer
	totalTokens := promptTokens + resultTokens

	// 6. 写入 kvstore：key = 问题，value = 回答
	if completionContent != "" {
		if err := s.store.SaveAnswer(in.Message, completionContent); err != nil {
			s.log.Error(err)
		}
	}

	// 7. 追加来源和 token 统计说明
	sourceMsg := "\n\n【来源：公有大模型】" +
		"\n【本次消耗 tokens：" + strconv.Itoa(totalTokens) + "，缓存节省 tokens：0】"

	for _, res := range app.buildChatCompletionStreamResponseList(resultID, sourceMsg) {
		if err := stream.Send(res); err != nil {
			s.busMetrics.ErrQuestionsTotalCounter.Inc()
			s.log.Error(err)
			return err
		}
	}

	// 8. 发送流式结束标记
	endRes := app.buildChatCompletionStreamResponse(resultID, "", "stop")
	if err := stream.Send(endRes); err != nil {
		s.busMetrics.ErrQuestionsTotalCounter.Inc()
		s.log.Error(err)
		return err
	}

	s.busMetrics.QuestionsTotalCounter.Inc()
	return nil
}

// sendTextAsStream 把一段完整文本拆成流式响应发送。
// 用于敏感词提示、缓存命中回答、输入为空等非公有大模型场景。
func (s *chatService) sendTextAsStream(app *app, stream proto.Chat_ChatCompletionStreamServer, msg string) error {
	resID := uuid.New().String()

	startRes := app.buildChatCompletionStreamResponse(resID, "", "")
	if err := stream.Send(startRes); err != nil {
		s.log.Error(err)
		return err
	}

	resList := app.buildChatCompletionStreamResponseList(resID, msg)
	for _, res := range resList {
		if err := stream.Send(res); err != nil {
			s.log.Error(err)
			return err
		}
	}

	endRes := app.buildChatCompletionStreamResponse(resID, "", "stop")
	if err := stream.Send(endRes); err != nil {
		s.log.Error(err)
		return err
	}

	return nil
}

// estimateAnswerTokens 用 tokenizer 估算一段回答的 token 数。
// 如果 tokenizer 失败，则返回 0，不影响主流程。
func (s *chatService) estimateAnswerTokens(in *proto.ChatCompletionRequest, answer string) int {
	model := s.config.Chat.Model
	if in.ChatParam != nil && in.ChatParam.Model != "" {
		model = in.ChatParam.Model
	}

	msg := &openai.ChatCompletionMessage{
		Role:    openai.ChatMessageRoleAssistant,
		Content: answer,
	}

	tokens, err := tokenizer.GetTokens(msg, model)
	if err != nil {
		s.log.Error(err)
		return 0
	}

	return tokens
}