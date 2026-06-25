package kvstore

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	redis "github.com/redis/go-redis/v9"
)

const (
	// 使用 HashingVectorizer / hashing trick 思路构建轻量文本向量。
	// 256 维比 32 维哈希冲突更少，同时不会显著增加 VSET/VGET 传输成本。
	vectorDim = 256

	// 语义命中阈值。
	// HashingVectorizer 不是深度语义模型，阈值不宜过低，否则容易误命中。
	// 建议先用 0.85；如果命中过少，可降到 0.80。
	defaultVectorThreshold = 0.93
)

// AnswerHit 表示缓存命中的结果。
type AnswerHit struct {
	Question string
	Answer   string
	Source   string
	Score    float64
}

// KVStore 是 ai-chat-service 访问 AICacheDB 的统一接口。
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

// kv 是 AICacheDB RESP 客户端封装。
// masterClient：写主节点，用于 RSET / RSETEX / VSET。
// slaveClient：读从节点，用于 RGET / REXIST / RTTL / VGET。
type kv struct {
	masterClient *redis.Client
	slaveClient  *redis.Client
}

// NewKVStore 创建 AICacheDB 客户端。
func NewKVStore(masterAddr, slaveAddr string) KVStore {
	master := redis.NewClient(&redis.Options{
		Addr:     masterAddr,
		Password: "",
		DB:       0,
	})

	slave := redis.NewClient(&redis.Options{
		Addr:     slaveAddr,
		Password: "",
		DB:       0,
	})

	return &kv{
		masterClient: master,
		slaveClient:  slave,
	}
}

// ============================================================
// 轻量文本向量化：HashingVectorizer / hashing trick
// ============================================================
//
// 设计目标：
// 1. 不依赖 ONNX Runtime；
// 2. 不依赖模型文件；
// 3. 不依赖高版本 Go；
// 4. 稳定打通 AICacheDB 的 VSET/VGET 向量缓存链路；
// 5. 后续可以平滑替换为独立 embedding-service。
//
// 特征设计：
// - unigram：单个 token；
// - bigram：相邻两个 token，增强短语约束；
// - trigram：相邻三个 token，增强技术组合约束；
// - signed hashing：降低哈希冲突带来的单向偏差；
// - L2 normalize：便于 C 端余弦相似度计算。
//
// 示例：
// “写红黑树代码” 和 “写 C++ 版本红黑树代码”
// 会因为 c++、版本、bigram/trigram 特征不同而产生向量差异。

var splitRegexp = regexp.MustCompile(`[a-zA-Z_][a-zA-Z0-9_]*|\d+|[\p{Han}]`)

// buildTextVector 将文本转换成固定维度向量。
func buildTextVector(text string, dim int) []float32 {
	vec := make([]float32, dim)

	text = normalizeText(text)
	if text == "" {
		return vec
	}

	tokens := tokenize(text)
	if len(tokens) == 0 {
		return vec
	}

	// unigram 特征
	for _, tok := range tokens {
		addToken(vec, tok, 1.0)
	}

	// bigram 特征：增强短语信息
	for i := 0; i+1 < len(tokens); i++ {
		addToken(vec, tokens[i]+"_"+tokens[i+1], 0.8)
	}

	// trigram 特征：增强技术约束组合
	for i := 0; i+2 < len(tokens); i++ {
		addToken(vec, tokens[i]+"_"+tokens[i+1]+"_"+tokens[i+2], 0.5)
	}

	l2Normalize(vec)
	return vec
}

// normalizeText 做基础文本归一化。
// 保留：英文字母、数字、下划线、中文。
// 其他符号转为空格。
func normalizeText(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ToLower(s)

	var b strings.Builder

	for _, r := range s {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '_':
			b.WriteRune(r)
		case unicode.Is(unicode.Han, r):
			b.WriteRune(r)
		default:
			b.WriteRune(' ')
		}
	}

	return strings.Join(strings.Fields(b.String()), " ")
}

// tokenize 切分 token。
// 支持：
// 1. 英文/代码标识符，例如 grpc、epoll、red_black_tree；
// 2. 数字；
// 3. 中文单字。
func tokenize(s string) []string {
	return splitRegexp.FindAllString(s, -1)
}

// addToken 使用 hashing trick 将 token 映射到固定维度。
func addToken(vec []float32, token string, weight float32) {
	if token == "" || len(vec) == 0 {
		return
	}

	idx := hashIndex(token, len(vec))
	sign := hashSign(token)

	vec[idx] += sign * weight
}

// hashIndex 计算 token 对应的向量维度下标。
func hashIndex(token string, dim int) int {
	h := fnv.New64a()
	_, _ = h.Write([]byte(token))

	return int(h.Sum64() % uint64(dim))
}

// hashSign 使用 signed hashing。
// 相同 token 的符号稳定，不同 token 可能为正或负，降低哈希冲突偏差。
func hashSign(token string) float32 {
	h := fnv.New64()
	_, _ = h.Write([]byte(token))

	if h.Sum64()%2 == 0 {
		return 1.0
	}

	return -1.0
}

// l2Normalize 对向量做 L2 归一化。
func l2Normalize(vec []float32) {
	var norm float64

	for _, v := range vec {
		norm += float64(v * v)
	}

	if norm == 0 {
		return
	}

	scale := float32(math.Sqrt(norm))
	for i := range vec {
		vec[i] /= scale
	}
}

// ============================================================
// 普通 KV 功能：RSET / RGET / REXIST / RSETEX / RTTL
// ============================================================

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

	res, err := k.slaveClient.Do(ctx, "RGET", key).Result()
	if err != nil {
		return "", false
	}

	val, err := toString(res)
	if err != nil || val == "" {
		return "", false
	}

	return val, true
}

func (k *kv) Exists(key string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := k.slaveClient.Do(ctx, "REXIST", key).Result()
	if err != nil {
		return false
	}

	return toBool(res)
}

func (k *kv) TTL(key string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := k.slaveClient.Do(ctx, "RTTL", key).Result()
	if err != nil {
		return -1
	}

	n, err := toInt(res)
	if err != nil {
		return -1
	}

	return n
}

// ============================================================
// 向量缓存功能：VSET / VGET
// ============================================================

// SaveAnswer 将问题、回答、问题向量写入 AICacheDB。
// 写入路径：Master -> VSET。
func (k *kv) SaveAnswer(question string, answer string) error {
	question = strings.TrimSpace(question)
	answer = strings.TrimSpace(answer)

	if question == "" {
		return fmt.Errorf("empty question")
	}
	if answer == "" {
		return fmt.Errorf("empty answer")
	}

	vector := buildTextVector(question, vectorDim)
	vectorStr := vectorToString(vector)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// AICacheDB:
	// VSET <question> <answer> <dim> <vector>
	_, err := k.masterClient.Do(
		ctx,
		"VSET",
		question,
		answer,
		len(vector),
		vectorStr,
	).Result()

	if err != nil {
		return fmt.Errorf("VSET failed: %w", err)
	}

	return nil
}

// GetAnswerWithMeta 查询答案。
// 读取路径：Slave -> VGET。
// 查询顺序：
// 1. VGET question 精确查询；
// 2. VGET dim vector threshold 语义查询。
func (k *kv) GetAnswerWithMeta(question string) (AnswerHit, bool) {
	question = strings.TrimSpace(question)
	if question == "" {
		return AnswerHit{}, false
	}

	// 1. 精确查询
	if hit, ok := k.vgetByKey(question); ok {
		hit.Source = "本地向量库精确命中"
		hit.Score = 1.0
		return hit, true
	}

	// 2. 向量相似查询
	if hit, ok := k.vgetByVector(question, defaultVectorThreshold); ok {
		hit.Source = "本地向量库语义命中"
		return hit, true
	}

	return AnswerHit{}, false
}

// GetAnswer 只返回答案内容。
func (k *kv) GetAnswer(question string) (string, bool) {
	hit, ok := k.GetAnswerWithMeta(question)
	if !ok {
		return "", false
	}

	return hit.Answer, true
}

// vgetByKey 精确查询：VGET <question>
func (k *kv) vgetByKey(question string) (AnswerHit, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := k.slaveClient.Do(ctx, "VGET", question).Result()
	if err != nil {
		return AnswerHit{}, false
	}

	arr, ok := toSlice(res)
	if !ok || len(arr) < 2 {
		return AnswerHit{}, false
	}

	q, err1 := toString(arr[0])
	a, err2 := toString(arr[1])
	if err1 != nil || err2 != nil || q == "" || a == "" {
		return AnswerHit{}, false
	}

	return AnswerHit{
		Question: q,
		Answer:   a,
		Score:    1.0,
	}, true
}

// vgetByVector 语义查询：VGET <dim> <vector> <threshold>
func (k *kv) vgetByVector(question string, threshold float64) (AnswerHit, bool) {
	vector := buildTextVector(question, vectorDim)
	vectorStr := vectorToString(vector)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	res, err := k.slaveClient.Do(
		ctx,
		"VGET",
		len(vector),
		vectorStr,
		fmt.Sprintf("%.4f", threshold),
	).Result()

	if err != nil {
		return AnswerHit{}, false
	}

	arr, ok := toSlice(res)
	if !ok || len(arr) < 3 {
		return AnswerHit{}, false
	}

	q, err1 := toString(arr[0])
	a, err2 := toString(arr[1])
	scoreStr, err3 := toString(arr[2])

	if err1 != nil || err2 != nil || err3 != nil || q == "" || a == "" {
		return AnswerHit{}, false
	}

	score, err := strconv.ParseFloat(scoreStr, 64)
	if err != nil {
		return AnswerHit{}, false
	}

	return AnswerHit{
		Question: q,
		Answer:   a,
		Score:    score,
	}, true
}

// ============================================================
// 辅助函数
// ============================================================

func vectorToString(vec []float32) string {
	var b strings.Builder

	for i, v := range vec {
		if i > 0 {
			b.WriteString(",")
		}

		b.WriteString(strconv.FormatFloat(float64(v), 'f', 6, 32))
	}

	return b.String()
}

func toString(v interface{}) (string, error) {
	switch t := v.(type) {
	case string:
		return t, nil
	case []byte:
		return string(t), nil
	case fmt.Stringer:
		return t.String(), nil
	case int:
		return strconv.Itoa(t), nil
	case int64:
		return strconv.FormatInt(t, 10), nil
	case float64:
		return strconv.FormatFloat(t, 'f', 6, 64), nil
	case nil:
		return "", fmt.Errorf("nil value")
	default:
		return fmt.Sprintf("%v", t), nil
	}
}

func toBool(v interface{}) bool {
	switch t := v.(type) {
	case bool:
		return t
	case int:
		return t != 0
	case int64:
		return t != 0
	case string:
		return t == "1" || strings.EqualFold(t, "true")
	case []byte:
		s := string(t)
		return s == "1" || strings.EqualFold(s, "true")
	default:
		return false
	}
}

func toInt(v interface{}) (int, error) {
	switch t := v.(type) {
	case int:
		return t, nil
	case int64:
		return int(t), nil
	case string:
		return strconv.Atoi(t)
	case []byte:
		return strconv.Atoi(string(t))
	default:
		return 0, fmt.Errorf("invalid int conversion: %T", v)
	}
}

func toSlice(v interface{}) ([]interface{}, bool) {
	arr, ok := v.([]interface{})
	return arr, ok
}
