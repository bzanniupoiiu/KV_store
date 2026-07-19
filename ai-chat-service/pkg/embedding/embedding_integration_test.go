package embedding

import (
	"context"
	"math"
	"os"
	"testing"
)

func TestBGESmallONNXIntegration(t *testing.T) {
	modelPath := os.Getenv("BGE_SMALL_INTEGRATION_MODEL_PATH")
	if modelPath == "" {
		t.Skip("set BGE_SMALL_INTEGRATION_MODEL_PATH to run ONNX inference")
	}
	embedder, err := NewBGESmallEmbedder(context.Background(), modelPath, "model.onnx")
	if err != nil {
		t.Fatal(err)
	}
	defer embedder.Close()

	document, err := embedder.EmbedDocument(context.Background(), "高光谱图像分类")
	if err != nil {
		t.Fatal(err)
	}
	query, err := embedder.EmbedQuery(context.Background(), "高光谱图像分类")
	if err != nil {
		t.Fatal(err)
	}
	unrelated, err := embedder.EmbedDocument(context.Background(), "数据库备份与主从复制运维")
	if err != nil {
		t.Fatal(err)
	}
	if len(document) != BGESmallDimension || len(query) != BGESmallDimension {
		t.Fatalf("unexpected dimensions document=%d query=%d", len(document), len(query))
	}
	if math.Abs(vectorNorm(document)-1.0) > 1e-4 || math.Abs(vectorNorm(query)-1.0) > 1e-4 {
		t.Fatal("embeddings must be L2 normalized")
	}
	if cosine(document, query) > 0.999999 {
		t.Fatal("query instruction was not reflected in the query embedding")
	}
	if cosine(query, document) <= cosine(query, unrelated) {
		t.Fatal("related scientific text must rank above unrelated infrastructure text")
	}
}

func vectorNorm(vector []float32) float64 {
	var value float64
	for _, item := range vector {
		value += float64(item * item)
	}
	return math.Sqrt(value)
}

func cosine(left, right []float32) float64 {
	var value float64
	for index := range left {
		value += float64(left[index] * right[index])
	}
	return value
}
