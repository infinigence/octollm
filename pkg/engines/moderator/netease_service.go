package moderator

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/yidun/yidun-golang-sdk/yidun/core/auth"
	"github.com/yidun/yidun-golang-sdk/yidun/core/client"
	v5 "github.com/yidun/yidun-golang-sdk/yidun/service/antispam/text"
	"github.com/yidun/yidun-golang-sdk/yidun/service/antispam/text/v5/check/sync/single"
)

const (
	NeteaseSuggestionRisk    = 2 // Risky
	NeteaseSuggestionSuspect = 1 // Suspect
	NeteaseSuggestionSafe    = 0 // Safe

	ModerationServiceNameNetease = "Netease"
)

// NeteaseModeratorConfig configuration for Netease moderation service
type NeteaseModeratorConfig struct {
	APIKey         string
	APISecret      string
	BusinessID     string
	CheckLabels    []string
	MaxRuneLen     int
	ConnectTimeout *int // Dial and TLS handshake timeout in milliseconds. Nil keeps the SDK default.
	ReadTimeout    *int // Total timeout per HTTP attempt in milliseconds, including connection setup. Nil keeps the SDK default.
	Metrics        ModeratorMetrics
}

// DefaultNeteaseModeratorConfig returns default configuration for Netease moderation service
func DefaultNeteaseModeratorConfig() *NeteaseModeratorConfig {
	return &NeteaseModeratorConfig{
		MaxRuneLen: 10000, // Default length limit for Netease Yidun text moderation
	}
}

type NeteaseModeratorService struct {
	getClient   func() *v5.TextClient
	businessID  string
	checkLabels []string
	maxRuneLen  int
	metrics     ModeratorMetrics
}

var _ TextModeratorService = (*NeteaseModeratorService)(nil)

// NewNeteaseModeratorService creates Netease moderation service with configuration
func NewNeteaseModeratorService(config *NeteaseModeratorConfig) *NeteaseModeratorService {
	if config == nil {
		config = DefaultNeteaseModeratorConfig()
	}

	// Set default length limit if not provided
	maxRuneLen := config.MaxRuneLen
	if maxRuneLen <= 0 {
		maxRuneLen = DefaultNeteaseModeratorConfig().MaxRuneLen
	}

	profile := newNeteaseClientProfile(config)
	return &NeteaseModeratorService{
		getClient: sync.OnceValue(func() *v5.TextClient {
			return v5.NewTextClient(profile)
		}),
		businessID:  config.BusinessID,
		checkLabels: config.CheckLabels,
		maxRuneLen:  maxRuneLen,
		metrics:     config.Metrics,
	}
}

func newNeteaseClientProfile(config *NeteaseModeratorConfig) *client.ClientProfile {
	profile := client.NewClientProfile(auth.NewCredentials(config.APIKey, config.APISecret))
	if config.ConnectTimeout != nil {
		profile.HttpClientConfig.ConnectionTimeoutMs = int64(*config.ConnectTimeout)
	}
	if config.ReadTimeout != nil {
		profile.HttpClientConfig.ResponseTimeoutMs = int64(*config.ReadTimeout)
	}
	return profile
}

func (s *NeteaseModeratorService) Allow(ctx context.Context, text []rune) error {
	beginTime := time.Now()
	runeContentLength := len(text)

	// Record content length
	if s.metrics != nil {
		s.metrics.RecordContentLength(ModerationServiceNameNetease, runeContentLength)
	}

	var result, status string
	defer func() {
		// Record latency and results
		if s.metrics != nil {
			s.metrics.RecordLatency(ModerationServiceNameNetease, time.Since(beginTime))
			s.metrics.RecordResult(ModerationServiceNameNetease, result, status)
		}
	}()

	textStr := string(text)

	// Create moderation request
	request := single.NewTextCheckRequest(s.businessID)

	// Generate request ID (using timestamp)
	requestID := fmt.Sprintf("octollm-%d", time.Now().UnixNano())
	request.SetDataID(requestID)
	request.SetContent(textStr)

	// Set check labels
	if len(s.checkLabels) > 0 {
		checkLabelsStr := strings.Join(s.checkLabels, ",")
		request.SetCheckLabels(checkLabelsStr)
	}

	// Call Netease moderation API
	apiResult, err := s.getClient().SyncCheckText(request)
	if err != nil {
		slog.ErrorContext(ctx, fmt.Sprintf("[NeteaseModeratorService.Allow] SyncCheckText error: %v, request_id: %s", err, requestID))
		result, status = ModerationResultNil, ModerationRequestFailed
		return fmt.Errorf("%w: SyncCheckText: %v", ErrModerationAPIFailed, err)
	}

	// Check HTTP status code
	if apiResult.Code != http.StatusOK {
		slog.WarnContext(ctx, fmt.Sprintf("[NeteaseModeratorService.Allow] netease API returned error code: %d, msg: %s, request_id: %s", apiResult.Code, apiResult.Msg, requestID))
		result, status = ModerationResultNil, ModerationRequestFailed
		return fmt.Errorf("%w: netease API returned error code: %d", ErrModerationAPIFailed, apiResult.Code)
	}

	if apiResult.Result != nil && apiResult.Result.Antispam != nil && apiResult.Result.Antispam.Suggestion != nil {
		suggestion := *apiResult.Result.Antispam.Suggestion

		// Block risky content
		if suggestion == NeteaseSuggestionRisk {
			slog.InfoContext(ctx, fmt.Sprintf("[NeteaseModeratorService.Allow] content blocked by Netease moderator, request_id: %s, suggestion: %d", requestID, suggestion))
			result, status = ModerationResultBlocked, ModerationRequestSuccess
			return fmt.Errorf("%w: Netease suggestion=%d", ErrModerationBlocked, suggestion)
		}

		// Allow content to pass in other cases
		result, status = ModerationResultAllowed, ModerationRequestSuccess
		return nil
	}

	// Log warning but allow content if no moderation result
	slog.WarnContext(ctx, fmt.Sprintf("[NeteaseModeratorService.Allow] no moderation result from Netease API, request_id: %s", requestID))
	result, status = ModerationResultAllowed, ModerationRequestSuccess
	return nil
}

func (s *NeteaseModeratorService) MaxRuneLen() int {
	return s.maxRuneLen
}
