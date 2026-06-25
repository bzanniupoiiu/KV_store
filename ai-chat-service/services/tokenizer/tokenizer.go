package tokenizer

import (
	"ai-chat-service/pkg/config"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/sashabaranov/go-openai"
)

type tokensInfo struct {
	Code   int    `json:"code"`
	Tokens int    `json:"num_tokens"`
	Msg    string `json:"msg"`
}

var httpClient = &http.Client{
	Timeout: 5 * time.Second,
}

func GetTokens(message *openai.ChatCompletionMessage, model string) (int, error) {
	cnf := config.GetConfig()

	baseURL := strings.TrimRight(cnf.DependOn.Tokenizer.Address, "/")
	url := fmt.Sprintf("%s/tokenizer/%s", baseURL, model)

	info := &tokensInfo{}
	if err := postJSON(url, message, info); err != nil {
		return 0, err
	}

	if info.Code != 200 {
		return 0, fmt.Errorf("tokenizer returned code=%d msg=%s", info.Code, info.Msg)
	}

	return info.Tokens, nil
}

func postJSON(url string, requestData *openai.ChatCompletionMessage, responseData *tokensInfo) error {
	requestBody, err := json.Marshal(requestData)
	if err != nil {
		return err
	}

	resp, err := httpClient.Post(url, "application/json", bytes.NewReader(requestBody))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("tokenizer http status=%d url=%s body=%s", resp.StatusCode, url, string(body))
	}

	if strings.TrimSpace(string(body)) == "" {
		return fmt.Errorf("tokenizer empty response url=%s", url)
	}

	if err := json.Unmarshal(body, responseData); err != nil {
		return fmt.Errorf("tokenizer decode failed url=%s body=%s err=%w", url, string(body), err)
	}

	return nil
}