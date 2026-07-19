package config

import (
	"github.com/spf13/viper"
	"log"
	"strings"
)

type Config struct {
	Server struct {
		IP          string
		Port        int
		AccessToken string
	}
	Log struct {
		Level   string
		LogPath string `mapstructure:"logPath"`
	} `mapstructure:"log"`
	Chat struct {
		ApiKey            string  `mapstructure:"api_key"`
		BaseUrl           string  `mapstructure:"base_url"`
		Model             string  `mapstructure:"model"`
		MaxTokens         int     `mapstructure:"max_tokens"`
		Temperature       float32 `mapstructure:"temperature"`
		TopP              float32 `mapstructure:"top_p"`
		PresencePenalty   float32 `mapstructure:"presence_penalty"`
		FrequencyPenalty  float32 `mapstructure:"frequency_penalty"`
		BotDesc           string  `mapstructure:"bot_desc"`
		MinResponseTokens int     `mapstructure:"min_response_tokens"`
		ContextTTL        int     `mapstructure:"context_ttl"`
		ContextLen        int     `mapstructure:"context_len"`
	}

	KVStore struct {
		MasterAddr     string  `mapstructure:"master_addr"`
		SlaveAddr      string  `mapstructure:"slave_addr"`
		ModelPath      string  `mapstructure:"model_path"`
		ONNXFilename   string  `mapstructure:"onnx_filename"`
		SearchTopK     int     `mapstructure:"search_top_k"`
		MinScore       float64 `mapstructure:"min_score"`
		MinScoreMargin float64 `mapstructure:"min_score_margin"`
	} `mapstructure:"kvstore"`

	RAG struct {
		BaseURL      string `mapstructure:"base_url"`
		TimeoutMS    int    `mapstructure:"timeout_ms"`
		TopK         int    `mapstructure:"top_k"`
		EvidenceTopK int    `mapstructure:"evidence_top_k"`
	} `mapstructure:"rag"`

	DependOn struct {
		Sensitive struct {
			Address     string
			AccessToken string
		}
		Keywords struct {
			Address     string
			AccessToken string
		}
		Tokenizer struct {
			Address string
		}
	}
}

var conf *Config

func InitConfig(filePath string, typ ...string) {
	v := viper.New()
	v.SetConfigFile(filePath)
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()
	_ = v.BindEnv("chat.api_key", "DEEPSEEK_API_KEY")
	if len(typ) > 0 {
		v.SetConfigType(typ[0])
	}
	err := v.ReadInConfig()
	if err != nil {
		log.Fatal(err)
	}
	conf = &Config{}
	err = v.Unmarshal(conf)
	if err != nil {
		log.Fatal(err)
	}

}

func GetConfig() *Config {
	return conf
}
