package converter

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/infinigence/octollm/pkg/octollm"
	"github.com/infinigence/octollm/pkg/types/openai"
)

func testChatCompletionToResponses_NonStream(t *testing.T, responsesReqJSON, expectedChatReqJSON, chatRespJSON, expectedResponsesRespJSON string) {
	ctx := context.Background()

	httpReq, err := http.NewRequestWithContext(ctx, "POST", "http://localhost/v1/responses", nil)
	require.NoError(t, err)

	req := octollm.NewRequest(httpReq, octollm.APIFormatResponses)
	req.Body = octollm.NewBodyFromBytes(
		[]byte(responsesReqJSON),
		&octollm.JSONParser[openai.ResponsesRequest]{},
	)

	mockEng := newMockEngine(t)
	mockEng.expectedRequestCheck = func(t *testing.T, req *octollm.Request) {
		assert.Equal(t, octollm.APIFormatChatCompletions, req.Format)
		bytes, err := req.Body.Bytes()
		require.NoError(t, err)
		assert.JSONEq(t, expectedChatReqJSON, string(bytes))
	}
	mockEng.responseToReturn = &octollm.Response{
		StatusCode: 200,
		Header:     http.Header{},
		Body: octollm.NewBodyFromBytes(
			[]byte(chatRespJSON),
			&octollm.JSONParser[openai.ChatCompletionResponse]{},
		),
	}

	converter := NewChatCompletionToResponses(mockEng)
	resp, err := converter.Process(req)
	require.NoError(t, err)
	require.NotNil(t, resp)

	respBytes, err := resp.Body.Bytes()
	require.NoError(t, err)
	assert.JSONEq(t, expectedResponsesRespJSON, string(respBytes))
}

func TestChatCompletionToResponses_NonStream_SimpleText(t *testing.T) {
	responsesReqJSON := `{
		"model": "gpt-4o",
		"instructions": "You are helpful.",
		"input": [{"role": "user", "content": [{"type": "input_text", "text": "Hello"}]}]
	}`
	expectedChatReqJSON := `{
		"model": "gpt-4o",
		"messages": [
			{"role": "system", "content": "You are helpful."},
			{"role": "user", "content": [{"type": "text", "text": "Hello"}]}
		]
	}`
	chatRespJSON := `{
		"id": "c1", "object": "chat.completion", "created": 1, "model": "gpt-4o",
		"choices": [{"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": "Hi!"}}],
		"usage": {"prompt_tokens": 10, "completion_tokens": 2, "total_tokens": 12}
	}`
	expectedResponsesRespJSON := `{
		"id": "c1", "object": "response", "created_at": 1, "status": "completed", "model": "gpt-4o",
		"output": [{"id": "msg_c1_0", "type": "message", "role": "assistant", "status": "completed", "content": [{"type": "output_text", "text": "Hi!", "annotations": []}]}],
		"usage": {"input_tokens": 10, "output_tokens": 2, "total_tokens": 12}
	}`

	testChatCompletionToResponses_NonStream(t, responsesReqJSON, expectedChatReqJSON, chatRespJSON, expectedResponsesRespJSON)
}

func testChatCompletionToResponses_convertRequestBody(t *testing.T, responsesReqJSON, expectedChatReqJSON string) {
	t.Helper()
	assert.JSONEq(t, expectedChatReqJSON, convertResponsesRequestJSON(t, NewChatCompletionToResponses(nil), responsesReqJSON))
}

func convertResponsesRequestJSON(t *testing.T, converter *ChatCompletionToResponses, responsesReqJSON string) string {
	t.Helper()
	body := octollm.NewBodyFromBytes([]byte(responsesReqJSON), &octollm.JSONParser[openai.ResponsesRequest]{})
	newBody, err := converter.convertRequestBody(t.Context(), body)
	require.NoError(t, err)

	bytes, err := newBody.Bytes()
	require.NoError(t, err)
	return string(bytes)
}

// TestChatCompletionToResponses_convertRequestBody_ReplayedOutput covers the stateless
// multi-turn pattern: the client appends the previous response's output items to `input`.
// An assistant message there carries output_text parts, which must survive the conversion
// rather than dropping the whole turn.
func TestChatCompletionToResponses_convertRequestBody_ReplayedOutput(t *testing.T) {
	responsesReqJSON := `{
		"model": "gpt-4o",
		"input": [
			{"role": "user", "content": [{"type": "input_text", "text": "What is the weather?"}]},
			{"type": "message", "id": "msg_1", "role": "assistant", "content": [{"type": "output_text", "annotations": [], "text": "It is sunny in Beijing."}]},
			{"role": "user", "content": [{"type": "input_text", "text": "Thanks!"}]}
		]
	}`
	expectedChatReqJSON := `{
		"model": "gpt-4o",
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "What is the weather?"}]},
			{"role": "assistant", "content": [{"type": "text", "text": "It is sunny in Beijing."}]},
			{"role": "user", "content": [{"type": "text", "text": "Thanks!"}]}
		]
	}`

	testChatCompletionToResponses_convertRequestBody(t, responsesReqJSON, expectedChatReqJSON)
}

// TestChatCompletionToResponses_convertRequestBody_DeveloperRole covers the higher-precedence
// instruction role: a "developer" input item folds onto "system" so that it lands in the same
// chat role as the "instructions" field, which the converter also renders as a system message.
func TestChatCompletionToResponses_convertRequestBody_DeveloperRole(t *testing.T) {
	responsesReqJSON := `{
		"model": "gpt-4o",
		"instructions": "Be terse.",
		"input": [
			{"role": "developer", "content": [{"type": "input_text", "text": "Permissions block"}]},
			{"role": "user", "content": [{"type": "input_text", "text": "Hi"}]}
		]
	}`
	expectedChatReqJSON := `{
		"model": "gpt-4o",
		"messages": [
			{"role": "system", "content": "Be terse."},
			{"role": "system", "content": [{"type": "text", "text": "Permissions block"}]},
			{"role": "user", "content": [{"type": "text", "text": "Hi"}]}
		]
	}`

	testChatCompletionToResponses_convertRequestBody(t, responsesReqJSON, expectedChatReqJSON)
}

func TestChatCompletionToResponses_convertRequestBody_FunctionCallAndOutput(t *testing.T) {
	responsesReqJSON := `{
		"model": "gpt-4o",
		"input": [
			{"type": "function_call", "call_id": "call_1", "name": "get_weather", "arguments": "{\"city\":\"Tokyo\"}"},
			{"type": "function_call_output", "call_id": "call_1", "output": "Sunny"}
		]
	}`
	expectedChatReqJSON := `{
		"model": "gpt-4o",
		"messages": [
			{"role": "assistant", "tool_calls": [{"id": "call_1", "index": 0, "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"Tokyo\"}"}}]},
			{"role": "tool", "tool_call_id": "call_1", "content": "Sunny"}
		]
	}`

	testChatCompletionToResponses_convertRequestBody(t, responsesReqJSON, expectedChatReqJSON)
}

func TestChatCompletionToResponses_convertRequestBody_MultipleParallelToolCalls(t *testing.T) {
	responsesReqJSON := `{
		"model": "gpt-4o",
		"input": [
			{"type": "function_call", "call_id": "call_1", "name": "get_weather", "arguments": "{\"city\":\"Tokyo\"}"},
			{"type": "function_call", "call_id": "call_2", "name": "get_weather", "arguments": "{\"city\":\"Osaka\"}"},
			{"type": "function_call_output", "call_id": "call_1", "output": "Sunny"},
			{"type": "function_call_output", "call_id": "call_2", "output": "Rainy"}
		]
	}`
	expectedChatReqJSON := `{
		"model": "gpt-4o",
		"messages": [
			{"role": "assistant", "tool_calls": [
				{"id": "call_1", "index": 0, "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"Tokyo\"}"}},
				{"id": "call_2", "index": 1, "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"Osaka\"}"}}
			]},
			{"role": "tool", "tool_call_id": "call_1", "content": "Sunny"},
			{"role": "tool", "tool_call_id": "call_2", "content": "Rainy"}
		]
	}`

	testChatCompletionToResponses_convertRequestBody(t, responsesReqJSON, expectedChatReqJSON)
}

func TestChatCompletionToResponses_convertRequestBody_ToolsAndToolChoice(t *testing.T) {
	responsesReqJSON := `{
		"model": "gpt-4o",
		"input": "Weather?",
		"tools": [{"type": "function", "name": "get_weather", "description": "Get weather", "parameters": {"type": "object"}}],
		"tool_choice": "required"
	}`
	expectedChatReqJSON := `{
		"model": "gpt-4o",
		"messages": [{"role": "user", "content": "Weather?"}],
		"tools": [{"type": "function", "function": {"name": "get_weather", "description": "Get weather", "parameters": {"type": "object"}}}],
		"tool_choice": "required"
	}`

	testChatCompletionToResponses_convertRequestBody(t, responsesReqJSON, expectedChatReqJSON)
}

func TestChatCompletionToResponses_convertRequestBody_ToolChoiceObject(t *testing.T) {
	responsesReqJSON := `{
		"model": "gpt-4o",
		"input": "Weather?",
		"tool_choice": {"type": "function", "name": "get_weather"}
	}`
	expectedChatReqJSON := `{
		"model": "gpt-4o",
		"messages": [{"role": "user", "content": "Weather?"}],
		"tool_choice": {"type": "function", "function": {"name": "get_weather"}}
	}`

	testChatCompletionToResponses_convertRequestBody(t, responsesReqJSON, expectedChatReqJSON)
}

func TestChatCompletionToResponses_convertRequestBody_SamplingAndReasoning(t *testing.T) {
	responsesReqJSON := `{
		"model": "gpt-5",
		"max_output_tokens": 1024,
		"temperature": 0.7,
		"top_p": 0.9,
		"reasoning": {"effort": "high"},
		"input": "Tell me a story"
	}`
	expectedChatReqJSON := `{
		"model": "gpt-5",
		"max_tokens": 1024,
		"temperature": 0.7,
		"top_p": 0.9,
		"reasoning_effort": "high",
		"messages": [{"role": "user", "content": "Tell me a story"}]
	}`

	testChatCompletionToResponses_convertRequestBody(t, responsesReqJSON, expectedChatReqJSON)
}

func TestChatCompletionToResponses_convertRequestBody_TextFormatJSONSchema(t *testing.T) {
	responsesReqJSON := `{
		"model": "deepseek",
		"input": "I live in Tokyo. Extract my city.",
		"max_output_tokens": 100,
		"reasoning": {"effort": "high"},
		"text": {
			"format": {
				"type": "json_schema",
				"name": "city_extract",
				"description": "Extract the user's city",
				"strict": true,
				"schema": {
					"type": "object",
					"properties": {"city": {"type": "string"}},
					"required": ["city"],
					"additionalProperties": false
				}
			}
		}
	}`
	expectedChatReqJSON := `{
		"model": "deepseek",
		"max_tokens": 100,
		"reasoning_effort": "high",
		"messages": [{"role": "user", "content": "I live in Tokyo. Extract my city."}],
		"response_format": {
			"type": "json_schema",
			"json_schema": {
				"name": "city_extract",
				"description": "Extract the user's city",
				"strict": true,
				"schema": {
					"type": "object",
					"properties": {"city": {"type": "string"}},
					"required": ["city"],
					"additionalProperties": false
				}
			}
		}
	}`

	testChatCompletionToResponses_convertRequestBody(t, responsesReqJSON, expectedChatReqJSON)
}

func TestChatCompletionToResponses_convertRequestBody_TextFormatJSONObjectAndText(t *testing.T) {
	testCases := []struct {
		Name       string
		FormatType string
	}{
		{Name: "JSONObject", FormatType: "json_object"},
		{Name: "Text", FormatType: "text"},
	}
	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			responsesReqJSON := `{"model": "gpt-5", "input": "hi", "text": {"format": {"type": "` + tc.FormatType + `"}}}`
			expectedChatReqJSON := `{
				"model": "gpt-5",
				"messages": [{"role": "user", "content": "hi"}],
				"response_format": {"type": "` + tc.FormatType + `"}
			}`
			testChatCompletionToResponses_convertRequestBody(t, responsesReqJSON, expectedChatReqJSON)
		})
	}
}

func TestChatCompletionToResponses_convertRequestBody_TextWithoutFormat(t *testing.T) {
	responsesReqJSON := `{"model": "gpt-5", "input": "hi", "text": {"verbosity": "low"}}`
	expectedChatReqJSON := `{"model": "gpt-5", "messages": [{"role": "user", "content": "hi"}]}`

	testChatCompletionToResponses_convertRequestBody(t, responsesReqJSON, expectedChatReqJSON)
}

func testChatCompletionToResponses_convertNonStreamResponseBody(t *testing.T, chatRespJSON, expectedResponsesRespJSON string) {
	ctx := context.Background()
	srcBody := octollm.NewBodyFromBytes([]byte(chatRespJSON), &octollm.JSONParser[openai.ChatCompletionResponse]{})

	converter := NewChatCompletionToResponses(nil)
	newBody, err := converter.convertNonStreamResponseBody(ctx, srcBody)
	require.NoError(t, err)

	bytes, err := newBody.Bytes()
	require.NoError(t, err)
	assert.JSONEq(t, expectedResponsesRespJSON, string(bytes))
}

func TestChatCompletionToResponses_convertNonStreamResponseBody_ToolCall(t *testing.T) {
	chatRespJSON := `{
		"id": "c2", "object": "chat.completion", "created": 1, "model": "gpt-4o",
		"choices": [{"index": 0, "finish_reason": "tool_calls", "message": {"role": "assistant", "tool_calls": [{"id": "call_1", "index": 0, "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"Tokyo\"}"}}]}}],
		"usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
	}`
	expectedResponsesRespJSON := `{
		"id": "c2", "object": "response", "created_at": 1, "status": "completed", "model": "gpt-4o",
		"output": [{"id": "fc_c2_0", "type": "function_call", "status": "completed", "call_id": "call_1", "name": "get_weather", "arguments": "{\"city\":\"Tokyo\"}"}],
		"usage": {"input_tokens": 10, "output_tokens": 5, "total_tokens": 15}
	}`

	testChatCompletionToResponses_convertNonStreamResponseBody(t, chatRespJSON, expectedResponsesRespJSON)
}

func TestChatCompletionToResponses_convertNonStreamResponseBody_Reasoning(t *testing.T) {
	chatRespJSON := `{
		"id": "c3", "object": "chat.completion", "created": 1, "model": "o3",
		"choices": [{"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": "Answer", "reasoning_content": "Thinking..."}}],
		"usage": {"prompt_tokens": 10, "completion_tokens": 3, "total_tokens": 13, "completion_tokens_details": {"reasoning_tokens": 2}}
	}`
	expectedResponsesRespJSON := `{
		"id": "c3", "object": "response", "created_at": 1, "status": "completed", "model": "o3",
		"output": [
			{"id": "rs_c3_0", "type": "reasoning", "status": "completed", "summary": [{"type": "summary_text", "text": "Thinking..."}]},
			{"id": "msg_c3_1", "type": "message", "role": "assistant", "status": "completed", "content": [{"type": "output_text", "text": "Answer", "annotations": []}]}
		],
		"usage": {"input_tokens": 10, "output_tokens": 3, "total_tokens": 13, "output_tokens_details": {"reasoning_tokens": 2}}
	}`

	testChatCompletionToResponses_convertNonStreamResponseBody(t, chatRespJSON, expectedResponsesRespJSON)
}

func TestChatCompletionToResponses_convertNonStreamResponseBody_Length(t *testing.T) {
	chatRespJSON := `{
		"id": "c4", "object": "chat.completion", "created": 1, "model": "gpt-4o",
		"choices": [{"index": 0, "finish_reason": "length", "message": {"role": "assistant", "content": "partial"}}],
		"usage": {"prompt_tokens": 10, "completion_tokens": 7, "total_tokens": 17}
	}`
	expectedResponsesRespJSON := `{
		"id": "c4", "object": "response", "created_at": 1, "status": "incomplete", "model": "gpt-4o",
		"incomplete_details": {"reason": "max_output_tokens"},
		"output": [{"id": "msg_c4_0", "type": "message", "role": "assistant", "status": "incomplete", "content": [{"type": "output_text", "text": "partial", "annotations": []}]}],
		"usage": {"input_tokens": 10, "output_tokens": 7, "total_tokens": 17}
	}`

	testChatCompletionToResponses_convertNonStreamResponseBody(t, chatRespJSON, expectedResponsesRespJSON)
}

func testChatCompletionToResponses_convertStreamResponse(t *testing.T, chatChunks, expectedResponsesChunks []string) {
	t.Helper()
	got := collectResponsesChunks(t, NewChatCompletionToResponses(nil), chatChunks)
	require.Len(t, got, len(expectedResponsesChunks))
	for i := range got {
		require.JSONEq(t, expectedResponsesChunks[i], got[i], "event %d", i)
	}
}

func collectResponsesChunks(t *testing.T, converter *ChatCompletionToResponses, chatChunks []string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req := octollm.NewEmptyRequest(ctx)
	inCh := make(chan *octollm.StreamChunk, len(chatChunks))
	closed := false
	for _, chunk := range chatChunks {
		inCh <- chatResponsesTestChunk(chunk)
	}
	close(inCh)
	dstStream, err := converter.convertStreamResponse(req, octollm.NewStreamChan(inCh, func() { closed = true }))
	require.NoError(t, err)
	defer dstStream.Close()

	var events []string
	for dstChunk := range dstStream.Chan() {
		bodyBytes, err := dstChunk.Body.Bytes()
		require.NoError(t, err)
		require.Equal(t, gjson.GetBytes(bodyBytes, "type").String(), dstChunk.Metadata["event"])
		sequence := gjson.GetBytes(bodyBytes, "sequence_number")
		require.True(t, sequence.Exists())
		require.Equal(t, int64(len(events)), sequence.Int())
		events = append(events, string(bodyBytes))
	}
	require.NoError(t, ctx.Err())
	require.True(t, closed)
	return events
}

func chatResponsesTestChunk(data string) *octollm.StreamChunk {
	return &octollm.StreamChunk{Body: octollm.NewBodyFromBytes([]byte(data), &octollm.JSONParser[openai.ChatCompletionStreamChunk]{})}
}

func TestChatCompletionToResponses_convertStreamResponse_SimpleText(t *testing.T) {
	chatChunks := []string{
		`{"id":"c1","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello"},"finish_reason":null}]}`,
		`{"id":"c1","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"content":""},"finish_reason":"stop"}]}`,
		`{"id":"c1","object":"chat.completion.chunk","model":"gpt-4o","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":1,"total_tokens":11}}`,
		`[DONE]`,
	}

	expectedResponsesChunks := []string{
		`{"type":"response.created","response":{"id":"c1","object":"response","status":"in_progress","model":"gpt-4o","output":[]},"sequence_number":0}`,
		`{"type":"response.in_progress","response":{"id":"c1","object":"response","status":"in_progress","model":"gpt-4o","output":[]},"sequence_number":1}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_c1_0","type":"message","role":"assistant","status":"in_progress","content":[]},"sequence_number":2}`,
		`{"type":"response.content_part.added","item_id":"msg_c1_0","output_index":0,"content_index":0,"part":{"type":"output_text","text":"","annotations":[]},"sequence_number":3}`,
		`{"type":"response.output_text.delta","item_id":"msg_c1_0","output_index":0,"content_index":0,"delta":"Hello","sequence_number":4}`,
		`{"type":"response.output_text.done","item_id":"msg_c1_0","output_index":0,"content_index":0,"text":"Hello","sequence_number":5}`,
		`{"type":"response.content_part.done","item_id":"msg_c1_0","output_index":0,"content_index":0,"part":{"type":"output_text","text":"Hello","annotations":[]},"sequence_number":6}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"id":"msg_c1_0","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hello","annotations":[]}]},"sequence_number":7}`,
		`{"type":"response.completed","response":{"id":"c1","object":"response","status":"completed","model":"gpt-4o","output":[{"id":"msg_c1_0","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hello","annotations":[]}]}],"usage":{"input_tokens":10,"output_tokens":1,"total_tokens":11}},"sequence_number":8}`,
	}

	testChatCompletionToResponses_convertStreamResponse(t, chatChunks, expectedResponsesChunks)
}

func TestChatCompletionToResponses_convertStreamResponse_ToolCall(t *testing.T) {
	chatChunks := []string{
		`{"id":"c2","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":null,"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":""}}]},"finish_reason":null}]}`,
		`{"id":"c2","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"city\":"}}]},"finish_reason":null}]}`,
		`{"id":"c2","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"Tokyo\"}"}}]},"finish_reason":null}]}`,
		`{"id":"c2","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`{"id":"c2","object":"chat.completion.chunk","model":"gpt-4o","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
		`[DONE]`,
	}

	expectedResponsesChunks := []string{
		`{"type":"response.created","response":{"id":"c2","object":"response","status":"in_progress","model":"gpt-4o","output":[]},"sequence_number":0}`,
		`{"type":"response.in_progress","response":{"id":"c2","object":"response","status":"in_progress","model":"gpt-4o","output":[]},"sequence_number":1}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"fc_c2_0","type":"function_call","call_id":"call_1","name":"get_weather","status":"in_progress","arguments":""},"sequence_number":2}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc_c2_0","output_index":0,"delta":"{\"city\":\"Tokyo\"}","sequence_number":3}`,
		`{"type":"response.function_call_arguments.done","item_id":"fc_c2_0","output_index":0,"name":"get_weather","arguments":"{\"city\":\"Tokyo\"}","sequence_number":4}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"id":"fc_c2_0","type":"function_call","call_id":"call_1","name":"get_weather","status":"completed","arguments":"{\"city\":\"Tokyo\"}"},"sequence_number":5}`,
		`{"type":"response.completed","response":{"id":"c2","object":"response","status":"completed","model":"gpt-4o","output":[{"id":"fc_c2_0","type":"function_call","call_id":"call_1","name":"get_weather","status":"completed","arguments":"{\"city\":\"Tokyo\"}"}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}},"sequence_number":6}`,
	}

	testChatCompletionToResponses_convertStreamResponse(t, chatChunks, expectedResponsesChunks)
}

func TestChatCompletionToResponses_convertStreamResponse_ReasoningThenText(t *testing.T) {
	chatChunks := []string{
		`{"id":"c3","object":"chat.completion.chunk","model":"o3","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Think"},"finish_reason":null}]}`,
		`{"id":"c3","object":"chat.completion.chunk","model":"o3","choices":[{"index":0,"delta":{"content":"42"},"finish_reason":null}]}`,
		`{"id":"c3","object":"chat.completion.chunk","model":"o3","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`{"id":"c3","object":"chat.completion.chunk","model":"o3","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8,"completion_tokens_details":{"reasoning_tokens":2}}}`,
		`[DONE]`,
	}

	expectedResponsesChunks := []string{
		`{"type":"response.created","response":{"id":"c3","object":"response","status":"in_progress","model":"o3","output":[]},"sequence_number":0}`,
		`{"type":"response.in_progress","response":{"id":"c3","object":"response","status":"in_progress","model":"o3","output":[]},"sequence_number":1}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"rs_c3_0","type":"reasoning","status":"in_progress","summary":[]},"sequence_number":2}`,
		`{"type":"response.reasoning_summary_part.added","item_id":"rs_c3_0","output_index":0,"summary_index":0,"part":{"type":"summary_text","text":""},"sequence_number":3}`,
		`{"type":"response.reasoning_summary_text.delta","item_id":"rs_c3_0","output_index":0,"summary_index":0,"delta":"Think","sequence_number":4}`,
		`{"type":"response.reasoning_summary_text.done","item_id":"rs_c3_0","output_index":0,"summary_index":0,"text":"Think","sequence_number":5}`,
		`{"type":"response.reasoning_summary_part.done","item_id":"rs_c3_0","output_index":0,"summary_index":0,"part":{"type":"summary_text","text":"Think"},"sequence_number":6}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_c3_0","type":"reasoning","status":"completed","summary":[{"type":"summary_text","text":"Think"}]},"sequence_number":7}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"id":"msg_c3_1","type":"message","role":"assistant","status":"in_progress","content":[]},"sequence_number":8}`,
		`{"type":"response.content_part.added","item_id":"msg_c3_1","output_index":1,"content_index":0,"part":{"type":"output_text","text":"","annotations":[]},"sequence_number":9}`,
		`{"type":"response.output_text.delta","item_id":"msg_c3_1","output_index":1,"content_index":0,"delta":"42","sequence_number":10}`,
		`{"type":"response.output_text.done","item_id":"msg_c3_1","output_index":1,"content_index":0,"text":"42","sequence_number":11}`,
		`{"type":"response.content_part.done","item_id":"msg_c3_1","output_index":1,"content_index":0,"part":{"type":"output_text","text":"42","annotations":[]},"sequence_number":12}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"id":"msg_c3_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"42","annotations":[]}]},"sequence_number":13}`,
		`{"type":"response.completed","response":{"id":"c3","object":"response","status":"completed","model":"o3","output":[{"id":"rs_c3_0","type":"reasoning","status":"completed","summary":[{"type":"summary_text","text":"Think"}]},{"id":"msg_c3_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"42","annotations":[]}]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8,"output_tokens_details":{"reasoning_tokens":2}}},"sequence_number":14}`,
	}

	testChatCompletionToResponses_convertStreamResponse(t, chatChunks, expectedResponsesChunks)
}

func TestChatCompletionToResponses_convertRequestBody_ReasoningReplay(t *testing.T) {
	testCases := []struct {
		name     string
		replay   ResponsesReasoningReplay
		input    string
		expected string
	}{
		{
			name: "DefaultSummaryForward",
			input: `[
				{"role":"user","content":"first"},
				{"role":"assistant","content":"old answer"},
				{"type":"reasoning","summary":[{"type":"summary_text","text":"new thought"}]},
				{"role":"assistant","content":"new answer"}
			]`,
			expected: `[
				{"role":"user","content":"first"},
				{"role":"assistant","content":"old answer"},
				{"role":"assistant","content":"new answer","reasoning_content":"new thought"}
			]`,
		},
		{
			name:   "RawContentTakesPrecedence",
			replay: ResponsesReasoningReplayPreserve,
			input: `[
				{"type":"reasoning","content":[{"type":"reasoning_text","text":"raw "},{"type":"text","text":"thought\n"}],
				 "summary":[{"type":"summary_text","text":"brief"}],"encrypted_content":"opaque"},
				{"role":"assistant","content":"answer"},
				{"role":"user","content":"more"},
				{"type":"reasoning","content":[{"type":"reasoning_text","text":""}],"summary":[{"type":"summary_text","text":"fallback"}]},
				{"role":"assistant","content":"second"}
			]`,
			expected: `[
				{"role":"assistant","content":"answer","reasoning_content":"raw thought\n"},
				{"role":"user","content":"more"},
				{"role":"assistant","content":"second","reasoning_content":"fallback"}
			]`,
		},
		{
			name: "CommentaryParallelCallsAndToolResults",
			input: `[
				{"role":"user","content":"run both"},
				{"type":"reasoning","summary":[{"type":"summary_text","text":"plan"}]},
				{"role":"assistant","phase":"commentary","content":"I will look."},
				{"type":"function_call","call_id":"c1","name":"first","arguments":"{}"},
				{"type":"function_call","call_id":"c2","name":"second","arguments":"{\"x\":2}"},
				{"type":"reasoning","content":[{"type":"reasoning_text","text":" and compare"}]},
				{"type":"function_call_output","call_id":"c1","output":"one"},
				{"type":"function_call_output","call_id":"c2","output":"two"},
				{"type":"reasoning","summary":[{"type":"summary_text","text":"combine"}]},
				{"role":"assistant","phase":"final_answer","content":"done"}
			]`,
			expected: `[
				{"role":"user","content":"run both"},
				{"role":"assistant","content":"I will look.","reasoning_content":"plan and compare","tool_calls":[
					{"index":0,"id":"c1","type":"function","function":{"name":"first","arguments":"{}"}},
					{"index":1,"id":"c2","type":"function","function":{"name":"second","arguments":"{\"x\":2}"}}
				]},
				{"role":"tool","tool_call_id":"c1","content":"one"},
				{"role":"tool","tool_call_id":"c2","content":"two"},
				{"role":"assistant","content":"done","reasoning_content":"combine"}
			]`,
		},
		{
			name: "TurnBoundariesAndTrailingReasoning",
			input: `[
				{"role":"assistant","phase":"final_answer","content":"first"},
				{"type":"reasoning","summary":[{"type":"summary_text","text":"first tail"}]},
				{"role":"developer","content":"new instructions"},
				{"type":"reasoning","summary":[{"type":"summary_text","text":"orphan"}]},
				{"role":"user","content":"next"},
				{"role":"assistant","content":"second"},
				{"type":"reasoning","content":[{"type":"reasoning_text","text":"second tail"}]}
			]`,
			expected: `[
				{"role":"assistant","content":"first","reasoning_content":"first tail"},
				{"role":"system","content":"new instructions"},
				{"role":"user","content":"next"},
				{"role":"assistant","content":"second","reasoning_content":"second tail"}
			]`,
		},
		{
			name:   "OffPreservesGrouping",
			replay: ResponsesReasoningReplayOff,
			input: `[
				{"type":"reasoning","summary":[{"type":"summary_text","text":"unused"}]},
				{"role":"assistant","phase":"commentary","content":"working"},
				{"type":"function_call","call_id":"c","name":"lookup","arguments":"{}"}
			]`,
			expected: `[
				{"role":"assistant","content":"working","tool_calls":[
					{"index":0,"id":"c","type":"function","function":{"name":"lookup","arguments":"{}"}}
				]}
			]`,
		},
		{
			name:   "RequiredForToolsBackfillsAfterAttachingRealReasoning",
			replay: ResponsesReasoningReplayRequiredForTools,
			input: `[
				{"role":"assistant","phase":"final_answer","content":"old answer"},
				{"type":"reasoning","summary":[],"encrypted_content":"opaque"},
				{"type":"function_call","call_id":"c1","name":"first","arguments":"{}"},
				{"type":"function_call_output","call_id":"c1","output":"done"},
				{"type":"function_call","call_id":"c2","name":"second","arguments":"{}"},
				{"type":"reasoning","summary":[{"type":"summary_text","text":"actual tail"}]}
			]`,
			expected: `[
				{"role":"assistant","content":"old answer"},
				{"role":"assistant","reasoning_content":"tool call","tool_calls":[
					{"index":0,"id":"c1","type":"function","function":{"name":"first","arguments":"{}"}}
				]},
				{"role":"tool","tool_call_id":"c1","content":"done"},
				{"role":"assistant","reasoning_content":"actual tail","tool_calls":[
					{"index":1,"id":"c2","type":"function","function":{"name":"second","arguments":"{}"}}
				]}
			]`,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			converter, err := NewChatCompletionToResponsesWithOptions(nil, ChatCompletionToResponsesOptions{ReasoningReplay: tc.replay})
			require.NoError(t, err)
			chat := convertResponsesRequestJSON(t, converter, `{"model":"thinking","input":`+tc.input+`}`)
			require.JSONEq(t, `{"model":"thinking","messages":`+tc.expected+`}`, chat)
		})
	}
}

func TestChatCompletionToResponses_convertStreamResponse_RawReasoning(t *testing.T) {
	converter, err := NewChatCompletionToResponsesWithOptions(nil, ChatCompletionToResponsesOptions{ReasoningOutput: ResponsesReasoningOutputRaw})
	require.NoError(t, err)
	got := collectResponsesChunks(t, converter, []string{
		`{"id":"raw","choices":[{"delta":{"reasoning_content":"Think"},"finish_reason":"stop"}]}`,
		`[DONE]`,
	})
	expected := []string{
		`{"type":"response.created","sequence_number":0,"response":{"id":"raw","object":"response","status":"in_progress","output":[]}}`,
		`{"type":"response.in_progress","sequence_number":1,"response":{"id":"raw","object":"response","status":"in_progress","output":[]}}`,
		`{"type":"response.output_item.added","sequence_number":2,"output_index":0,"item":{"id":"rs_raw_0","type":"reasoning","status":"in_progress","summary":[],"content":[]}}`,
		`{"type":"response.content_part.added","sequence_number":3,"item_id":"rs_raw_0","output_index":0,"content_index":0,"part":{"type":"reasoning_text","text":""}}`,
		`{"type":"response.reasoning_text.delta","sequence_number":4,"item_id":"rs_raw_0","output_index":0,"content_index":0,"delta":"Think"}`,
		`{"type":"response.reasoning_text.done","sequence_number":5,"item_id":"rs_raw_0","output_index":0,"content_index":0,"text":"Think"}`,
		`{"type":"response.content_part.done","sequence_number":6,"item_id":"rs_raw_0","output_index":0,"content_index":0,"part":{"type":"reasoning_text","text":"Think"}}`,
		`{"type":"response.output_item.done","sequence_number":7,"output_index":0,"item":{"id":"rs_raw_0","type":"reasoning","status":"completed","summary":[],"content":[{"type":"reasoning_text","text":"Think"}]}}`,
		`{"type":"response.completed","sequence_number":8,"response":{"id":"raw","object":"response","status":"completed","output":[{"id":"rs_raw_0","type":"reasoning","status":"completed","summary":[],"content":[{"type":"reasoning_text","text":"Think"}]}]}}`,
	}
	require.Len(t, got, len(expected))
	for i := range expected {
		require.JSONEq(t, expected[i], got[i], "event %d", i)
	}
}

func TestChatCompletionToResponses_convertStreamResponse_ToolResumption(t *testing.T) {
	events := collectResponsesChunks(t, NewChatCompletionToResponses(nil), []string{
		`{"id":"parallel","choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"arguments":"{\"n\":"}}]}}]}`,
		`{"id":"parallel","choices":[{"delta":{"tool_calls":[{"index":1,"function":{"name":"second","arguments":""}}]}}]}`,
		`{"id":"parallel","choices":[{"delta":{"content":"progress","tool_calls":[{"index":0,"function":{"name":"first","arguments":"1}"}},{"index":2,"function":{"arguments":""}}]}}]}`,
		`{"id":"parallel","choices":[{"delta":{"tool_calls":[{"id":"b"}]},"finish_reason":"tool_calls"}]}`,
		`[DONE]`,
	})
	var announced, completed []string
	for _, event := range events {
		data := gjson.Parse(event)
		if data.Get("item.type").String() != "function_call" {
			continue
		}
		switch data.Get("type").String() {
		case "response.output_item.added":
			announced = append(announced, data.Get("item.id").String())
			require.True(t, data.Get("item.arguments").Exists())
		case "response.output_item.done":
			completed = append(completed, data.Get("item.id").String())
		}
	}
	require.Equal(t, []string{"fc_parallel_1", "fc_parallel_2"}, announced)
	require.Equal(t, announced, completed)
	output := gjson.Get(events[len(events)-1], "response.output").Raw
	require.JSONEq(t, `[
		{"type":"message","id":"msg_parallel_0","role":"assistant","status":"completed","phase":"commentary",
		 "content":[{"type":"output_text","text":"progress","annotations":[]}]},
		{"type":"function_call","id":"fc_parallel_1","status":"completed","call_id":"a","name":"first","arguments":"{\"n\":1}"},
		{"type":"function_call","id":"fc_parallel_2","status":"completed","call_id":"b","name":"second","arguments":"{}"}
	]`, output)
}

func TestChatCompletionToResponses_convertStreamResponse_Terminal(t *testing.T) {
	testCases := []struct {
		name, status, reason, errorCode string
		chunks                          []string
		outputCount, outputTokens       int
	}{
		{
			name: "CleanEOFAfterUsage", status: "completed", outputCount: 1, outputTokens: 4,
			chunks: []string{
				`{"id":"r","choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}]}`,
				`{"id":"r","choices":[],"usage":{"prompt_tokens":6,"completion_tokens":4,"total_tokens":10}}`,
			},
		},
		{
			name: "DuplicateDoneAndEmptyDeltas", status: "completed",
			chunks: []string{
				`{"id":"r","choices":[{"delta":{"role":"assistant","content":"","reasoning_content":"","tool_calls":[{"index":0}]},"finish_reason":"stop"}]}`,
				`[DONE]`, `[DONE]`,
			},
		},
		{
			name: "LengthWithTruncatedCall", status: "incomplete", reason: "max_output_tokens", outputCount: 1, outputTokens: 3,
			chunks: []string{
				`{"id":"r","choices":[{"delta":{"content":"partial","tool_calls":[{"index":0,"id":"a","function":{"name":"lookup","arguments":"{\"x\":"}}]},"finish_reason":"length"}]}`,
				`{"id":"r","choices":[],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`,
				`[DONE]`,
			},
		},
		{
			name: "ContentFilter", status: "incomplete", reason: "content_filter",
			chunks: []string{`{"id":"r","choices":[{"finish_reason":"content_filter"}]}`, `[DONE]`},
		},
		{
			name: "UpstreamErrorAfterFinish", status: "failed", errorCode: "rate_limit_exceeded", outputCount: 1,
			chunks: []string{
				`{"id":"r","choices":[{"delta":{"content":"partial"},"finish_reason":"stop"}]}`,
				`{"error":{"message":"try later","type":"rate_limit_error","code":"rate_limit_exceeded"}}`,
				`[DONE]`,
			},
		},
		{
			name: "MalformedToolArguments", status: "failed", errorCode: "server_error",
			chunks: []string{
				`{"id":"r","choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"lookup","arguments":"{\"x\":"}}]},"finish_reason":"tool_calls"}]}`,
				`[DONE]`,
			},
		},
		{
			name: "EOFMissingFinish", status: "failed", errorCode: "server_error", outputCount: 1,
			chunks: []string{`{"id":"r","choices":[{"delta":{"content":"partial"}}]}`},
		},
		{
			name: "LoneDone", status: "failed", errorCode: "server_error",
			chunks: []string{`[DONE]`},
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			events := collectResponsesChunks(t, NewChatCompletionToResponses(nil), tc.chunks)
			require.NotEmpty(t, events)
			for _, event := range events[:len(events)-1] {
				require.NotContains(t, []string{"response.completed", "response.incomplete", "response.failed"}, gjson.Get(event, "type").String())
			}
			event := gjson.Parse(events[len(events)-1])
			require.Equal(t, "response."+tc.status, event.Get("type").String())
			response := event.Get("response")
			require.Equal(t, tc.status, response.Get("status").String())
			require.NotEmpty(t, response.Get("id").String())
			require.Equal(t, tc.reason, response.Get("incomplete_details.reason").String())
			require.Equal(t, tc.errorCode, response.Get("error.code").String())
			require.Equal(t, int64(tc.outputTokens), response.Get("usage.output_tokens").Int())
			require.True(t, response.Get("output").IsArray())
			require.Len(t, response.Get("output").Array(), tc.outputCount)
			if tc.status != "completed" {
				for _, frame := range events {
					require.NotEqual(t, "function_call", gjson.Get(frame, "item.type").String())
				}
			}
		})
	}
}

func TestChatCompletionToResponses_StreamNonStreamParityAndReplay(t *testing.T) {
	for _, mode := range []ResponsesReasoningOutput{ResponsesReasoningOutputSummary, ResponsesReasoningOutputRaw} {
		t.Run(string(mode), func(t *testing.T) {
			converter, err := NewChatCompletionToResponsesWithOptions(nil, ChatCompletionToResponsesOptions{ReasoningOutput: mode})
			require.NoError(t, err)
			events := collectResponsesChunks(t, converter, []string{
				`{"id":"parity","created":1,"model":"think","choices":[{"delta":{"reasoning_content":"first "}}]}`,
				`{"id":"parity","choices":[{"delta":{"reasoning_content":"then","content":"working","tool_calls":[{"id":"a","function":{"name":"lookup","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
				`{"id":"parity","choices":[],"usage":{"prompt_tokens":7,"completion_tokens":2,"total_tokens":9}}`,
				`[DONE]`,
			})
			nonStream := octollm.NewBodyFromBytes([]byte(`{
				"id":"parity","created":1,"model":"think","choices":[{"finish_reason":"tool_calls","message":{
					"role":"assistant","reasoning_content":"first then","content":"working",
					"tool_calls":[{"id":"a","type":"function","function":{"name":"lookup","arguments":"{}"}}]
				}}],"usage":{"prompt_tokens":7,"completion_tokens":2,"total_tokens":9}
			}`), &octollm.JSONParser[openai.ChatCompletionResponse]{})
			body, err := converter.convertNonStreamResponseBody(t.Context(), nonStream)
			require.NoError(t, err)
			data, err := body.Bytes()
			require.NoError(t, err)

			snapshot := gjson.Get(events[len(events)-1], "response")
			require.JSONEq(t, string(data), snapshot.Raw)
			var done []json.RawMessage
			for _, frame := range events {
				if gjson.Get(frame, "type").String() == "response.output_item.done" {
					done = append(done, json.RawMessage(gjson.Get(frame, "item").Raw))
				}
			}
			replayed, err := json.Marshal(done)
			require.NoError(t, err)
			require.JSONEq(t, snapshot.Get("output").Raw, string(replayed))
			chat := convertResponsesRequestJSON(t, converter, `{"model":"think","input":`+string(replayed)+`}`)
			require.JSONEq(t, `{"model":"think","messages":[{
				"role":"assistant","content":[{"type":"text","text":"working"}],"reasoning_content":"first then",
				"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"lookup","arguments":"{}"}}]
			}]}`, chat)
		})
	}
}

func TestChatCompletionToResponses_convertStreamResponse_LiveInterleavedText(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	in := make(chan *octollm.StreamChunk, 1)
	converter := NewChatCompletionToResponses(nil)
	out, err := converter.convertStreamResponse(octollm.NewEmptyRequest(ctx), octollm.NewStreamChan(in, func() {}))
	require.NoError(t, err)
	defer out.Close()
	steps := []struct{ chunk, event, delta string }{
		{`{"id":"interleave","choices":[{"delta":{"reasoning_content":"first "}}]}`, "response.reasoning_summary_text.delta", "first "},
		{`{"id":"interleave","choices":[{"delta":{"content":"part "}}]}`, "response.output_text.delta", "part "},
		{`{"id":"interleave","choices":[{"delta":{"reasoning_content":"second"}}]}`, "response.reasoning_summary_text.delta", "second"},
		{`{"id":"interleave","choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}]}`, "response.output_text.delta", "answer"},
	}
	for _, step := range steps {
		in <- chatResponsesTestChunk(step.chunk)
		for {
			var chunk *octollm.StreamChunk
			select {
			case chunk = <-out.Chan():
				require.NotNil(t, chunk)
			case <-ctx.Done():
				t.Fatalf("timed out waiting for live %s", step.event)
			}
			data, err := chunk.Body.Bytes()
			require.NoError(t, err)
			if delta := gjson.GetBytes(data, "delta"); delta.Exists() {
				require.Equal(t, step.event, chunk.Metadata["event"])
				require.Equal(t, step.delta, delta.String())
				break
			}
		}
	}
	close(in)
	var output string
	for chunk := range out.Chan() {
		if chunk.Metadata["event"] == "response.completed" {
			data, err := chunk.Body.Bytes()
			require.NoError(t, err)
			output = gjson.GetBytes(data, "response.output").Raw
		}
	}
	require.NotEmpty(t, output)
	chat := convertResponsesRequestJSON(t, converter, `{"model":"think","input":`+output+`}`)
	require.JSONEq(t, `{"model":"think","messages":[{
		"role":"assistant","content":[{"type":"text","text":"part "},{"type":"text","text":"answer"}],
		"reasoning_content":"first second"
	}]}`, chat)
}
