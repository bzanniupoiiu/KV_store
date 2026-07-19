package rag

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type Source struct {
	CitationID  string  `json:"citation_id"`
	ChunkID     string  `json:"chunk_id"`
	PaperID     string  `json:"paper_id"`
	PaperTitle  string  `json:"paper_title"`
	Section     string  `json:"section"`
	ContentType string  `json:"content_type"`
	PageStart   *int    `json:"page_start"`
	PageEnd     *int    `json:"page_end"`
	Text        string  `json:"text"`
	DenseScore  float64 `json:"dense_score"`
	RerankScore float64 `json:"rerank_score"`
}

type EvidenceResponse struct {
	Question       string   `json:"question"`
	Answerable     bool     `json:"answerable"`
	Reason         string   `json:"reason"`
	RetrievedCount int      `json:"retrieved_count"`
	Sources        []Source `json:"sources"`
	Prompt         string   `json:"prompt"`
}

type Client struct {
	baseURL      string
	topK         int
	evidenceTopK int
	httpClient   *http.Client
}

func NewClient(baseURL string, timeout time.Duration, topK, evidenceTopK int) *Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	if topK <= 0 || topK > 20 {
		topK = 20
	}
	if evidenceTopK <= 0 || evidenceTopK > 8 {
		evidenceTopK = 6
	}
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"), topK: topK,
		evidenceTopK: evidenceTopK, httpClient: &http.Client{Timeout: timeout},
	}
}

func (c *Client) Retrieve(ctx context.Context, question string) (EvidenceResponse, error) {
	if c == nil || c.baseURL == "" {
		return EvidenceResponse{}, fmt.Errorf("RAG base URL is empty")
	}
	body, err := json.Marshal(map[string]interface{}{
		"question": question, "top_k": c.topK, "evidence_top_k": c.evidenceTopK,
	})
	if err != nil {
		return EvidenceResponse{}, err
	}
	request, err := http.NewRequestWithContext(
		ctx, http.MethodPost, c.baseURL+"/internal/v1/evidence", bytes.NewReader(body),
	)
	if err != nil {
		return EvidenceResponse{}, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return EvidenceResponse{}, fmt.Errorf("call knowledge-agent: %w", err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return EvidenceResponse{}, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return EvidenceResponse{}, fmt.Errorf("knowledge-agent status=%d body=%s", response.StatusCode, responseBody)
	}
	var result EvidenceResponse
	if err := json.Unmarshal(responseBody, &result); err != nil {
		return EvidenceResponse{}, fmt.Errorf("decode evidence: %w", err)
	}
	if result.Answerable && (result.Prompt == "" || len(result.Sources) == 0) {
		return EvidenceResponse{}, fmt.Errorf("knowledge-agent returned incomplete evidence")
	}
	return result, nil
}
