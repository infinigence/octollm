package converter

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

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
		"output": [{"id": "msg_0", "type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "Hi!"}]}],
		"usage": {"input_tokens": 10, "output_tokens": 2, "total_tokens": 12}
	}`

	testChatCompletionToResponses_NonStream(t, responsesReqJSON, expectedChatReqJSON, chatRespJSON, expectedResponsesRespJSON)
}

func TestChatCompletionToResponses_Process_ConcurrentToolMaps(t *testing.T) {
	converter := NewChatCompletionToResponses(octollm.EngineFunc(func(req *octollm.Request) (*octollm.Response, error) {
		parsed, err := req.Body.Parsed()
		if err != nil {
			return nil, err
		}
		chatReq := parsed.(*openai.ChatCompletionRequest)
		chatName := ""
		if len(chatReq.Tools) > 0 && chatReq.Tools[0].Function != nil && chatReq.Tools[0].Function.Name != nil {
			chatName = *chatReq.Tools[0].Function.Name
		}
		chatResp := &openai.ChatCompletionResponse{
			ID: "concurrent", Object: "chat.completion", Model: chatReq.Model,
			Choices: []*openai.ChatCompletionChoice{{
				FinishReason: "tool_calls",
				Message: &openai.Message{Role: "assistant", ToolCalls: []*openai.MessageToolCall{{
					ID: "call_1", Type: "function", Function: &openai.ToolCallFunction{Name: chatName, Arguments: "{}"},
				}}},
			}},
		}
		return &octollm.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       octollm.NewBodyFromParsed(chatResp, &octollm.JSONParser[openai.ChatCompletionResponse]{}),
		}, nil
	}))

	const requestCount = 32
	errs := make(chan error, requestCount)
	var wg sync.WaitGroup
	for i := 0; i < requestCount; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			namespace := fmt.Sprintf("namespace_%d", i)
			httpReq, err := http.NewRequestWithContext(context.Background(), http.MethodPost, "http://localhost/v1/responses", nil)
			if err != nil {
				errs <- err
				return
			}
			req := octollm.NewRequest(httpReq, octollm.APIFormatResponses)
			body := fmt.Sprintf(`{"model":"m","input":"hi","tools":[{"type":"namespace","name":%q,"tools":[{"type":"function","name":"close_agent"}]}]}`, namespace)
			req.Body = octollm.NewBodyFromBytes([]byte(body), &octollm.JSONParser[openai.ResponsesRequest]{})

			resp, err := converter.Process(req)
			if err != nil {
				errs <- err
				return
			}
			parsed, err := resp.Body.Parsed()
			if err != nil {
				errs <- err
				return
			}
			response := parsed.(*openai.ResponsesResponse)
			if len(response.Output) != 1 || response.Output[0].Name != "close_agent" || response.Output[0].Namespace != namespace {
				errs <- fmt.Errorf("namespace %s restored incorrectly: %+v", namespace, response.Output)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
}

func testChatCompletionToResponses_convertRequestBody(t *testing.T, responsesReqJSON, expectedChatReqJSON string) {
	ctx := context.Background()
	httpReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
	req := octollm.NewRequest(httpReq, octollm.APIFormatResponses)
	req.Body = octollm.NewBodyFromBytes([]byte(responsesReqJSON), &octollm.JSONParser[openai.ResponsesRequest]{})

	converter := NewChatCompletionToResponses(nil)
	newBody, err := converter.convertRequestBody(ctx, req.Body, newResponsesConversion())
	require.NoError(t, err)

	bytes, err := newBody.Bytes()
	require.NoError(t, err)
	assert.JSONEq(t, expectedChatReqJSON, string(bytes))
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

func TestChatCompletionToResponses_convertRequestBody_ReplayedAssistantTurns(t *testing.T) {
	testCases := []struct {
		name                string
		responsesReqJSON    string
		expectedChatReqJSON string
	}{
		{
			name: "RawReasoningWithTextAndParallelToolCalls",
			responsesReqJSON: `{
				"model": "gpt-5",
				"input": [
					{"role": "user", "content": [{"type": "input_text", "text": "Check the weather"}]},
					{"type": "reasoning", "content": [{"type": "reasoning_text", "text": "raw thinking"}], "summary": [{"type": "summary_text", "text": "must not be replayed"}]},
					{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "Let me check."}]},
					{"type": "function_call", "call_id": "c1", "name": "get_weather", "arguments": "{\"city\":\"Tokyo\"}"},
					{"type": "function_call", "call_id": "c2", "name": "get_weather", "arguments": "{\"city\":\"Osaka\"}"},
					{"type": "function_call_output", "call_id": "c1", "output": "Sunny"},
					{"type": "function_call_output", "call_id": "c2", "output": "Rainy"},
					{"role": "user", "content": [{"type": "input_text", "text": "Thanks"}]}
				]
			}`,
			expectedChatReqJSON: `{
				"model": "gpt-5",
				"messages": [
					{"role": "user", "content": [{"type": "text", "text": "Check the weather"}]},
					{"role": "assistant", "reasoning_content": "raw thinking", "content": [{"type": "text", "text": "Let me check."}], "tool_calls": [
						{"id": "c1", "index": 0, "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"Tokyo\"}"}},
						{"id": "c2", "index": 1, "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"Osaka\"}"}}
					]},
					{"role": "tool", "tool_call_id": "c1", "content": "Sunny"},
					{"role": "tool", "tool_call_id": "c2", "content": "Rainy"},
					{"role": "user", "content": [{"type": "text", "text": "Thanks"}]}
				]
			}`,
		},
		{
			name: "SummaryFallbackAcrossReasoningItems",
			responsesReqJSON: `{
				"model": "gpt-5",
				"input": [
					{"type": "reasoning", "summary": [{"type": "summary_text", "text": "step one; "}]},
					{"type": "reasoning", "content": [], "summary": [{"type": "summary_text", "text": "step two"}]},
					{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "Done"}]}
				]
			}`,
			expectedChatReqJSON: `{
				"model": "gpt-5",
				"messages": [
					{"role": "assistant", "reasoning_content": "step one; step two", "content": [{"type": "text", "text": "Done"}]}
				]
			}`,
		},
		{
			name: "ConsecutiveAssistantMessagesMergeContent",
			responsesReqJSON: `{
				"model": "gpt-5",
				"input": [
					{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "Let me "}]},
					{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "check."}]},
					{"type": "function_call", "call_id": "c1", "name": "exec_command", "arguments": "{\"cmd\":\"ls\"}"}
				]
			}`,
			expectedChatReqJSON: `{
				"model": "gpt-5",
				"messages": [
					{"role": "assistant", "content": [{"type": "text", "text": "Let me "}, {"type": "text", "text": "check."}], "tool_calls": [
						{"id": "c1", "index": 0, "type": "function", "function": {"name": "exec_command", "arguments": "{\"cmd\":\"ls\"}"}}
					]}
				]
			}`,
		},
		{
			name: "EmptyReasoningDoesNotCreateAssistantTurn",
			responsesReqJSON: `{
				"model": "gpt-5",
				"input": [
					{"type": "reasoning", "content": [{"type": "reasoning_text", "text": ""}], "summary": []},
					{"role": "user", "content": [{"type": "input_text", "text": "Hello"}]}
				]
			}`,
			expectedChatReqJSON: `{
				"model": "gpt-5",
				"messages": [
					{"role": "user", "content": [{"type": "text", "text": "Hello"}]}
				]
			}`,
		},
		{
			name: "UnknownItemAndToolOutputDelimitTurns",
			responsesReqJSON: `{
				"model": "gpt-5",
				"input": [
					{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "Before"}]},
					{"type": "web_search_call", "id": "ws_1"},
					{"type": "function_call", "call_id": "c1", "name": "exec_command", "arguments": "{}"},
					{"type": "function_call_output", "call_id": "c1", "output": "Done"},
					{"type": "reasoning", "summary": [{"type": "summary_text", "text": "next turn"}]},
					{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "After"}]}
				]
			}`,
			expectedChatReqJSON: `{
				"model": "gpt-5",
				"messages": [
					{"role": "assistant", "content": [{"type": "text", "text": "Before"}]},
					{"role": "assistant", "tool_calls": [{"id": "c1", "index": 0, "type": "function", "function": {"name": "exec_command", "arguments": "{}"}}]},
					{"role": "tool", "tool_call_id": "c1", "content": "Done"},
					{"role": "assistant", "reasoning_content": "next turn", "content": [{"type": "text", "text": "After"}]}
				]
			}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			testChatCompletionToResponses_convertRequestBody(t, tc.responsesReqJSON, tc.expectedChatReqJSON)
		})
	}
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

func TestChatCompletionToResponses_convertRequestBody_FunctionCallOutputContent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		output  string
		content string
	}{
		{
			name:    "single text part stays an array",
			output:  `[{"type":"input_text","text":"one"}]`,
			content: `[{"type":"text","text":"one"}]`,
		},
		{
			name: "preserve text boundaries",
			output: `[
				{"type":"input_text","text":"one"},
				{"type":"input_text","text":"two"},
				{"type":"output_text","text":"three"},
				{"type":"refusal","refusal":"four"}
			]`,
			content: `[
				{"type":"text","text":"one"},
				{"type":"text","text":"two"},
				{"type":"text","text":"three"},
				{"type":"text","text":"four"}
			]`,
		},
		{
			name: "preserve interleaved image and text order",
			output: `[
				{"type":"input_image","image_url":"data:image/png;base64,AAAA"},
				{"type":"input_text","text":"before"},
				{"type":"input_image","image_url":{"url":"https://example.com/after.png"}},
				{"type":"input_text","text":"after"}
			]`,
			content: `[
				{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}},
				{"type":"text","text":"before"},
				{"type":"image_url","image_url":{"url":"https://example.com/after.png"}},
				{"type":"text","text":"after"}
			]`,
		},
		{
			name:    "image only",
			output:  `[{"type":"input_image","image_url":"https://example.com/a.png"}]`,
			content: `[{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]`,
		},
		{
			name:    "no usable parts",
			output:  `[null,{"type":"input_image"},{"type":"input_image","image_url":""},{"type":"input_file","file_id":"file_1"}]`,
			content: `""`,
		},
		{name: "empty array", output: `[]`, content: `""`},
		{name: "null", output: `null`, content: `""`},
		{name: "missing", content: `""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			field := ""
			if tc.output != "" {
				field = `,"output":` + tc.output
			}
			testChatCompletionToResponses_convertRequestBody(t, `{
				"model":"test","input":[
					{"type":"function_call","name":"inspect","call_id":"c1","arguments":"{}"},
					{"type":"function_call_output","call_id":"c1"`+field+`}
				]
			}`, `{
				"model":"test","messages":[
					{"role":"assistant","tool_calls":[{"id":"c1","index":0,"type":"function","function":{"name":"inspect","arguments":"{}"}}]},
					{"role":"tool","tool_call_id":"c1","content":`+tc.content+`}
				]
			}`)
		})
	}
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

func TestChatCompletionToResponses_convertRequestBody_NamespacedTools(t *testing.T) {
	responsesReqJSON := `{
		"model":"gpt-5.4",
		"tools":[
			{"type":"namespace","name":"multi_agent_v1","tools":[{"type":"function","name":"close_agent","parameters":{"type":"object"}}]},
			{"type":"function","name":"multi_agent_v1__close_agent","parameters":{"type":"object"}},
			{"type":"namespace","name":"multi_agent_v2","tools":[{"type":"function","name":"close_agent","parameters":{"type":"object"}}]}
		],
		"tool_choice":{"type":"function","name":"close_agent","namespace":"multi_agent_v1"},
		"input":[
			{"type":"function_call","call_id":"call_1","name":"close_agent","namespace":"multi_agent_v1","arguments":"{}"},
			{"type":"function_call_output","call_id":"call_1","output":"closed"},
			{"type":"function_call","call_id":"call_2","name":"multi_agent_v1__close_agent","arguments":"{}"}
		]
	}`
	expectedChatReqJSON := `{
		"model":"gpt-5.4",
		"messages":[
			{"role":"assistant","tool_calls":[{"id":"call_1","index":0,"type":"function","function":{"name":"multi_agent_v1__close_agent","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"call_1","content":"closed"},
			{"role":"assistant","tool_calls":[{"id":"call_2","index":1,"type":"function","function":{"name":"multi_agent_v1__close_agent__2","arguments":"{}"}}]}
		],
		"tools":[
			{"type":"function","function":{"name":"multi_agent_v1__close_agent","description":"","parameters":{"type":"object"}}},
			{"type":"function","function":{"name":"multi_agent_v1__close_agent__2","description":"","parameters":{"type":"object"}}},
			{"type":"function","function":{"name":"multi_agent_v2__close_agent","description":"","parameters":{"type":"object"}}}
		],
		"tool_choice":{"type":"function","function":{"name":"multi_agent_v1__close_agent"}}
	}`

	testChatCompletionToResponses_convertRequestBody(t, responsesReqJSON, expectedChatReqJSON)
}

func TestChatCompletionToResponses_convertRequestBody_FilterCustomTools(t *testing.T) {
	testChatCompletionToResponses_convertRequestBody(t, `{
		"model":"m","input":"hi","tools":[{"type":"custom","name":"apply_patch"}],"tool_choice":"required"
	}`, `{
		"model":"m","messages":[{"role":"user","content":"hi"}],"tool_choice":"required"
	}`)

	testChatCompletionToResponses_convertRequestBody(t, `{
		"model":"m",
		"tools":[
			{"type":"custom","name":"apply_patch"},
			{"type":"function","name":"apply_patch","parameters":{"type":"object"}},
			{"type":"namespace","name":"ns","tools":[{"type":"custom","name":"exec"}]}
		],
		"input":[
			{"role":"assistant","content":"editing"},
			{"type":"custom_tool_call","name":"apply_patch","call_id":"c1","input":"patch"},
			{"type":"function_call","name":"apply_patch","call_id":"c2","arguments":"{}"},
			{"type":"custom_tool_call_output","call_id":"c1","output":"ignored"},
			{"type":"function_call_output","call_id":"c2","output":"ok"}
		]
	}`, `{
		"model":"m",
		"tools":[{"type":"function","function":{"name":"apply_patch","description":"","parameters":{"type":"object"}}}],
		"messages":[
			{"role":"assistant","content":"editing","tool_calls":[{"id":"c2","index":0,"type":"function","function":{"name":"apply_patch","arguments":"{}"}}]},
			{"role":"tool","tool_call_id":"c2","content":"ok"}
		]
	}`)
}

func TestChatCompletionToResponses_convertRequestBody_CustomAndToolSearch(t *testing.T) {
	responsesReqJSON := `{
		"model":"gpt-5.4",
		"tools":[
			{"type":"custom","name":"apply_patch","description":"Apply a patch","format":{"type":"grammar","syntax":"lark"}},
			{"type":"tool_search","execution":"client"}
		],
		"tool_choice":{"type":"custom","name":"apply_patch"},
		"input":[
			{"type":"custom_tool_call","call_id":"call_patch","name":"apply_patch","input":"*** Begin Patch\n*** End Patch"},
			{"type":"custom_tool_call_output","call_id":"call_patch","output":"ok"},
			{"type":"tool_search_call","call_id":"call_search","execution":"client","arguments":{"query":"shell"}},
			{"type":"tool_search_output","call_id":"call_search","output":[],"tools":[
				{"type":"custom","name":"apply_patch"},
				{"type":"namespace","name":"hidden","tools":[{"type":"custom","name":"exec"}]},
				{"type":"namespace","name":"multi_agent_v1","tools":[{"type":"custom","name":"exec"},{"type":"function","name":"close_agent","parameters":{"type":"object"}}]}
			]},
			{"type":"function_call","call_id":"call_close","name":"close_agent","namespace":"multi_agent_v1","arguments":"{}"}
		]
	}`
	expectedChatReqJSON := `{
		"model":"gpt-5.4",
		"messages":[
			{"role":"assistant","tool_calls":[{"id":"call_search","index":0,"type":"function","function":{"name":"tool_search","arguments":"{\"query\":\"shell\"}"}}]},
			{"role":"tool","tool_call_id":"call_search","content":"{\"type\":\"tool_search_output\",\"call_id\":\"call_search\",\"output\":[],\"tools\":[{\"type\":\"namespace\",\"name\":\"multi_agent_v1\",\"tools\":[{\"type\":\"function\",\"name\":\"close_agent\",\"parameters\":{\"type\":\"object\"}}]}]}"},
			{"role":"assistant","tool_calls":[{"id":"call_close","index":1,"type":"function","function":{"name":"multi_agent_v1__close_agent","arguments":"{}"}}]}
		],
		"tools":[
			{"type":"function","function":{"name":"tool_search","description":"Search and load Codex tools, plugins, connectors, and MCP namespaces for the current task.","parameters":{"type":"object","properties":{"query":{"type":"string","description":"Search query for tools or connectors to load."},"limit":{"type":"integer","description":"Maximum number of tool groups to return."}},"required":["query"]}}},
			{"type":"function","function":{"name":"multi_agent_v1__close_agent","description":"","parameters":{"type":"object"}}}
		],
		"tool_choice":{"type":"custom","custom":{"name":"apply_patch"}}
	}`

	testChatCompletionToResponses_convertRequestBody(t, responsesReqJSON, expectedChatReqJSON)
}

func TestChatCompletionToResponses_convertRequestBody_ToolSearchChoice(t *testing.T) {
	req := octollm.NewBodyFromBytes([]byte(`{"model":"m","input":"hi","tools":[{"type":"tool_search"}],"tool_choice":{"type":"tool_search"}}`), &octollm.JSONParser[openai.ResponsesRequest]{})
	converter := NewChatCompletionToResponses(nil)
	newBody, err := converter.convertRequestBody(context.Background(), req, newResponsesConversion())
	require.NoError(t, err)
	parsed, err := newBody.Parsed()
	require.NoError(t, err)
	chatReq := parsed.(*openai.ChatCompletionRequest)
	choice, ok := chatReq.ToolChoice.(openai.ToolChoiceObject)
	require.True(t, ok)
	require.NotNil(t, choice.Function)
	assert.Equal(t, responsesToolSearchName, choice.Function.Name)
	require.Len(t, chatReq.Tools, 1)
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

func testChatCompletionToResponses_convertNonStreamResponseBodyWithConversion(t *testing.T, chatRespJSON, expectedResponsesRespJSON string, conversion *responsesConversion) {
	ctx := context.Background()
	srcBody := octollm.NewBodyFromBytes([]byte(chatRespJSON), &octollm.JSONParser[openai.ChatCompletionResponse]{})

	converter := NewChatCompletionToResponses(nil)
	newBody, err := converter.convertNonStreamResponseBody(ctx, srcBody, conversion)
	require.NoError(t, err)

	bytes, err := newBody.Bytes()
	require.NoError(t, err)
	assert.JSONEq(t, expectedResponsesRespJSON, string(bytes))
}

func testChatCompletionToResponses_convertNonStreamResponseBody(t *testing.T, chatRespJSON, expectedResponsesRespJSON string) {
	testChatCompletionToResponses_convertNonStreamResponseBodyWithConversion(t, chatRespJSON, expectedResponsesRespJSON, newResponsesConversion())
}

func testChatCompletionToResponses_convertNonStreamResponseBodyWithTools(t *testing.T, chatRespJSON, expectedResponsesRespJSON string, tools []*openai.ResponseTool) {
	conversion := newResponsesConversion()
	conversion.registerTools(tools)
	testChatCompletionToResponses_convertNonStreamResponseBodyWithConversion(t, chatRespJSON, expectedResponsesRespJSON, conversion)
}

func TestChatCompletionToResponses_convertNonStreamResponseBody_ToolCall(t *testing.T) {
	chatRespJSON := `{
		"id": "c2", "object": "chat.completion", "created": 1, "model": "gpt-4o",
		"choices": [{"index": 0, "finish_reason": "tool_calls", "message": {"role": "assistant", "tool_calls": [{"id": "call_1", "index": 0, "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"Tokyo\"}"}}]}}],
		"usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
	}`
	expectedResponsesRespJSON := `{
		"id": "c2", "object": "response", "created_at": 1, "status": "completed", "model": "gpt-4o",
		"output": [{"id": "fc_0", "type": "function_call", "call_id": "call_1", "name": "get_weather", "arguments": "{\"city\":\"Tokyo\"}"}],
		"usage": {"input_tokens": 10, "output_tokens": 5, "total_tokens": 15}
	}`

	testChatCompletionToResponses_convertNonStreamResponseBody(t, chatRespJSON, expectedResponsesRespJSON)
}

func TestResponsesToolCallItem_TruncatedArguments(t *testing.T) {
	const args = `{"city":"Tok`
	item := newResponsesConversion().responsesToolCallItem(&openai.MessageToolCall{
		Function: &openai.ToolCallFunction{Name: "get_weather", Arguments: args},
	}, 0)
	require.NotNil(t, item)
	require.NotNil(t, item.Arguments)
	assert.Equal(t, args, *item.Arguments)
}

func TestChatCompletionToResponses_convertNonStreamResponseBody_Reasoning(t *testing.T) {
	chatRespJSON := `{
		"id": "c3", "object": "chat.completion", "created": 1, "model": "o3",
		"choices": [{"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": [{"type": "text", "text": "Answer"}], "reasoning_content": [{"type": "text", "text": "Think"}, {"type": "text", "text": "ing..."}]}}],
		"usage": {"prompt_tokens": 10, "completion_tokens": 3, "total_tokens": 13, "completion_tokens_details": {"reasoning_tokens": 2}}
	}`
	expectedResponsesRespJSON := `{
		"id": "c3", "object": "response", "created_at": 1, "status": "completed", "model": "o3",
		"output": [
			{"id": "rs_0", "type": "reasoning", "content": [{"type": "reasoning_text", "text": "Thinking..."}], "summary": []},
			{"id": "msg_1", "type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "Answer"}]}
		],
		"usage": {"input_tokens": 10, "output_tokens": 3, "total_tokens": 13, "output_tokens_details": {"reasoning_tokens": 2}}
	}`

	testChatCompletionToResponses_convertNonStreamResponseBody(t, chatRespJSON, expectedResponsesRespJSON)
}

func TestChatCompletionToResponses_convertNonStreamResponseBody_ToolVariants(t *testing.T) {
	chatRespJSON := `{
		"id":"tools_1","object":"chat.completion","created":1,"model":"gpt-5.4",
		"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","reasoning_content":"Think","tool_calls":[
			{"id":"call_custom","index":0,"type":"custom","custom":{"name":"apply_patch","input":"*** Begin Patch\n*** End Patch"}},
			{"id":"call_search","index":1,"type":"function","function":{"name":"tool_search","arguments":"{\"query\":\"shell\",\"limit\":3}"}},
			{"id":"call_close","index":2,"type":"function","function":{"name":"multi_agent_v1__close_agent","arguments":"{}"}}
		]}}],
		"usage":{"prompt_tokens":10,"completion_tokens":8,"total_tokens":18}
	}`
	expectedResponsesRespJSON := `{
		"id":"tools_1","object":"response","created_at":1,"status":"completed","model":"gpt-5.4",
		"output":[
			{"id":"rs_0","type":"reasoning","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]},
			{"id":"ctc_1","type":"custom_tool_call","call_id":"call_custom","name":"apply_patch","input":"*** Begin Patch\n*** End Patch"},
			{"id":"tsc_2","type":"tool_search_call","call_id":"call_search","execution":"client","arguments":{"query":"shell","limit":3}},
			{"id":"fc_3","type":"function_call","call_id":"call_close","name":"close_agent","namespace":"multi_agent_v1","arguments":"{}"}
		],
		"usage":{"input_tokens":10,"output_tokens":8,"total_tokens":18}
	}`
	tools := []*openai.ResponseTool{
		{Type: "custom", Name: "apply_patch"},
		{Type: "tool_search", Execution: "client"},
		{Type: "namespace", Name: "multi_agent_v1", Tools: []*openai.ResponseTool{{Type: "function", Name: "close_agent"}}},
	}

	testChatCompletionToResponses_convertNonStreamResponseBodyWithTools(t, chatRespJSON, expectedResponsesRespJSON, tools)
}

func TestChatCompletionToResponses_convertNonStreamResponseBody_CustomDoesNotUseFunctionMap(t *testing.T) {
	chatRespJSON := `{
		"id":"custom_collision","object":"chat.completion","created":1,"model":"m",
		"choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"call_1","index":0,"type":"custom","custom":{"name":"ns__apply_patch","input":"patch"}}]}}]
	}`
	expectedResponsesRespJSON := `{
		"id":"custom_collision","object":"response","created_at":1,"status":"completed","model":"m",
		"output":[{"id":"ctc_0","type":"custom_tool_call","call_id":"call_1","name":"ns__apply_patch","input":"patch"}]
	}`
	tools := []*openai.ResponseTool{{Type: "namespace", Name: "ns", Tools: []*openai.ResponseTool{{Type: "function", Name: "apply_patch"}}}}

	testChatCompletionToResponses_convertNonStreamResponseBodyWithTools(t, chatRespJSON, expectedResponsesRespJSON, tools)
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
		"output": [{"id": "msg_0", "type": "message", "role": "assistant", "status": "incomplete", "content": [{"type": "output_text", "text": "partial"}]}],
		"usage": {"input_tokens": 10, "output_tokens": 7, "total_tokens": 17}
	}`

	testChatCompletionToResponses_convertNonStreamResponseBody(t, chatRespJSON, expectedResponsesRespJSON)
}

func TestChatCompletionToResponses_convertNonStreamResponseBody_TerminalSemantics(t *testing.T) {
	testCases := []struct {
		name                      string
		chatRespJSON              string
		expectedResponsesRespJSON string
	}{
		{
			name: "ReasoningOnlyLength",
			chatRespJSON: `{
				"id":"c5","object":"chat.completion","created":1,"model":"o3",
				"choices":[{"index":0,"finish_reason":"length","message":{"role":"assistant","reasoning_content":"Think"}}],
				"usage":{"prompt_tokens":10,"completion_tokens":7,"total_tokens":17,"completion_tokens_details":{"reasoning_tokens":7}}
			}`,
			expectedResponsesRespJSON: `{
				"id":"c5","object":"response","created_at":1,"status":"incomplete","model":"o3",
				"incomplete_details":{"reason":"max_output_tokens"},
				"output":[{"id":"rs_0","type":"reasoning","status":"incomplete","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]}],
				"usage":{"input_tokens":10,"output_tokens":7,"total_tokens":17,"output_tokens_details":{"reasoning_tokens":7}}
			}`,
		},
		{
			name: "PartialTextContentFilter",
			chatRespJSON: `{
				"id":"c6","object":"chat.completion","created":1,"model":"gpt-4o",
				"choices":[{"index":0,"finish_reason":"content_filter","message":{"role":"assistant","content":"partial"}}],
				"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}
			}`,
			expectedResponsesRespJSON: `{
				"id":"c6","object":"response","created_at":1,"status":"incomplete","model":"gpt-4o",
				"incomplete_details":{"reason":"content_filter"},
				"output":[{"id":"msg_0","type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"partial"}]}],
				"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}
			}`,
		},
		{
			name: "ReasoningOnlyContentFilter",
			chatRespJSON: `{
				"id":"c7","object":"chat.completion","created":1,"model":"o3",
				"choices":[{"index":0,"finish_reason":"content_filter","message":{"role":"assistant","reasoning_content":"Think"}}],
				"usage":{"prompt_tokens":10,"completion_tokens":7,"total_tokens":17}
			}`,
			expectedResponsesRespJSON: `{
				"id":"c7","object":"response","created_at":1,"status":"incomplete","model":"o3",
				"incomplete_details":{"reason":"content_filter"},
				"output":[{"id":"rs_0","type":"reasoning","status":"incomplete","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]}],
				"usage":{"input_tokens":10,"output_tokens":7,"total_tokens":17}
			}`,
		},
		{
			name: "ContentFilterWithoutOutput",
			chatRespJSON: `{
				"id":"c8","object":"chat.completion","created":1,"model":"gpt-4o",
				"choices":[{"index":0,"finish_reason":"content_filter","message":{"role":"assistant","content":""}}],
				"usage":{"prompt_tokens":10,"completion_tokens":0,"total_tokens":10}
			}`,
			expectedResponsesRespJSON: `{
				"id":"c8","object":"response","created_at":1,"status":"incomplete","model":"gpt-4o",
				"incomplete_details":{"reason":"content_filter"},
				"usage":{"input_tokens":10,"output_tokens":0,"total_tokens":10}
			}`,
		},
		{
			name: "ReasoningOnlyStop",
			chatRespJSON: `{
				"id":"c9","object":"chat.completion","created":1,"model":"o3",
				"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","reasoning_content":"Think","content":""}}],
				"usage":{"prompt_tokens":10,"completion_tokens":7,"total_tokens":17}
			}`,
			expectedResponsesRespJSON: `{
				"id":"c9","object":"response","created_at":1,"status":"failed","model":"o3",
				"error":{"code":"no_output","message":"model produced reasoning but no output text or executable tool call"},
				"output":[{"id":"rs_0","type":"reasoning","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]}],
				"usage":{"input_tokens":10,"output_tokens":7,"total_tokens":17}
			}`,
		},
		{
			name: "ReasoningWithToolCallStop",
			chatRespJSON: `{
				"id":"c10","object":"chat.completion","created":1,"model":"o3",
				"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","reasoning_content":"Think","tool_calls":[{"id":"call_1","index":0,"type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Tokyo\"}"}}]}}],
				"usage":{"prompt_tokens":10,"completion_tokens":8,"total_tokens":18}
			}`,
			expectedResponsesRespJSON: `{
				"id":"c10","object":"response","created_at":1,"status":"completed","model":"o3",
				"output":[
					{"id":"rs_0","type":"reasoning","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]},
					{"id":"fc_1","type":"function_call","call_id":"call_1","name":"get_weather","arguments":"{\"city\":\"Tokyo\"}"}
				],
				"usage":{"input_tokens":10,"output_tokens":8,"total_tokens":18}
			}`,
		},
		{
			name: "EmptyStopWithoutReasoning",
			chatRespJSON: `{
				"id":"c11","object":"chat.completion","created":1,"model":"gpt-4o",
				"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":""}}],
				"usage":{"prompt_tokens":10,"completion_tokens":0,"total_tokens":10}
			}`,
			expectedResponsesRespJSON: `{
				"id":"c11","object":"response","created_at":1,"status":"completed","model":"gpt-4o",
				"usage":{"input_tokens":10,"output_tokens":0,"total_tokens":10}
			}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			testChatCompletionToResponses_convertNonStreamResponseBody(t, tc.chatRespJSON, tc.expectedResponsesRespJSON)
		})
	}
}

func runChatCompletionToResponses_convertStreamResponse(t *testing.T, chatChunks []string) []string {
	return runChatCompletionToResponses_convertStreamResponseWithConversion(t, chatChunks, newResponsesConversion())
}

func runChatCompletionToResponses_convertStreamResponseWithConversion(t *testing.T, chatChunks []string, conversion *responsesConversion) []string {
	httpReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/", nil)
	req := octollm.NewRequest(httpReq, octollm.APIFormatResponses)
	converter := NewChatCompletionToResponses(nil)

	inCh := make(chan *octollm.StreamChunk)
	closed := false
	closeFunc := func() { closed = true }

	go func() {
		defer close(inCh)
		for _, chunk := range chatChunks {
			body := octollm.NewBodyFromBytes([]byte(chunk), &octollm.JSONParser[openai.ChatCompletionStreamChunk]{})
			inCh <- &octollm.StreamChunk{Body: body}
		}
	}()
	inStream := octollm.NewStreamChan(inCh, closeFunc)

	dstStream, err := converter.convertStreamResponse(req, inStream, conversion)
	require.NoError(t, err)

	var responsesChunks []string
	for dstChunk := range dstStream.Chan() {
		bodyBytes, err := dstChunk.Body.Bytes()
		require.NoError(t, err)

		typeStr := gjson.GetBytes(bodyBytes, "type").String()
		require.Equal(t, typeStr, dstChunk.Metadata["event"])
		require.Equal(t, fmt.Sprint(len(responsesChunks)), gjson.GetBytes(bodyBytes, "sequence_number").Raw)
		bodyBytes, err = sjson.DeleteBytes(bodyBytes, "sequence_number")
		require.NoError(t, err)
		responsesChunks = append(responsesChunks, string(bodyBytes))
	}
	dstStream.Close()

	require.True(t, closed)
	return responsesChunks
}

func testChatCompletionToResponses_convertStreamResponse(t *testing.T, chatChunks, expectedResponsesChunks []string) {
	responsesChunks := runChatCompletionToResponses_convertStreamResponse(t, chatChunks)
	require.Len(t, responsesChunks, len(expectedResponsesChunks))
	for i, expected := range expectedResponsesChunks {
		require.JSONEq(t, expected, responsesChunks[i])
	}
}

func TestChatCompletionToResponses_convertStreamResponse_SimpleText(t *testing.T) {
	chatChunks := []string{
		`{"id":"c1","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"role":"assistant","content":"Hello"},"finish_reason":null}]}`,
		`{"id":"c1","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"content":""},"finish_reason":"stop"}]}`,
		`{"id":"c1","object":"chat.completion.chunk","model":"gpt-4o","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":1,"total_tokens":11}}`,
		`[DONE]`,
	}

	expectedResponsesChunks := []string{
		`{"type":"response.created","response":{"id":"c1","object":"response","status":"in_progress","model":"gpt-4o","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}}`,
		`{"type":"response.in_progress","response":{"id":"c1","object":"response","status":"in_progress","model":"gpt-4o","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_0","type":"message","role":"assistant","status":"in_progress","content":[]}}`,
		`{"type":"response.content_part.added","item_id":"msg_0","output_index":0,"content_index":0,"part":{"type":"output_text"}}`,
		`{"type":"response.output_text.delta","item_id":"msg_0","output_index":0,"content_index":0,"delta":"Hello"}`,
		`{"type":"response.output_text.done","item_id":"msg_0","output_index":0,"content_index":0,"text":"Hello"}`,
		`{"type":"response.content_part.done","item_id":"msg_0","output_index":0,"content_index":0}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"id":"msg_0","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hello"}]}}`,
		`{"type":"response.completed","response":{"id":"c1","object":"response","status":"completed","model":"gpt-4o","output":[{"id":"msg_0","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"Hello"}]}],"usage":{"input_tokens":10,"output_tokens":1,"total_tokens":11}}}`,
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
		`{"type":"response.created","response":{"id":"c2","object":"response","status":"in_progress","model":"gpt-4o","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}}`,
		`{"type":"response.in_progress","response":{"id":"c2","object":"response","status":"in_progress","model":"gpt-4o","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"fc_0","type":"function_call","call_id":"call_1","name":"get_weather","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc_0","output_index":0,"delta":"{\"city\":"}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc_0","output_index":0,"delta":"\"Tokyo\"}"}`,
		`{"type":"response.function_call_arguments.done","item_id":"fc_0","output_index":0,"arguments":"{\"city\":\"Tokyo\"}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"id":"fc_0","type":"function_call","call_id":"call_1","name":"get_weather","arguments":"{\"city\":\"Tokyo\"}"}}`,
		`{"type":"response.completed","response":{"id":"c2","object":"response","status":"completed","model":"gpt-4o","output":[{"id":"fc_0","type":"function_call","call_id":"call_1","name":"get_weather","arguments":"{\"city\":\"Tokyo\"}"}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}}`,
	}

	testChatCompletionToResponses_convertStreamResponse(t, chatChunks, expectedResponsesChunks)
}

func TestChatCompletionToResponses_convertStreamResponse_ToolVariants(t *testing.T) {
	conversion := newResponsesConversion()
	conversion.registerTools([]*openai.ResponseTool{
		{Type: "namespace", Name: "multi_agent_v1", Tools: []*openai.ResponseTool{{Type: "function", Name: "close_agent"}}},
		{Type: "custom", Name: "apply_patch"},
		{Type: "tool_search", Execution: "client"},
	})
	chatChunks := []string{
		`{"id":"tools_2","object":"chat.completion.chunk","created":1,"model":"gpt-5.4","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_close","type":"function","function":{"name":"multi_agent_v1__close_agent","arguments":"{}"}}]},"finish_reason":null}]}`,
		`{"id":"tools_2","object":"chat.completion.chunk","created":1,"model":"gpt-5.4","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_custom","type":"custom","custom":{"name":"apply_patch","input":"patch "}}]},"finish_reason":null}]}`,
		`{"id":"tools_2","object":"chat.completion.chunk","created":1,"model":"gpt-5.4","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"type":"custom","custom":{"name":"","input":"input"}}]},"finish_reason":null}]}`,
		`{"id":"tools_2","object":"chat.completion.chunk","created":1,"model":"gpt-5.4","choices":[{"index":0,"delta":{"tool_calls":[{"index":2,"id":"call_search","type":"function","function":{"name":"tool_search","arguments":"{\"query\":"}}]},"finish_reason":null}]}`,
		`{"id":"tools_2","object":"chat.completion.chunk","created":1,"model":"gpt-5.4","choices":[{"index":0,"delta":{"tool_calls":[{"index":2,"function":{"name":"","arguments":"\"shell\"}"}}]},"finish_reason":null}]}`,
		`{"id":"tools_2","object":"chat.completion.chunk","created":1,"model":"gpt-5.4","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		`{"id":"tools_2","object":"chat.completion.chunk","created":1,"model":"gpt-5.4","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":8,"total_tokens":18}}`,
		`[DONE]`,
	}
	expectedResponsesChunks := []string{
		`{"type":"response.created","response":{"id":"tools_2","object":"response","created_at":1,"status":"in_progress","model":"gpt-5.4","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}}`,
		`{"type":"response.in_progress","response":{"id":"tools_2","object":"response","created_at":1,"status":"in_progress","model":"gpt-5.4","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"fc_0","type":"function_call","call_id":"call_close","name":"close_agent","namespace":"multi_agent_v1","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc_0","output_index":0,"delta":"{}"}`,
		`{"type":"response.function_call_arguments.done","item_id":"fc_0","output_index":0,"arguments":"{}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"id":"fc_0","type":"function_call","call_id":"call_close","name":"close_agent","namespace":"multi_agent_v1","arguments":"{}"}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"id":"ctc_1","type":"custom_tool_call","status":"in_progress","call_id":"call_custom","name":"apply_patch","input":""}}`,
		`{"type":"response.custom_tool_call_input.delta","item_id":"ctc_1","output_index":1,"delta":"patch "}`,
		`{"type":"response.custom_tool_call_input.delta","item_id":"ctc_1","output_index":1,"delta":"input"}`,
		`{"type":"response.custom_tool_call_input.done","item_id":"ctc_1","output_index":1,"input":"patch input"}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"id":"ctc_1","type":"custom_tool_call","status":"completed","call_id":"call_custom","name":"apply_patch","input":"patch input"}}`,
		`{"type":"response.output_item.added","output_index":2,"item":{"id":"tsc_2","type":"tool_search_call","status":"in_progress","call_id":"call_search","execution":"client","arguments":{}}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"tsc_2","output_index":2,"delta":"{\"query\":"}`,
		`{"type":"response.function_call_arguments.delta","item_id":"tsc_2","output_index":2,"delta":"\"shell\"}"}`,
		`{"type":"response.function_call_arguments.done","item_id":"tsc_2","output_index":2,"arguments":"{\"query\":\"shell\"}"}`,
		`{"type":"response.output_item.done","output_index":2,"item":{"id":"tsc_2","type":"tool_search_call","status":"completed","call_id":"call_search","execution":"client","arguments":{"query":"shell"}}}`,
		`{"type":"response.completed","response":{"id":"tools_2","object":"response","created_at":1,"status":"completed","model":"gpt-5.4","output":[{"id":"fc_0","type":"function_call","call_id":"call_close","name":"close_agent","namespace":"multi_agent_v1","arguments":"{}"},{"id":"ctc_1","type":"custom_tool_call","status":"completed","call_id":"call_custom","name":"apply_patch","input":"patch input"},{"id":"tsc_2","type":"tool_search_call","status":"completed","call_id":"call_search","execution":"client","arguments":{"query":"shell"}}],"usage":{"input_tokens":10,"output_tokens":8,"total_tokens":18}}}`,
	}

	responsesChunks := runChatCompletionToResponses_convertStreamResponseWithConversion(t, chatChunks, conversion)
	require.Len(t, responsesChunks, len(expectedResponsesChunks))
	for i, expected := range expectedResponsesChunks {
		require.JSONEq(t, expected, responsesChunks[i])
	}
}

func TestChatCompletionToResponses_convertStreamResponse_ReasoningOnlyLength(t *testing.T) {
	chatChunks := []string{
		`{"id":"c12","object":"chat.completion.chunk","created":1,"model":"o3","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Think"},"finish_reason":null}]}`,
		`{"id":"c12","object":"chat.completion.chunk","created":1,"model":"o3","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`,
		`{"id":"c12","object":"chat.completion.chunk","created":1,"model":"o3","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8,"completion_tokens_details":{"reasoning_tokens":3}}}`,
		`[DONE]`,
	}

	expectedResponsesChunks := []string{
		`{"type":"response.created","response":{"id":"c12","object":"response","created_at":1,"status":"in_progress","model":"o3","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}}`,
		`{"type":"response.in_progress","response":{"id":"c12","object":"response","created_at":1,"status":"in_progress","model":"o3","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"rs_0","type":"reasoning","status":"in_progress","content":[],"summary":[]}}`,
		`{"type":"response.content_part.added","item_id":"rs_0","output_index":0,"content_index":0,"part":{"type":"reasoning_text","text":""}}`,
		`{"type":"response.reasoning_text.delta","item_id":"rs_0","output_index":0,"content_index":0,"delta":"Think"}`,
		`{"type":"response.reasoning_text.done","item_id":"rs_0","output_index":0,"content_index":0,"text":"Think"}`,
		`{"type":"response.content_part.done","item_id":"rs_0","output_index":0,"content_index":0,"part":{"type":"reasoning_text","text":"Think"}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_0","type":"reasoning","status":"incomplete","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]}}`,
		`{"type":"response.incomplete","response":{"id":"c12","object":"response","created_at":1,"status":"incomplete","model":"o3","incomplete_details":{"reason":"max_output_tokens"},"output":[{"id":"rs_0","type":"reasoning","status":"incomplete","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8,"output_tokens_details":{"reasoning_tokens":3}}}}`,
	}

	testChatCompletionToResponses_convertStreamResponse(t, chatChunks, expectedResponsesChunks)
}

func TestChatCompletionToResponses_convertStreamResponse_TerminalSemantics(t *testing.T) {
	testCases := []struct {
		name             string
		chatChunks       []string
		expectedArgsDone string
		expectedItemDone string
		expectedTerminal string
	}{
		{
			name: "PartialTextLength",
			chatChunks: []string{
				`{"id":"c13","object":"chat.completion.chunk","created":1,"model":"o3","choices":[{"index":0,"delta":{"reasoning_content":"Think"},"finish_reason":null}]}`,
				`{"id":"c13","object":"chat.completion.chunk","created":1,"model":"o3","choices":[{"index":0,"delta":{"content":"partial"},"finish_reason":null}]}`,
				`{"id":"c13","object":"chat.completion.chunk","created":1,"model":"o3","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`,
				`{"id":"c13","object":"chat.completion.chunk","created":1,"model":"o3","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`,
				`[DONE]`,
			},
			expectedItemDone: `{"type":"response.output_item.done","output_index":1,"item":{"id":"msg_1","type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"partial"}]}}`,
			expectedTerminal: `{"type":"response.incomplete","response":{"id":"c13","object":"response","created_at":1,"status":"incomplete","model":"o3","incomplete_details":{"reason":"max_output_tokens"},"output":[{"id":"rs_0","type":"reasoning","status":"completed","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]},{"id":"msg_1","type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"partial"}]}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`,
		},
		{
			name: "PartialTextContentFilter",
			chatChunks: []string{
				`{"id":"c14","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"content":"partial"},"finish_reason":null}]}`,
				`{"id":"c14","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"content_filter"}]}`,
				`{"id":"c14","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`,
				`[DONE]`,
			},
			expectedItemDone: `{"type":"response.output_item.done","output_index":0,"item":{"id":"msg_0","type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"partial"}]}}`,
			expectedTerminal: `{"type":"response.incomplete","response":{"id":"c14","object":"response","created_at":1,"status":"incomplete","model":"gpt-4o","incomplete_details":{"reason":"content_filter"},"output":[{"id":"msg_0","type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"partial"}]}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}}`,
		},
		{
			name: "ReasoningOnlyContentFilter",
			chatChunks: []string{
				`{"id":"c15","object":"chat.completion.chunk","created":1,"model":"o3","choices":[{"index":0,"delta":{"reasoning_content":"Think"},"finish_reason":null}]}`,
				`{"id":"c15","object":"chat.completion.chunk","created":1,"model":"o3","choices":[{"index":0,"delta":{},"finish_reason":"content_filter"}]}`,
				`{"id":"c15","object":"chat.completion.chunk","created":1,"model":"o3","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`,
				`[DONE]`,
			},
			expectedItemDone: `{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_0","type":"reasoning","status":"incomplete","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]}}`,
			expectedTerminal: `{"type":"response.incomplete","response":{"id":"c15","object":"response","created_at":1,"status":"incomplete","model":"o3","incomplete_details":{"reason":"content_filter"},"output":[{"id":"rs_0","type":"reasoning","status":"incomplete","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}}`,
		},
		{
			name: "ContentFilterWithoutOutput",
			chatChunks: []string{
				`{"id":"c16","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"content_filter"}]}`,
				`{"id":"c16","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":0,"total_tokens":10}}`,
				`[DONE]`,
			},
			expectedTerminal: `{"type":"response.incomplete","response":{"id":"c16","object":"response","created_at":1,"status":"incomplete","model":"gpt-4o","incomplete_details":{"reason":"content_filter"},"usage":{"input_tokens":10,"output_tokens":0,"total_tokens":10}}}`,
		},
		{
			name: "ReasoningOnlyStop",
			chatChunks: []string{
				`{"id":"c17","object":"chat.completion.chunk","created":1,"model":"o3","choices":[{"index":0,"delta":{"reasoning_content":"Think"},"finish_reason":null}]}`,
				`{"id":"c17","object":"chat.completion.chunk","created":1,"model":"o3","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				`{"id":"c17","object":"chat.completion.chunk","created":1,"model":"o3","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`,
				`[DONE]`,
			},
			expectedItemDone: `{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_0","type":"reasoning","status":"completed","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]}}`,
			expectedTerminal: `{"type":"response.failed","response":{"id":"c17","object":"response","created_at":1,"status":"failed","model":"o3","error":{"code":"no_output","message":"model produced reasoning but no output text or executable tool call"},"output":[{"id":"rs_0","type":"reasoning","status":"completed","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}}`,
		},
		{
			name: "ReasoningWithToolCallStop",
			chatChunks: []string{
				`{"id":"c18","object":"chat.completion.chunk","created":1,"model":"o3","choices":[{"index":0,"delta":{"reasoning_content":"Think"},"finish_reason":null}]}`,
				`{"id":"c18","object":"chat.completion.chunk","created":1,"model":"o3","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Tokyo\"}"}}]},"finish_reason":null}]}`,
				`{"id":"c18","object":"chat.completion.chunk","created":1,"model":"o3","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
				`{"id":"c18","object":"chat.completion.chunk","created":1,"model":"o3","choices":[],"usage":{"prompt_tokens":5,"completion_tokens":8,"total_tokens":13}}`,
				`[DONE]`,
			},
			expectedItemDone: `{"type":"response.output_item.done","output_index":1,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"get_weather","arguments":"{\"city\":\"Tokyo\"}"}}`,
			expectedTerminal: `{"type":"response.completed","response":{"id":"c18","object":"response","created_at":1,"status":"completed","model":"o3","output":[{"id":"rs_0","type":"reasoning","status":"completed","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]},{"id":"fc_1","type":"function_call","call_id":"call_1","name":"get_weather","arguments":"{\"city\":\"Tokyo\"}"}],"usage":{"input_tokens":5,"output_tokens":8,"total_tokens":13}}}`,
		},
		{
			name: "ToolCallLength",
			chatChunks: []string{
				`{"id":"c19","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":"{\"city\":\"Tok"}}]},"finish_reason":null}]}`,
				`{"id":"c19","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`,
				`{"id":"c19","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
				`[DONE]`,
			},
			expectedArgsDone: `{"type":"response.function_call_arguments.done","item_id":"fc_0","output_index":0,"arguments":"{\"city\":\"Tok"}`,
			expectedItemDone: `{"type":"response.output_item.done","output_index":0,"item":{"id":"fc_0","type":"function_call","status":"incomplete","call_id":"call_1","name":"get_weather","arguments":"{\"city\":\"Tok"}}`,
			expectedTerminal: `{"type":"response.incomplete","response":{"id":"c19","object":"response","created_at":1,"status":"incomplete","model":"gpt-4o","incomplete_details":{"reason":"max_output_tokens"},"output":[{"id":"fc_0","type":"function_call","status":"incomplete","call_id":"call_1","name":"get_weather","arguments":"{\"city\":\"Tok"}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}}`,
		},
		{
			name: "ToolCallLengthBeforeArguments",
			chatChunks: []string{
				`{"id":"c19","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"get_weather","arguments":""}}]},"finish_reason":null}]}`,
				`{"id":"c19","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}`,
				`{"id":"c19","object":"chat.completion.chunk","created":1,"model":"gpt-4o","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
				`[DONE]`,
			},
			expectedArgsDone: `{"type":"response.function_call_arguments.done","item_id":"fc_0","output_index":0,"arguments":""}`,
			expectedItemDone: `{"type":"response.output_item.done","output_index":0,"item":{"id":"fc_0","type":"function_call","status":"incomplete","call_id":"call_1","name":"get_weather","arguments":""}}`,
			expectedTerminal: `{"type":"response.incomplete","response":{"id":"c19","object":"response","created_at":1,"status":"incomplete","model":"gpt-4o","incomplete_details":{"reason":"max_output_tokens"},"output":[{"id":"fc_0","type":"function_call","status":"incomplete","call_id":"call_1","name":"get_weather","arguments":""}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15}}}`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			chunks := runChatCompletionToResponses_convertStreamResponse(t, tc.chatChunks)
			require.NotEmpty(t, chunks)

			terminalCount := 0
			for i, chunk := range chunks {
				switch gjson.Get(chunk, "type").String() {
				case "response.completed", "response.incomplete", "response.failed":
					terminalCount++
					require.Equal(t, len(chunks)-1, i)
				}
			}
			require.Equal(t, 1, terminalCount)
			require.JSONEq(t, tc.expectedTerminal, chunks[len(chunks)-1])
			if tc.expectedArgsDone != "" {
				require.GreaterOrEqual(t, len(chunks), 3)
				require.JSONEq(t, tc.expectedArgsDone, chunks[len(chunks)-3])
			}
			if tc.expectedItemDone != "" {
				require.GreaterOrEqual(t, len(chunks), 2)
				require.JSONEq(t, tc.expectedItemDone, chunks[len(chunks)-2])
			}
		})
	}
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
		`{"type":"response.created","response":{"id":"c3","object":"response","status":"in_progress","model":"o3","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}}`,
		`{"type":"response.in_progress","response":{"id":"c3","object":"response","status":"in_progress","model":"o3","usage":{"input_tokens":0,"output_tokens":0,"total_tokens":0}}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"id":"rs_0","type":"reasoning","status":"in_progress","content":[],"summary":[]}}`,
		`{"type":"response.content_part.added","item_id":"rs_0","output_index":0,"content_index":0,"part":{"type":"reasoning_text","text":""}}`,
		`{"type":"response.reasoning_text.delta","item_id":"rs_0","output_index":0,"content_index":0,"delta":"Think"}`,
		`{"type":"response.reasoning_text.done","item_id":"rs_0","output_index":0,"content_index":0,"text":"Think"}`,
		`{"type":"response.content_part.done","item_id":"rs_0","output_index":0,"content_index":0,"part":{"type":"reasoning_text","text":"Think"}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_0","type":"reasoning","status":"completed","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"id":"msg_1","type":"message","role":"assistant","status":"in_progress","content":[]}}`,
		`{"type":"response.content_part.added","item_id":"msg_1","output_index":1,"content_index":0,"part":{"type":"output_text"}}`,
		`{"type":"response.output_text.delta","item_id":"msg_1","output_index":1,"content_index":0,"delta":"42"}`,
		`{"type":"response.output_text.done","item_id":"msg_1","output_index":1,"content_index":0,"text":"42"}`,
		`{"type":"response.content_part.done","item_id":"msg_1","output_index":1,"content_index":0}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"42"}]}}`,
		`{"type":"response.completed","response":{"id":"c3","object":"response","status":"completed","model":"o3","output":[{"id":"rs_0","type":"reasoning","status":"completed","content":[{"type":"reasoning_text","text":"Think"}],"summary":[]},{"id":"msg_1","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"42"}]}],"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8,"output_tokens_details":{"reasoning_tokens":2}}}}`,
	}

	testChatCompletionToResponses_convertStreamResponse(t, chatChunks, expectedResponsesChunks)
}
