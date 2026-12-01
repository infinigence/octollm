package exprenv_test

import (
	"testing"

	"github.com/expr-lang/expr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infinigence/octollm/pkg/exprenv"
	"github.com/infinigence/octollm/pkg/internal/testhelper"
	"github.com/infinigence/octollm/pkg/octollm"
)

func TestRequestExprEnvRawReqField(t *testing.T) {
	req := testhelper.CreateTestRequest().WithBody(octollm.NewBodyFromBytes([]byte(`{
		"null": null, "flag": false, "number": 0, "text": "", "a.b": true,
		"messages": [{"role": "user", "content": "hello"}]
	}`), nil))
	message := map[string]any{"role": "user", "content": "hello"}
	for _, tc := range []struct {
		path string
		want any
	}{
		{"missing", nil},
		{"null", nil},
		{"flag", false},
		{"number", float64(0)},
		{"text", ""},
		{`a\.b`, true},
		{"messages", []any{message}},
		{"messages.0", message},
		{"messages.0.role", "user"},
		{"messages.1.role", nil},
		{"messages.#", float64(1)},
		{"missing.role", nil},
		{"null.role", nil},
		{"text.role", nil},
		{"messages.role", nil},
	} {
		t.Run(tc.path, func(t *testing.T) {
			assert.Equal(t, tc.want, exprenv.Get(req).ReqEnv.RawReqField(tc.path))
		})
	}
	assert.Nil(t, exprenv.Sentinel.ReqEnv.RawReqField("flag"))
	assert.Nil(t, exprenv.Get(req.ReleaseBody()).ReqEnv.RawReqField("flag"))
	assert.Nil(t, exprenv.Get(req.WithBody(&octollm.UnifiedBody{})).ReqEnv.RawReqField("flag"))
}

func TestRawReqFieldRewriteExpressions(t *testing.T) {
	for _, tc := range []struct {
		key string
		old string
		new string
	}{
		{"chat_template_kwargs.clear_thinking", `rawReq.clear_thinking != nil ? rawReq.clear_thinking : true`,
			`req.RawReqField('clear_thinking') ?? true`},
		{"temperature", `rawReq.do_sample != nil && !rawReq.do_sample ? 0.0 : (rawReq.temperature != nil ? rawReq.temperature : 1.0)`,
			`let doSample = req.RawReqField('do_sample'); doSample != nil && !doSample ? 0.0 : (req.RawReqField('temperature') ?? 1.0)`},
		{"top_p", `rawReq.do_sample != nil && !rawReq.do_sample ? 1.0 : (rawReq.top_p != nil ? rawReq.top_p : 0.95)`,
			`let doSample = req.RawReqField('do_sample'); doSample != nil && !doSample ? 1.0 : (req.RawReqField('top_p') ?? 0.95)`},
		{"reasoning_effort", `rawReq.reasoning_effort in ['low', 'high'] ? rawReq.reasoning_effort : 'max'`,
			`let effort = req.RawReqField('reasoning_effort'); effort in ['low', 'high'] ? effort : 'max'`},
	} {
		t.Run(tc.key, func(t *testing.T) {
			oldProgram, err := expr.Compile(`let rawReq = req.RawReq(); `+tc.old, expr.Env(exprenv.Sentinel))
			require.NoError(t, err)
			newProgram, err := expr.Compile(tc.new, expr.Env(exprenv.Sentinel))
			require.NoError(t, err)
			for _, body := range []string{
				`{}`,
				`{"clear_thinking": null, "do_sample": null, "temperature": null, "top_p": null, "reasoning_effort": null}`,
				`{"clear_thinking": false, "do_sample": false, "temperature": 0.5, "top_p": 0.75, "reasoning_effort": "low"}`,
				`{"clear_thinking": true, "do_sample": true, "temperature": 0, "top_p": 0, "reasoning_effort": "high"}`,
				`{"temperature": 0.7, "top_p": 0.8, "reasoning_effort": "medium"}`,
			} {
				req := testhelper.CreateTestRequest().WithBody(octollm.NewBodyFromBytes([]byte(body), nil))
				want, err := expr.Run(oldProgram, exprenv.Get(req))
				require.NoError(t, err, "body %s", body)
				got, err := expr.Run(newProgram, exprenv.Get(req))
				require.NoError(t, err, "body %s", body)
				assert.Equal(t, want, got, "body %s", body)
			}
		})
	}
}

func TestRequestExprEnvOriginalFormat(t *testing.T) {
	t.Run("reflects the entry format", func(t *testing.T) {
		req := testhelper.CreateTestRequest(testhelper.WithFormat(octollm.APIFormatClaudeMessages))
		env := exprenv.Get(req)
		assert.Equal(t, string(octollm.APIFormatClaudeMessages), env.ReqEnv.OriginalFormat())
	})

	t.Run("stays the entry format after a converter changes req.Format", func(t *testing.T) {
		req := testhelper.CreateTestRequest(testhelper.WithFormat(octollm.APIFormatClaudeMessages))
		req.Format = octollm.APIFormatChatCompletions

		env := exprenv.Get(req)
		assert.Equal(t, string(octollm.APIFormatClaudeMessages), env.ReqEnv.OriginalFormat())
	})

	t.Run("falls back to req.Format when no original-format value is in context", func(t *testing.T) {
		req := octollm.NewEmptyRequest(testhelper.CreateTestRequest().Context())
		req.Format = octollm.APIFormatChatCompletions

		env := exprenv.Get(req)
		assert.Equal(t, string(octollm.APIFormatChatCompletions), env.ReqEnv.OriginalFormat())
	})

	t.Run("sentinel env does not panic", func(t *testing.T) {
		assert.Equal(t, string(octollm.APIFormatUnknown), exprenv.Sentinel.ReqEnv.OriginalFormat())
	})
}
