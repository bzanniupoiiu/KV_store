package embedding

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateModelContract(t *testing.T) {
	directory := t.TempDir()
	valid := `{
        "model":"BAAI/bge-small-zh-v1.5",
        "dimension":512,
        "pooling":"cls",
        "normalized":true,
        "query_instruction":"为这个句子生成表示以用于检索相关文章："
    }`
	if err := os.WriteFile(filepath.Join(directory, "embedding_config.json"), []byte(valid), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateModelContract(directory); err != nil {
		t.Fatalf("valid contract rejected: %v", err)
	}

	invalid := `{"model":"BAAI/bge-small-zh-v1.5","dimension":512,"pooling":"mean","normalized":true}`
	if err := os.WriteFile(filepath.Join(directory, "embedding_config.json"), []byte(invalid), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := validateModelContract(directory); err == nil {
		t.Fatal("mean pooling contract must be rejected")
	}
}
