package kvstore

import "testing"

func TestCriticalTermsCompatibleRequiresTechnicalIdentifiers(t *testing.T) {
	tests := []struct {
		name      string
		query     string
		candidate string
		want      bool
	}{
		{"same C++ topic", "C++ memory model", "Explain the C++ memory model", true},
		{"different language", "C++ memory model", "Explain the Java memory model", false},
		{"different model version", "ResNet50 accuracy", "ResNet101 accuracy", false},
		{"Chinese semantic query", "解释高光谱图像分类", "高光谱分类方法", true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := criticalTermsCompatible(test.query, test.candidate); got != test.want {
				t.Fatalf("criticalTermsCompatible()=%v want=%v", got, test.want)
			}
		})
	}
}

func TestTimeSensitiveQuestionsBypassSemanticCache(t *testing.T) {
	for _, question := range []string{"最新的实验结果", "today's benchmark", "当前模型状态"} {
		if !shouldBypassSemanticCache(question) {
			t.Fatalf("expected cache bypass for %q", question)
		}
	}
	if shouldBypassSemanticCache("解释 acquire release 内存序") {
		t.Fatal("stable technical question should remain cacheable")
	}
}

func TestValidateVectorRejectsWrongDimension(t *testing.T) {
	if _, err := validateVector(make([]float32, vectorDim-1), nil); err == nil {
		t.Fatal("expected dimension error")
	}
	if _, err := validateVector(make([]float32, vectorDim), nil); err != nil {
		t.Fatalf("unexpected dimension error: %v", err)
	}
}
