package composer

import (
	"fmt"
	"os"

	"github.com/goccy/go-yaml"

	"github.com/infinigence/octollm/pkg/engines"
)

const (
	ModelAccessPublic   = "public"
	ModelAccessInternal = "internal"
	ModelAccessPrivate  = "private"
)

type Model struct {
	// Name     string              `json:"name" yaml:"name"`
	Access           string              `json:"access" yaml:"access"` // public(w/o authN), internal(authN required), private(authN+Z)
	Backends         map[string]*Backend `json:"backends" yaml:"backends"`
	DefaultOrgLimits *LimitsConfig       `json:"default_org_limits" yaml:"default_org_limits"` // only for internal or private
	DefaultRules     RuleList            `json:"default_rules" yaml:"default_rules"`

	// rewrites effective for all backends
	RequestRewrites     *engines.RewritePolicy `json:"request_rewrites" yaml:"request_rewrites"`
	ResponseRewrites    *engines.RewritePolicy `json:"response_rewrites" yaml:"response_rewrites"`
	StreamChunkRewrites *engines.RewritePolicy `json:"stream_chunk_rewrites" yaml:"stream_chunk_rewrites"`

	RepeatDetection *RepeatDetectionConfig `json:"repeat_detection" yaml:"repeat_detection"`
}

type RepeatDetectionConfig struct {
	Enabled             bool   `json:"enabled" yaml:"enabled"`                             // whether to enable repeat detection
	MinRepeatLen        int    `json:"min_repeat_len" yaml:"min_repeat_len"`               // minimum repeat length
	MaxRepeatLen        int    `json:"max_repeat_len" yaml:"max_repeat_len"`               // maximum repeat length
	RepeatThreshold     int    `json:"repeat_threshold" yaml:"repeat_threshold"`           // repeat threshold
	BlockOnDetect       bool   `json:"block_on_detect" yaml:"block_on_detect"`             // whether to block on detect (default false, only log no block)
	BlockMessage        string `json:"block_message" yaml:"block_message"`                 // block message
	ModerateStreamEvery int    `json:"moderate_stream_every" yaml:"moderate_stream_every"` // stream detection frequency (every N chunks)
}

type Backend struct {
	Use                     string            `json:"use" yaml:"use"` // references a global backend config
	BaseURL                 string            `json:"base_url" yaml:"base_url"`
	HTTPProxy               *string           `json:"http_proxy" yaml:"http_proxy"`
	APIKey                  *string           `json:"api_key" yaml:"api_key"`
	AnthropicAPIKeyAsBearer *bool             `json:"anthropic_api_key_as_bearer" yaml:"anthropic_api_key_as_bearer"`
	GoogleAPIKeyAsBearer    *bool             `json:"google_api_key_as_bearer" yaml:"google_api_key_as_bearer"`
	ExtraHeaders            map[string]string `json:"extra_headers" yaml:"extra_headers"`
	ExtraHeadersByExpr      map[string]string `json:"extra_headers_by_expr" yaml:"extra_headers_by_expr"`
	PassThroughHeaders      []string          `json:"pass_through_headers" yaml:"pass_through_headers"`
	URLPathChat             *string           `json:"url_path_chat" yaml:"url_path_chat"`
	URLPathCompletions      *string           `json:"url_path_completions" yaml:"url_path_completions"`
	URLPathMessages         *string           `json:"url_path_messages" yaml:"url_path_messages"`
	URLPathVertex           *string           `json:"url_path_vertex" yaml:"url_path_vertex"`
	URLPathEmbedding        *string           `json:"url_path_embedding" yaml:"url_path_embedding"`
	URLPathRerank           *string           `json:"url_path_rerank" yaml:"url_path_rerank"`
	URLPathResponses        *string           `json:"url_path_responses" yaml:"url_path_responses"`
	URLPathSystemOne        *string           `json:"url_path_systemone" yaml:"url_path_systemone"`
	URLPathDecisions        *string           `json:"url_path_decisions" yaml:"url_path_decisions"`
	RequestCompression      string            `json:"request_compression" yaml:"request_compression"` // "gzip" or empty for no compression

	ConvertToChat      string `json:"convert_to_chat" yaml:"convert_to_chat"`           // "from_messages" or "from_vertex"
	ConvertToMessages  string `json:"convert_to_messages" yaml:"convert_to_messages"`   // "from_chat" or "from_vertex"
	ConvertToResponses string `json:"convert_to_responses" yaml:"convert_to_responses"` // "from_chat"
	ConvertToVertex    string `json:"convert_to_vertex" yaml:"convert_to_vertex"`       // "from_chat" or "from_messages"

	ResponsesReasoningOutput string `json:"responses_reasoning_output,omitempty" yaml:"responses_reasoning_output,omitempty"`
	ResponsesReasoningReplay string `json:"responses_reasoning_replay,omitempty" yaml:"responses_reasoning_replay,omitempty"`

	RequestRewrites     *engines.RewritePolicy `json:"request_rewrites" yaml:"request_rewrites"`
	ResponseRewrites    *engines.RewritePolicy `json:"response_rewrites" yaml:"response_rewrites"`
	StreamChunkRewrites *engines.RewritePolicy `json:"stream_chunk_rewrites" yaml:"stream_chunk_rewrites"`

	PostRequestRewrites *engines.RewritePolicy `json:"post_request_rewrites" yaml:"post_request_rewrites"`
}

type RuleList []*RuleConfig

type RuleConfig struct {
	Name           string              `json:"name" yaml:"name"`
	MatchExpr      string              `json:"match" yaml:"match"`
	AddTags        map[string]string   `json:"add_tags" yaml:"add_tags"`
	Deny           *engines.DenyEngine `json:"deny" yaml:"deny"`
	RuleLimits     *LimitsConfig       `json:"rule_limits" yaml:"rule_limits"`
	ForwardWeights map[string]int      `json:"forward_weights" yaml:"forward_weights"`
}

type LimitsConfig struct {
	TPM               int  `json:"tpm" yaml:"tpm"`
	RPM               int  `json:"rpm" yaml:"rpm"`
	TPD               int  `json:"tpd" yaml:"tpd"`
	RPD               int  `json:"rpd" yaml:"rpd"`
	Concurrency       int  `json:"concurrency" yaml:"concurrency"`
	DenyWhenExceeding bool `json:"deny_when_exceeding" yaml:"deny_when_exceeding"` // only apply to rule_limits
}

type UserOrg struct {
	APIKeys map[string]string              `json:"api_keys" yaml:"api_keys"`
	Models  map[string]*UserOrgModelConfig `json:"models" yaml:"models"`
}

type UserOrgModelConfig struct {
	OrgLimits *LimitsConfig `json:"org_limits" yaml:"org_limits"`
	Rules     RuleList      `json:"rules" yaml:"rules"`
}

type ConfigFile struct {
	GlobalBackends map[string]*Backend `json:"backends" yaml:"backends"`
	Models         map[string]*Model   `json:"models" yaml:"models"`
	Users          map[string]*UserOrg `json:"users" yaml:"users"`

	ListenAddr string `json:"listen_addr" yaml:"listen_addr"`
	PprofAddr  string `json:"pprof_addr" yaml:"pprof_addr"`
}

func ReadConfigFile(path string) (*ConfigFile, error) {
	yamlFile, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	cfg := &ConfigFile{}
	if err := yaml.Unmarshal(yamlFile, cfg); err != nil {
		return nil, fmt.Errorf("failed to unmarshal config file: %w", err)
	}

	return cfg, nil
}
