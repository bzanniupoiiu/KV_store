package rag

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRetrieveUsesEvidenceContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/internal/v1/evidence" {
			t.Fatalf("unexpected path %s", request.URL.Path)
		}
		var body map[string]interface{}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["top_k"] != float64(20) {
			t.Fatalf("top_k=%v want=20", body["top_k"])
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{
            "question":"q","answerable":true,"retrieved_count":1,
            "prompt":"Grounded prompt",
            "sources":[{"citation_id":"E1","paper_title":"Paper","section":"Methods","text":"Evidence"}]
        }`))
	}))
	defer server.Close()

	client := NewClient(server.URL, 2*time.Second, 99, 6)
	result, err := client.Retrieve(context.Background(), "q")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Answerable || len(result.Sources) != 1 || result.Sources[0].CitationID != "E1" {
		t.Fatalf("unexpected evidence result: %+v", result)
	}
}

func TestRetrieveSurfacesKnowledgeServiceFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		http.Error(writer, "model unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()

	client := NewClient(server.URL, time.Second, 20, 6)
	if _, err := client.Retrieve(context.Background(), "q"); err == nil {
		t.Fatal("expected retrieval error")
	}
}
