package moderator

import (
	"testing"

	"github.com/stretchr/testify/require"
	yidunhttp "github.com/yidun/yidun-golang-sdk/yidun/core/http"
)

func TestNeteaseClientTimeouts(t *testing.T) {
	connect, read := 350, 1200
	defaults := yidunhttp.DefaultHttpClientConfig()
	for _, tt := range []struct {
		name                  string
		config                NeteaseModeratorConfig
		wantConnect, wantRead int64
	}{
		{"defaults", NeteaseModeratorConfig{}, defaults.ConnectionTimeoutMs, defaults.ResponseTimeoutMs},
		{"connect only", NeteaseModeratorConfig{ConnectTimeout: &connect}, 350, defaults.ResponseTimeoutMs},
		{"read only", NeteaseModeratorConfig{ReadTimeout: &read}, defaults.ConnectionTimeoutMs, 1200},
		{"both", NeteaseModeratorConfig{ConnectTimeout: &connect, ReadTimeout: &read}, 350, 1200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := newNeteaseClientProfile(&tt.config).HttpClientConfig
			require.Equal(t, tt.wantConnect, cfg.ConnectionTimeoutMs)
			require.Equal(t, tt.wantRead, cfg.ResponseTimeoutMs)
		})
	}
}

func TestNeteaseModeratorReusesClient(t *testing.T) {
	s := NewNeteaseModeratorService(&NeteaseModeratorConfig{APIKey: "key", APISecret: "secret"})
	require.Same(t, s.getClient(), s.getClient())
}
