package embedding

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"

	"github.com/knights-analytics/hugot"
	"github.com/knights-analytics/hugot/options"
	"github.com/knights-analytics/hugot/pipelines"
)

const BGESmallDimension = 512
const bgeSmallQueryInstruction = "为这个句子生成表示以用于检索相关文章："

// Embedder keeps the cache client testable without loading a model in unit tests.
type Embedder interface {
	EmbedDocument(context.Context, string) ([]float32, error)
	EmbedQuery(context.Context, string) ([]float32, error)
}

// BGESmallEmbedder runs BAAI/bge-small-zh-v1.5 from an ONNX export in Go.
type BGESmallEmbedder struct {
	session  *hugot.Session
	pipeline *pipelines.FeatureExtractionPipeline
	mu       sync.Mutex
}

type modelContract struct {
	Model            string `json:"model"`
	Dimension        int    `json:"dimension"`
	Pooling          string `json:"pooling"`
	Normalized       bool   `json:"normalized"`
	QueryInstruction string `json:"query_instruction"`
}

func NewBGESmallEmbedder(ctx context.Context, modelPath, onnxFilename string) (*BGESmallEmbedder, error) {
	if modelPath == "" {
		return nil, fmt.Errorf("BGE-small ONNX model path is empty")
	}
	if onnxFilename == "" {
		onnxFilename = "model.onnx"
	}
	if err := validateModelContract(modelPath); err != nil {
		return nil, err
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var sessionOptions []options.WithOption
	if runtimePath := os.Getenv("ONNXRUNTIME_LIBRARY_PATH"); runtimePath != "" {
		sessionOptions = append(sessionOptions, options.WithOnnxLibraryPath(runtimePath))
	}
	session, err := hugot.NewORTSession(sessionOptions...)
	if err != nil {
		return nil, fmt.Errorf("initialize Hugot ONNX Runtime session (build with -tags ORT): %w", err)
	}
	pipeline, err := hugot.NewPipeline(session, hugot.FeatureExtractionConfig{
		ModelPath:    modelPath,
		Name:         "aicache-bge-small-zh-v1.5",
		OnnxFilename: onnxFilename,
	})
	if err != nil {
		_ = session.Destroy()
		return nil, fmt.Errorf("initialize BGE-small pipeline: %w", err)
	}

	return &BGESmallEmbedder{session: session, pipeline: pipeline}, nil
}

func validateModelContract(modelPath string) error {
	path := filepath.Join(modelPath, "embedding_config.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read BGE-small model contract %s: %w", path, err)
	}
	var contract modelContract
	if err := json.Unmarshal(data, &contract); err != nil {
		return fmt.Errorf("decode BGE-small model contract: %w", err)
	}
	if contract.Model != "BAAI/bge-small-zh-v1.5" ||
		contract.Dimension != BGESmallDimension || contract.Pooling != "cls" ||
		!contract.Normalized || contract.QueryInstruction != bgeSmallQueryInstruction {
		return fmt.Errorf("invalid BGE-small model contract: %+v", contract)
	}
	return nil
}

func (e *BGESmallEmbedder) EmbedDocument(ctx context.Context, text string) ([]float32, error) {
	return e.embed(ctx, text)
}

func (e *BGESmallEmbedder) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	return e.embed(ctx, bgeSmallQueryInstruction+text)
}

func (e *BGESmallEmbedder) embed(ctx context.Context, text string) ([]float32, error) {
	if text == "" {
		return nil, fmt.Errorf("cannot embed empty text")
	}
	// Most local runtimes do not guarantee concurrent access to one session.
	e.mu.Lock()
	result, err := e.pipeline.RunPipeline([]string{text})
	e.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("BGE-small inference: %w", err)
	}
	if len(result.Embeddings) != 1 || len(result.Embeddings[0]) != BGESmallDimension {
		got := 0
		if len(result.Embeddings) > 0 {
			got = len(result.Embeddings[0])
		}
		return nil, fmt.Errorf("BGE-small dimension mismatch: got=%d expected=%d", got, BGESmallDimension)
	}

	vector := append([]float32(nil), result.Embeddings[0]...)
	var squared float64
	for _, value := range vector {
		squared += float64(value * value)
	}
	if squared <= 0 {
		return nil, fmt.Errorf("BGE-small produced a zero vector")
	}
	norm := float32(math.Sqrt(squared))
	for index := range vector {
		vector[index] /= norm
	}
	return vector, nil
}

func (e *BGESmallEmbedder) Close() error {
	if e.session == nil {
		return nil
	}
	return e.session.Destroy()
}
