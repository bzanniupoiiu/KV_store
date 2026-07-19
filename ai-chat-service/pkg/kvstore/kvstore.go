package kvstore

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ai-chat-service/pkg/embedding"

	redis "github.com/redis/go-redis/v9"
)

const vectorDim = embedding.BGESmallDimension

type AnswerHit struct {
	Question string
	Answer   string
	Source   string
	Score    float64
}

type KVStore interface {
	Set(key, value string) error
	SetEX(key, value string, expire int) error
	Get(key string) (string, bool)
	Exists(key string) bool
	TTL(key string) int
	GetAnswer(question string) (string, bool)
	GetAnswerWithMeta(question string) (AnswerHit, bool)
	SaveAnswer(question string, answer string) error
}

type kv struct {
	masterClient   *redis.Client
	slaveClient    *redis.Client
	embedder       embedding.Embedder
	searchTopK     int
	minScore       float64
	minScoreMargin float64
}

func NewKVStore(masterAddr, slaveAddr string, embedder embedding.Embedder,
	searchTopK int, minScore, minScoreMargin float64) KVStore {
	if searchTopK <= 0 || searchTopK > 20 {
		searchTopK = 5
	}
	if minScore <= 0 || minScore > 1 {
		minScore = 0.90
	}
	if minScoreMargin < 0 || minScoreMargin > 1 {
		minScoreMargin = 0.03
	}
	return &kv{
		masterClient: redis.NewClient(&redis.Options{Addr: masterAddr}),
		slaveClient:  redis.NewClient(&redis.Options{Addr: slaveAddr}),
		embedder:     embedder, searchTopK: searchTopK,
		minScore: minScore, minScoreMargin: minScoreMargin,
	}
}

func (k *kv) Set(key, value string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := k.masterClient.Do(ctx, "RSET", key, value).Result()
	return err
}

func (k *kv) SetEX(key, value string, expire int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := k.masterClient.Do(ctx, "RSETEX", key, value, expire).Result()
	return err
}

func (k *kv) Get(key string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	value, err := k.slaveClient.Do(ctx, "RGET", key).Text()
	return value, err == nil && value != ""
}

func (k *kv) Exists(key string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	value, err := k.slaveClient.Do(ctx, "REXIST", key).Int()
	return err == nil && value != 0
}

func (k *kv) TTL(key string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	value, err := k.slaveClient.Do(ctx, "RTTL", key).Int()
	if err != nil {
		return -1
	}
	return value
}

func (k *kv) SaveAnswer(question, answer string) error {
	question = strings.TrimSpace(question)
	answer = strings.TrimSpace(answer)
	if question == "" || answer == "" {
		return fmt.Errorf("question and answer are required")
	}
	if shouldBypassSemanticCache(question) {
		return nil
	}
	vector, err := k.embedDocument(question)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = k.masterClient.Do(
		ctx, "VSET", question, answer, vectorDim, vectorToString(vector),
	).Result()
	if err != nil {
		return fmt.Errorf("VSET failed: %w", err)
	}
	return nil
}

func (k *kv) GetAnswerWithMeta(question string) (AnswerHit, bool) {
	question = strings.TrimSpace(question)
	if question == "" || k.embedder == nil || shouldBypassSemanticCache(question) {
		return AnswerHit{}, false
	}
	vector, err := k.embedQuery(question)
	if err != nil {
		return AnswerHit{}, false
	}
	hits, err := k.vectorSearch(vector)
	if err != nil || len(hits) == 0 {
		return AnswerHit{}, false
	}
	top := hits[0]
	if top.Score < k.minScore || !criticalTermsCompatible(question, top.Question) {
		return AnswerHit{}, false
	}
	if len(hits) > 1 && top.Score-hits[1].Score < k.minScoreMargin {
		return AnswerHit{}, false
	}
	top.Source = "AICacheDB BGE 语义缓存"
	return top, true
}

func (k *kv) GetAnswer(question string) (string, bool) {
	hit, ok := k.GetAnswerWithMeta(question)
	return hit.Answer, ok
}

func (k *kv) embedDocument(text string) ([]float32, error) {
	if k.embedder == nil {
		return nil, fmt.Errorf("BGE-small embedder is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	vector, err := k.embedder.EmbedDocument(ctx, text)
	return validateVector(vector, err)
}

func (k *kv) embedQuery(text string) ([]float32, error) {
	if k.embedder == nil {
		return nil, fmt.Errorf("BGE-small embedder is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	vector, err := k.embedder.EmbedQuery(ctx, text)
	return validateVector(vector, err)
}

func validateVector(vector []float32, err error) ([]float32, error) {
	if err != nil {
		return nil, err
	}
	if len(vector) != vectorDim {
		return nil, fmt.Errorf("cache vector dimension: got=%d expected=%d", len(vector), vectorDim)
	}
	return vector, nil
}

func (k *kv) vectorSearch(vector []float32) ([]AnswerHit, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	candidateThreshold := k.minScore - k.minScoreMargin
	if candidateThreshold < 0 {
		candidateThreshold = 0
	}
	value, err := k.slaveClient.Do(
		ctx, "VSEARCH", vectorDim, vectorToString(vector),
		k.searchTopK, fmt.Sprintf("%.6f", candidateThreshold),
	).Result()
	if err != nil {
		return nil, fmt.Errorf("VSEARCH failed: %w", err)
	}
	rows, ok := value.([]interface{})
	if !ok {
		return nil, fmt.Errorf("unexpected VSEARCH response %T", value)
	}
	hits := make([]AnswerHit, 0, len(rows))
	for _, row := range rows {
		items, ok := row.([]interface{})
		if !ok || len(items) != 3 {
			continue
		}
		question, err1 := asString(items[0])
		answer, err2 := asString(items[1])
		scoreText, err3 := asString(items[2])
		score, err4 := strconv.ParseFloat(scoreText, 64)
		if err1 == nil && err2 == nil && err3 == nil && err4 == nil {
			hits = append(hits, AnswerHit{Question: question, Answer: answer, Score: score})
		}
	}
	return hits, nil
}

func vectorToString(vector []float32) string {
	var builder strings.Builder
	for index, value := range vector {
		if index > 0 {
			builder.WriteByte(',')
		}
		builder.WriteString(strconv.FormatFloat(float64(value), 'f', 7, 32))
	}
	return builder.String()
}

var criticalTermPattern = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+_.-]{1,}|\d+(?:\.\d+)*`)

var ignoredTerms = map[string]struct{}{
	"the": {}, "and": {}, "what": {}, "how": {}, "why": {}, "is": {},
	"are": {}, "of": {}, "in": {}, "to": {}, "a": {}, "an": {},
}

func criticalTermsCompatible(query, candidate string) bool {
	queryTerms := criticalTerms(query)
	if len(queryTerms) == 0 {
		return true
	}
	candidateTerms := criticalTerms(candidate)
	for term := range queryTerms {
		if isExactCriticalTerm(term) {
			if _, ok := candidateTerms[term]; !ok {
				return false
			}
		}
	}
	for term := range queryTerms {
		if _, ok := candidateTerms[term]; ok {
			return true
		}
	}
	return false
}

func isExactCriticalTerm(term string) bool {
	return strings.ContainsAny(term, "0123456789+_.-")
}

func criticalTerms(text string) map[string]struct{} {
	result := make(map[string]struct{})
	for _, term := range criticalTermPattern.FindAllString(strings.ToLower(text), -1) {
		if _, ignored := ignoredTerms[term]; !ignored {
			result[term] = struct{}{}
		}
	}
	return result
}

func shouldBypassSemanticCache(question string) bool {
	value := strings.ToLower(question)
	for _, marker := range []string{
		"最新", "今天", "当前", "刚刚", "实时", "我的实验", "现在",
		"latest", "today", "current", "real-time", "realtime",
	} {
		if strings.Contains(value, marker) {
			return true
		}
	}
	return false
}

func asString(value interface{}) (string, error) {
	switch item := value.(type) {
	case string:
		return item, nil
	case []byte:
		return string(item), nil
	default:
		return "", fmt.Errorf("cannot convert %T to string", value)
	}
}
