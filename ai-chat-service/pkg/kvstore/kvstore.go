package kvstore

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"math"

	redis "github.com/redis/go-redis/v9"
)

const (
	vectorDim              = 32
	defaultVectorThreshold = 0.8
)

// AnswerHit 用于返回向量匹配结果
type AnswerHit struct {
	Question string
	Answer   string
	Source   string  // 精确命中 / 语义命中
	Score    float64 // 相似度
}

// KVStore 接口
type KVStore interface {//定义一个kvstore结构体
	Set(key, value string) error
	SetEX(key, value string, expire int) error
	Get(key string) (string, bool)
	Exists(key string) bool
	TTL(key string) int

	GetAnswer(question string) (string, bool)
	GetAnswerWithMeta(question string) (AnswerHit, bool)
	SaveAnswer(question string, answer string) error
}

// kv struct 用于实际 Redis/kvstore 调用
type kv struct {//定义resp
	masterClient *redis.Client
	slaveClient  *redis.Client
}

// NewKVStore 初始化 KVStore，传入主节点和从节点地址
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

// ---------- 普通 KV 功能 ----------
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
	val, _ := toString(res)
	return val, val != ""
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
	n, _ := toInt(res)
	return n
}




// ---------- 向量 KV 功能 ----------
func (k *kv) SaveAnswer(question, answer string) error {
	vector := buildTextVector(question, vectorDim)
	vectorStr := vectorToString(vector)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := k.masterClient.Do(ctx, "VSET", question, answer, vectorDim, vectorStr).Result()//大概是 VSET "什么是HTTP" "HTTP是浏览器和服务器之间通信的协议" 3 "0.12,0.34,0.56"
	return err
}

func (k *kv) GetAnswerWithMeta(question string) (AnswerHit, bool) {
	if hit, ok := k.vgetByKey(question); ok {
		hit.Source = "本地向量库精确命中"
		hit.Score = 1.0
		return hit, true
	}
	if hit, ok := k.vgetByVector(question, defaultVectorThreshold); ok {
		hit.Source = "本地向量库语义命中"
		return hit, true
	}
	return AnswerHit{}, false
}

func (k *kv) GetAnswer(question string) (string, bool) {
	hit, ok := k.GetAnswerWithMeta(question)
	if !ok {
		return "", false
	}
	return hit.Answer, true
}

// 精确查 VGET key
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
	q, _ := toString(arr[0])
	a, _ := toString(arr[1])
	return AnswerHit{Question: q, Answer: a}, true
}

// 语义查 VGET dim vector threshold
func (k *kv) vgetByVector(question string, threshold float64) (AnswerHit, bool) {
	vector := buildTextVector(question, vectorDim)
	vectorStr := vectorToString(vector)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := k.slaveClient.Do(ctx, "VGET", vectorDim, vectorStr, fmt.Sprintf("%.4f", threshold)).Result()
	if err != nil {
		return AnswerHit{}, false
	}
	arr, ok := toSlice(res)
	if !ok || len(arr) < 3 {
		return AnswerHit{}, false
	}
	q, _ := toString(arr[0])
	a, _ := toString(arr[1])
	scoreStr, _ := toString(arr[2])
	score, _ := strconv.ParseFloat(scoreStr, 64)
	return AnswerHit{Question: q, Answer: a, Score: score}, true
}

// ---------- 辅助函数 ----------
func buildTextVector(text string, dim int) []float64 {
	vec := make([]float64, dim)
	text = strings.ToLower(strings.TrimSpace(text))
	runes := []rune(text)
	if len(runes) == 0 {
		return vec
	}
	for i, r := range runes {
		idx := int(uint64(r) % uint64(dim))
		vec[idx] += 1.0
		if i+1 < len(runes) {
			idx2 := int((uint64(r)*131 + uint64(runes[i+1])) % uint64(dim))
			vec[idx2] += 0.5
		}
	}
	var sum float64
	for _, v := range vec {
		sum += v * v
	}
	norm := math.Sqrt(sum)
	if norm == 0 {
		return vec
	}
	for i := range vec {
		vec[i] = vec[i] / norm
	}
	return vec
}

func vectorToString(vec []float64) string {
	var b strings.Builder
	for i, v := range vec {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(strconv.FormatFloat(v, 'f', 6, 64))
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
	default:
		return fmt.Sprintf("%v", t), nil
	}
}

func toBool(v interface{}) bool {
	switch t := v.(type) {
	case int:
		return t != 0
	case int64:
		return t != 0
	case string:
		return t == "1"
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
	default:
		return 0, fmt.Errorf("invalid int conversion")
	}
}

func toSlice(v interface{}) ([]interface{}, bool) {
	arr, ok := v.([]interface{})
	return arr, ok
}