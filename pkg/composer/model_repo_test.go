package composer

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/goccy/go-yaml"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/infinigence/octollm/pkg/octollm"
	"github.com/infinigence/octollm/pkg/types/openai"
)

type responsesTestTransport func(*http.Request) (*http.Response, error)

func (transport responsesTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestModelRepoFileBased_ResponsesStreamReadError(t *testing.T) {
	repo := NewModelRepoFileBased(WithTransportWrapper(func(http.RoundTripper) http.RoundTripper {
		return responsesTestTransport(func(req *http.Request) (*http.Response, error) {
			require.NoError(t, req.Body.Close())
			upstream := io.MultiReader(
				strings.NewReader("data: "+`{"id":"read-error","choices":[{"delta":{"content":"partial"},"finish_reason":"stop"}]}`+"\n\n"),
				iotest.ErrReader(io.ErrUnexpectedEOF),
			)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}},
				Body:       io.NopCloser(upstream),
			}, nil
		})
	}))
	engine, err := repo.BuildEngineByBackend(&Backend{BaseURL: "http://upstream.test", ConvertToResponses: "from_chat"})
	require.NoError(t, err)
	httpReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
	require.NoError(t, err)
	req := octollm.NewRequest(httpReq, octollm.APIFormatResponses)
	req.Body = octollm.NewBodyFromBytes([]byte(`{"model":"think","stream":true,"input":"hi"}`), &octollm.JSONParser[openai.ResponsesRequest]{})

	resp, err := engine.Process(req)
	require.NoError(t, err)
	require.NotNil(t, resp.Stream)
	defer resp.Stream.Close()
	var last []byte
	for chunk := range resp.Stream.Chan() {
		last, err = chunk.Body.Bytes()
		require.NoError(t, err)
	}
	require.Equal(t, "response.failed", gjson.GetBytes(last, "type").String())
	require.Equal(t, "upstream Chat Completions stream read failed", gjson.GetBytes(last, "response.error.message").String())
}

func TestModelRepoFileBased_ResponsesReasoningOptions(t *testing.T) {
	var config ConfigFile
	require.NoError(t, yaml.Unmarshal([]byte(`
backends:
  shared:
    base_url: "http://upstream.test"
    convert_to_responses: from_chat
    responses_reasoning_output: raw
    responses_reasoning_replay: preserve
models:
  strict:
    backends:
      default:1:
        use: shared
        responses_reasoning_replay: "off"
  defaults:
    backends:
      default:1:
        base_url: "http://upstream.test"
        convert_to_responses: from_chat
`), &config))
	var upstreamRequest []byte
	repo := NewModelRepoFileBased(WithTransportWrapper(func(http.RoundTripper) http.RoundTripper {
		return responsesTestTransport(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			require.Equal(t, "/v1/chat/completions", req.URL.Path)
			var err error
			upstreamRequest, err = io.ReadAll(req.Body)
			require.NoError(t, err)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{
					"id":"resp","model":"think","choices":[{"finish_reason":"stop","message":{
						"role":"assistant","reasoning_content":"thought","content":"answer"
					}}]
				}`)),
			}, nil
		})
	}))
	require.NoError(t, repo.UpdateFromConfig(&config))

	testCases := []struct {
		model, replay, kind string
	}{
		{model: "strict", kind: "reasoning_text"},
		{model: "defaults", replay: "history", kind: "summary_text"},
	}
	for _, tc := range testCases {
		t.Run(tc.model, func(t *testing.T) {
			engine, err := repo.GetEngine(tc.model, "default:1")
			require.NoError(t, err)
			httpReq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/responses", nil)
			require.NoError(t, err)
			req := octollm.NewRequest(httpReq, octollm.APIFormatResponses)
			req.Body = octollm.NewBodyFromBytes([]byte(`{"model":"think","input":[
				{"type":"reasoning","summary":[{"type":"summary_text","text":"history"}]},
				{"role":"assistant","content":"answer"}
			]}`), &octollm.JSONParser[openai.ResponsesRequest]{})

			resp, err := engine.Process(req)
			require.NoError(t, err)
			data, err := resp.Body.Bytes()
			require.NoError(t, err)
			require.Equal(t, tc.replay, gjson.GetBytes(upstreamRequest, "messages.0.reasoning_content").String())
			if tc.kind == "summary_text" {
				require.Equal(t, tc.kind, gjson.GetBytes(data, "output.0.summary.0.type").String())
			} else {
				require.Equal(t, tc.kind, gjson.GetBytes(data, "output.0.content.0.type").String())
			}
		})
	}
}
