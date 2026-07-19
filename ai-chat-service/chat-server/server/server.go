package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	metrics_bus "ai-chat-service/chat-server/metrics-bus"
	"ai-chat-service/pkg/config"
	"ai-chat-service/pkg/kvstore"
	"ai-chat-service/pkg/log"
	ragclient "ai-chat-service/pkg/rag"
	"ai-chat-service/proto"
	"ai-chat-service/services/tokenizer"

	"github.com/golang/protobuf/jsonpb"
	"github.com/google/uuid"
	"github.com/sashabaranov/go-openai"
)

const noEvidenceMessage = "未在已导入的 PDF 论文中找到足够相关的证据，因此暂不回答。请先导入相关论文，或把问题限定到已有论文。"

type chatService struct {
	proto.UnimplementedChatServer
	config     *config.Config
	log        log.ILogger
	store      kvstore.KVStore
	rag        *ragclient.Client
	busMetrics *metrics_bus.BusMetrics
}

func NewChatService(store kvstore.KVStore, cnf *config.Config, logger log.ILogger,
	busMetrics *metrics_bus.BusMetrics) proto.ChatServer {
	timeout := time.Duration(cnf.RAG.TimeoutMS) * time.Millisecond
	return &chatService{
		config: cnf, log: logger, store: store, busMetrics: busMetrics,
		rag: ragclient.NewClient(cnf.RAG.BaseURL, timeout, cnf.RAG.TopK, cnf.RAG.EvidenceTopK),
	}
}

func (s *chatService) ChatCompletion(ctx context.Context, in *proto.ChatCompletionRequest) (*proto.ChatCompletionResponse, error) {
	app := s.newApp(in, nil)
	if in.Message == "" {
		return app.buildChatCompletionResponse("输入不能为空"), nil
	}
	if ok, message, err := app.sensitive(in); err != nil {
		return nil, err
	} else if !ok {
		return app.buildChatCompletionResponse(message), nil
	}

	if hit, ok := s.store.GetAnswerWithMeta(in.Message); ok {
		answer := hit.Answer + cacheSource(hit, s.estimateAnswerTokens(in, hit.Answer))
		return app.buildChatCompletionResponse(answer), nil
	}

	evidence, err := s.rag.Retrieve(ctx, in.Message)
	if err != nil {
		s.log.Error(err)
		return nil, err
	}
	if !evidence.Answerable {
		return app.buildChatCompletionResponse(noEvidenceMessage), nil
	}

	reqIn := *in
	reqIn.Message = evidence.Prompt
	reqIn.EnableContext = false
	req, promptTokens, _, _, err := app.buildChatCompletionRequest(&reqIn, false)
	if err != nil {
		return nil, err
	}
	resp, err := app.getOpenaiClient().CreateChatCompletion(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(resp.Choices) == 0 {
		return nil, fmt.Errorf("DeepSeek returned empty choices")
	}
	answer := resp.Choices[0].Message.Content
	if answer != "" {
		if err := s.store.SaveAnswer(in.Message, answer); err != nil {
			s.log.Error(err)
		}
	}
	totalTokens := resp.Usage.TotalTokens
	if totalTokens == 0 {
		totalTokens = promptTokens + resp.Usage.CompletionTokens
	}
	resp.Choices[0].Message.Content = answer + ragSource(evidence, totalTokens)

	result := &proto.ChatCompletionResponse{}
	encoded, err := json.Marshal(resp)
	if err != nil {
		return nil, err
	}
	if err := jsonpb.UnmarshalString(string(encoded), result); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *chatService) ChatCompletionStream(in *proto.ChatCompletionRequest,
	stream proto.Chat_ChatCompletionStreamServer) error {
	app := s.newApp(in, nil)
	if in.Message == "" {
		return s.sendTextAsStream(app, stream, "输入不能为空")
	}
	if ok, message, err := app.sensitive(in); err != nil {
		return err
	} else if !ok {
		return s.sendTextAsStream(app, stream, message)
	}

	if hit, ok := s.store.GetAnswerWithMeta(in.Message); ok {
		answer := hit.Answer + cacheSource(hit, s.estimateAnswerTokens(in, hit.Answer))
		return s.sendTextAsStream(app, stream, answer)
	}

	evidence, err := s.rag.Retrieve(stream.Context(), in.Message)
	if err != nil {
		s.busMetrics.ErrQuestionsTotalCounter.Inc()
		return err
	}
	if !evidence.Answerable {
		return s.sendTextAsStream(app, stream, noEvidenceMessage)
	}

	reqIn := *in
	reqIn.Message = evidence.Prompt
	reqIn.EnableContext = false
	req, promptTokens, _, _, err := app.buildChatCompletionRequest(&reqIn, true)
	if err != nil {
		return err
	}
	chatStream, err := app.getOpenaiClient().CreateChatCompletionStream(stream.Context(), req)
	if err != nil {
		return err
	}
	defer chatStream.Close()

	resultID := uuid.New().String()
	completion := ""
	for {
		response, receiveErr := chatStream.Recv()
		if receiveErr == io.EOF {
			break
		}
		if receiveErr != nil {
			s.busMetrics.ErrQuestionsTotalCounter.Inc()
			return receiveErr
		}
		if len(response.Choices) > 0 {
			completion += response.Choices[0].Delta.Content
		}
		encoded, err := json.Marshal(response)
		if err != nil {
			return err
		}
		result := &proto.ChatCompletionStreamResponse{}
		if err := jsonpb.UnmarshalString(string(encoded), result); err != nil {
			return err
		}
		if result.Id == "" {
			result.Id = resultID
		}
		if err := stream.Send(result); err != nil {
			return err
		}
	}

	if completion != "" {
		if err := s.store.SaveAnswer(in.Message, completion); err != nil {
			s.log.Error(err)
		}
	}
	totalTokens := promptTokens + s.estimateAnswerTokens(in, completion)
	for _, response := range app.buildChatCompletionStreamResponseList(resultID, ragSource(evidence, totalTokens)) {
		if err := stream.Send(response); err != nil {
			return err
		}
	}
	if err := stream.Send(app.buildChatCompletionStreamResponse(resultID, "", "stop")); err != nil {
		return err
	}
	s.busMetrics.QuestionsTotalCounter.Inc()
	return nil
}

func cacheSource(hit kvstore.AnswerHit, savedTokens int) string {
	return fmt.Sprintf(
		"\n\n【来源：%s，相似问题：%s，score=%.4f】\n【缓存节省 tokens：%d】",
		hit.Source, hit.Question, hit.Score, savedTokens,
	)
}

func ragSource(evidence ragclient.EvidenceResponse, totalTokens int) string {
	return fmt.Sprintf(
		"\n\n【来源：本地 SCI 论文知识库，引用片段：%d】\n【本次消耗 tokens：%d】",
		len(evidence.Sources), totalTokens,
	)
}

func (s *chatService) sendTextAsStream(app *app,
	stream proto.Chat_ChatCompletionStreamServer, message string) error {
	resultID := uuid.New().String()
	if err := stream.Send(app.buildChatCompletionStreamResponse(resultID, "", "")); err != nil {
		return err
	}
	for _, response := range app.buildChatCompletionStreamResponseList(resultID, message) {
		if err := stream.Send(response); err != nil {
			return err
		}
	}
	return stream.Send(app.buildChatCompletionStreamResponse(resultID, "", "stop"))
}

func (s *chatService) estimateAnswerTokens(in *proto.ChatCompletionRequest, answer string) int {
	model := s.config.Chat.Model
	message := &openai.ChatCompletionMessage{Role: openai.ChatMessageRoleAssistant, Content: answer}
	tokens, err := tokenizer.GetTokens(message, model)
	if err != nil {
		// DeepSeek models may not be known by the tokenizer sidecar. This is only
		// reporting metadata, so a conservative character estimate is sufficient.
		return len([]rune(answer))/3 + 1
	}
	return tokens
}
