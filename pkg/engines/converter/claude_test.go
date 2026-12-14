package converter

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/infinigence/octollm/pkg/internal/testhelper"
	"github.com/infinigence/octollm/pkg/octollm"
	"github.com/infinigence/octollm/pkg/types/anthropic"
	"github.com/infinigence/octollm/pkg/types/openai"
)

// mockEngine is a simple mock that verifies the request and returns a fixed response
type mockEngine struct {
	t *testing.T

	// Expectations
	expectedRequestCheck func(t *testing.T, req *octollm.Request)

	// Response to return
	responseToReturn *octollm.Response
	errorToReturn    error
}

func newMockEngine(t *testing.T) *mockEngine {
	return &mockEngine{
		t: t,
	}
}

func (m *mockEngine) Process(req *octollm.Request) (*octollm.Response, error) {
	if m.expectedRequestCheck != nil {
		m.expectedRequestCheck(m.t, req)
	}
	if m.errorToReturn != nil {
		return nil, m.errorToReturn
	}
	return m.responseToReturn, nil
}

func testChatCompletionsToClaudeMessages_NonStream(t *testing.T, claudeReqJSON, expectedOpenaiReqJSON, openaiRespJSON, expectedClaudeRespJSON string) {
	ctx := context.Background()

	// Create request
	httpReq, err := http.NewRequestWithContext(ctx, "POST", "http://localhost/v1/messages", nil)
	require.NoError(t, err)

	req := octollm.NewRequest(httpReq, octollm.APIFormatClaudeMessages)
	req.Body = octollm.NewBodyFromBytes(
		[]byte(claudeReqJSON),
		&octollm.JSONParser[anthropic.ClaudeMessagesRequest]{},
	)

	// Create mock engine with verification
	mockEng := newMockEngine(t)
	mockEng.expectedRequestCheck = func(t *testing.T, req *octollm.Request) {
		// Verify format was changed
		assert.Equal(t, octollm.APIFormatChatCompletions, req.Format)

		// Parse the converted request
		bytes, err := req.Body.Bytes()
		require.NoError(t, err)

		assert.JSONEq(t, expectedOpenaiReqJSON, string(bytes))
	}

	mockEng.responseToReturn = &octollm.Response{
		StatusCode: 200,
		Header:     http.Header{},
		Body: octollm.NewBodyFromBytes(
			[]byte(openaiRespJSON),
			&octollm.JSONParser[openai.ChatCompletionResponse]{},
		),
	}

	// Create converter and process
	converter := NewChatCompletionToClaudeMessages(mockEng)
	resp, err := converter.Process(req)

	// Verify no error
	require.NoError(t, err)
	require.NotNil(t, resp)

	// Verify response was converted back to Claude format
	respBytes, err := resp.Body.Bytes()
	require.NoError(t, err)

	assert.JSONEq(t, expectedClaudeRespJSON, string(respBytes))
}

func TestChatCompletionsToClaudeMessages_NonStream_SimpleText(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [
			{
				"role": "user",
				"content": "Hello, how are you?"
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [
			{
				"role": "user",
				"content": [
					{
						"type": "text",
						"text": "Hello, how are you?"
					}
				]
			}
		]
	}`

	openaiRespJSON := `{
		"id": "chatcmpl-123",
		"object": "chat.completion",
		"created": 1677652288,
		"model": "gpt-4",
		"choices": [{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": "I'm doing well, thank you!"
			},
			"finish_reason": "stop"
		}],
		"usage": {
			"prompt_tokens": 10,
			"completion_tokens": 8,
			"total_tokens": 18
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4",
		"content": [
			{
				"type": "text",
				"text": "I'm doing well, thank you!"
			}
		],
		"stop_reason": "end_turn",
		"usage": {
			"input_tokens": 10,
			"output_tokens": 8
		}
	}`

	testChatCompletionsToClaudeMessages_NonStream(t, claudeReqJSON, expectedOpenaiReqJSON, openaiRespJSON, expectedClaudeRespJSON)
}

func testChatCompletionsToClaudeMessages_convertRequestBody(t *testing.T, claudeReqJSON, expectedOpenaiReqJSON string) {
	ctx := context.Background()
	converter := NewChatCompletionToClaudeMessages(nil)

	srcBody := octollm.NewBodyFromBytes(
		[]byte(claudeReqJSON),
		&octollm.JSONParser[anthropic.ClaudeMessagesRequest]{},
	)

	dstBody, err := converter.convertRequestBody(ctx, srcBody)
	require.NoError(t, err)

	// Parse the converted request
	bytes, err := dstBody.Bytes()
	require.NoError(t, err)

	if !assert.JSONEq(t, expectedOpenaiReqJSON, string(bytes)) {
		t.Logf("Got: %s", string(bytes))
	}
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_SimpleTextWithMeta(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"stream": true,
		"temperature": 0.5,
		"top_p": 0.9,
		"messages": [
			{
				"role": "user",
				"content": "Hello, how are you?"
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"stream": true,
		"temperature": 0.5,
		"top_p": 0.9,
		"messages": [
			{
				"role": "user",
				"content": [
					{
						"type": "text",
						"text": "Hello, how are you?"
					}
				]
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_ThinkingAndEffort(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"stream": true,
		"temperature": 0.5,
		"top_p": 0.9,
		"thinking": {
			"type": "adaptive"
		},
		"output_config": {
			"effort": "high"
		},
		"messages": [
			{
				"role": "user",
				"content": "Hello, how are you?"
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"stream": true,
		"temperature": 0.5,
		"top_p": 0.9,
		"thinking": {
			"type": "adaptive"
		},
		"reasoning_effort": "high",
		"messages": [
			{
				"role": "user",
				"content": [
					{
						"type": "text",
						"text": "Hello, how are you?"
					}
				]
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_OutputFormat(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"output_config": {
			"format": {
				"type": "json_schema",
				"schema": {
					"type": "object",
					"properties": {"city": {"type": "string"}},
					"required": ["city"],
					"additionalProperties": false
				}
			}
		},
		"messages": [{"role": "user", "content": "I live in Tokyo. Extract my city."}]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"response_format": {
			"type": "json_schema",
			"json_schema": {
				"name": "output",
				"schema": {
					"type": "object",
					"properties": {"city": {"type": "string"}},
					"required": ["city"],
					"additionalProperties": false
				}
			}
		},
		"messages": [{"role": "user", "content": [{"type": "text", "text": "I live in Tokyo. Extract my city."}]}]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_MultipleSystem(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"system": [
			{
				"type": "text",
				"text": "You are a helpful assistant."
			},
			{
				"type": "text",
				"text": "Be concise."
			}
		],
		"messages": [
			{
				"role": "user",
				"content": "Hello, how are you?"
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [
			{
				"role": "system",
				"content": "You are a helpful assistant."
			},
			{
				"role": "system",
				"content": "Be concise."
			},
			{
				"role": "user",
				"content": [{ "type": "text", "text": "Hello, how are you?" }]
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_IgnoreAnthropicBillingHeader(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"system": [
			{
				"type": "text",
				"text": "x-anthropic-billing-header: cc_version=2.1.117.e85; cc_entrypoint=cli; cch=00000;"
			},
			{
				"type": "text",
				"text": "You are Claude Code, Anthropic's official CLI for Claude."
			}
		],
		"messages": [
			{
				"role": "user",
				"content": "Hello, how are you?"
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [
			{
				"role": "system",
				"content": "You are Claude Code, Anthropic's official CLI for Claude."
			},
			{
				"role": "user",
				"content": [{ "type": "text", "text": "Hello, how are you?" }]
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_MultipleText(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"system": [
			{
				"type": "text",
				"text": "You are a helpful assistant."
			}
		],
		"messages": [
			{
				"role": "user",
				"content": "Hello, how are you?"
			},
			{
				"role": "assistant",
				"content": "I'm doing well, thank you!"
			},
			{
				"role": "user",
				"content": [
					{
						"type": "text",
						"text": "What's in the image?"
					},
					{
						"type": "image",
						"source": {
							"type": "base64",
							"media_type": "image/png",
							"data": "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+P+/HgAFhAJ/wlseKgAAAABJRU5ErkJggg=="
						}
					},
					{
						"type": "image",
						"source": {
							"type": "url",
							"url": "https://example.com/image.png"
						}
					}
				]
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [
			{
				"role": "system",
				"content": "You are a helpful assistant."
			},
			{
				"role": "user",
				"content": [
					{
						"type": "text",
						"text": "Hello, how are you?"
					}
				]
			},
			{
				"role": "assistant",
				"content": [
					{
						"type": "text",
						"text": "I'm doing well, thank you!"
					}
				]
			},
			{
				"role": "user",
				"content": [
					{
						"type": "text",
						"text": "What's in the image?"
					},
					{
						"type": "image_url",
						"image_url": {
							"url": "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+P+/HgAFhAJ/wlseKgAAAABJRU5ErkJggg=="
						}
					},
					{
						"type": "image_url",
						"image_url": {
							"url": "https://example.com/image.png"
						}
					}
				]
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_ToolCall(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [
			{
				"role": "user",
				"content": "Hello, how are you?"
			}
		],
		"tools": [
			{
    			"name": "get_stock_price",
    			"description": "Get the current stock price for a given ticker symbol.",
    			"input_schema": {
      				"type": "object",
      				"properties": {
        				"ticker": {
          					"type": "string",
          					"description": "The stock ticker symbol, e.g. AAPL for Apple Inc."
        				}
      				},
      				"required": ["ticker"]
    			}
  			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [
			{
				"role": "user",
				"content": [
					{
						"type": "text",
						"text": "Hello, how are you?"
					}
				]
			}
		],
		"tools": [
			{
				"type": "function",
				"function": {
					"name": "get_stock_price",
					"description": "Get the current stock price for a given ticker symbol.",
					"parameters": {
						"type": "object",
						"properties": {
							"ticker": {
								"type": "string",
								"description": "The stock ticker symbol, e.g. AAPL for Apple Inc."
							}
						},
						"required": ["ticker"]
					}
				}
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequest_WithToolChoice(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [
			{
				"role": "user",
				"content": "Hello, how are you?"
			}
		],
		"tools": [
			{
    			"name": "get_stock_price",
    			"description": "Get the current stock price for a given ticker symbol.",
    			"input_schema": {
      				"type": "object",
      				"properties": {
        				"ticker": {
          					"type": "string",
          					"description": "The stock ticker symbol, e.g. AAPL for Apple Inc."
        				}
      				},
      				"required": ["ticker"]
    			}
  			}
		],
		"tool_choice": {
			"type": "tool",
			"name": "get_stock_price"
		}
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [
			{
				"role": "user",
				"content": [
					{
						"type": "text",
						"text": "Hello, how are you?"
					}
				]
			}
		],
		"tools": [
			{
				"type": "function",
				"function": {
					"name": "get_stock_price",
					"description": "Get the current stock price for a given ticker symbol.",
					"parameters": {
						"type": "object",
						"properties": {
							"ticker": {
								"type": "string",
								"description": "The stock ticker symbol, e.g. AAPL for Apple Inc."
							}
						},
						"required": ["ticker"]
					}
				}
			}
		],
		"tool_choice":{"type": "function", "function": {"name": "get_stock_price"}}
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_MultipleToolCall(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [
			{
				"role": "user",
				"content": "Hello, how are you?"
			}
		],
		"tools": [
			{
    			"name": "get_stock_price",
    			"description": "Get the current stock price for a given ticker symbol.",
    			"input_schema": {
      				"type": "object",
      				"properties": {
        				"ticker": {
          					"type": "string",
          					"description": "The stock ticker symbol, e.g. AAPL for Apple Inc."
        				}
      				},
      				"required": ["ticker"]
    			}
  			},
			{
    			"name": "get_weather",
    			"description": "Get the current weather in a given location",
    			"input_schema": {
      				"type": "object",
      				"properties": {
        				"location": {
          					"type": "string",
          					"description": "The city and state, e.g. San Francisco, CA"
        				}
      				},
      				"required": ["location"]
    			}
  			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [
			{
				"role": "user",
				"content": [
					{
						"type": "text",
						"text": "Hello, how are you?"
					}
				]
			}
		],
		"tools": [
			{
				"type": "function",
				"function": {
					"name": "get_stock_price",
					"description": "Get the current stock price for a given ticker symbol.",
					"parameters": {
						"type": "object",
						"properties": {
							"ticker": {
								"type": "string",
								"description": "The stock ticker symbol, e.g. AAPL for Apple Inc."
							}
						},
						"required": ["ticker"]
					}
				}
			},
			{
				"type": "function",
				"function": {
					"name": "get_weather",
					"description": "Get the current weather in a given location",
					"parameters": {
						"type": "object",
						"properties": {
							"location": {
								"type": "string",
								"description": "The city and state, e.g. San Francisco, CA"
							}
						},
						"required": ["location"]
					}
				}
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}
func TestChatCompletionsToClaudeMessages_convertRequestBody_ToolResult(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"tools": [
			{
				"name": "get_weather",
				"description": "Get the current weather in a given location",
				"input_schema": {
					"type": "object",
					"properties": {
						"location": {
							"type": "string",
							"description": "The city and state, e.g. San Francisco, CA"
						},
						"unit": {
							"type": "string",
							"enum": ["celsius", "fahrenheit"],
							"description": "The unit of temperature, either \"celsius\" or \"fahrenheit\""
						}
					},
					"required": ["location"]
				}
			}
		],
		"messages": [
			{
				"role": "user",
				"content": "What is the weather like in San Francisco?"
			},
			{
				"role": "assistant",
				"content": [
					{
						"type": "text",
						"text": "I'll check the current weather in San Francisco for you."
					},
					{
						"type": "tool_use",
						"id": "toolu_01A09q90qw90lq917835lq9",
						"name": "get_weather",
						"input": {"location": "San Francisco, CA", "unit": "celsius"}
					}
				]
			},
			{
				"role": "user",
				"content": [
					{
						"type": "tool_result",
						"tool_use_id": "toolu_01A09q90qw90lq917835lq9",
						"content": "15 degrees"
					}
				]
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [
			{
				"role": "user",
				"content": [
					{
						"type": "text",
						"text": "What is the weather like in San Francisco?"
					}
				]
			},
			{
				"role": "assistant",
				"content": [
					{
						"type": "text",
						"text": "I'll check the current weather in San Francisco for you."
					}
				],
				"tool_calls": [
					{
						"id": "toolu_01A09q90qw90lq917835lq9",
						"index": 0,
						"type": "function",
						"function": {
							"name": "get_weather",
							"arguments": "{\"location\":\"San Francisco, CA\",\"unit\":\"celsius\"}"
						}
					}
				]
			},
			{
				"role": "tool",
				"content": "15 degrees",
				"tool_call_id": "toolu_01A09q90qw90lq917835lq9"
			}
		],
		"tools": [
			{
				"type": "function",
				"function": {
					"name": "get_weather",
					"description": "Get the current weather in a given location",
					"parameters": {
						"type": "object",
						"properties": {
							"location": {
								"type": "string",
								"description": "The city and state, e.g. San Francisco, CA"
							},
							"unit": {
								"type": "string",
								"enum": ["celsius", "fahrenheit"],
								"description": "The unit of temperature, either \"celsius\" or \"fahrenheit\""
							}
						},
						"required": ["location"]
					}
				}
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t *testing.T, openaiRespJSON, expectedClaudeRespJSON string) {
	ctx := context.Background()
	converter := NewChatCompletionToClaudeMessages(nil)

	srcBody := octollm.NewBodyFromBytes(
		[]byte(openaiRespJSON),
		&octollm.JSONParser[openai.ChatCompletionResponse]{},
	)

	dstBody, err := converter.convertNonStreamResponseBody(ctx, srcBody)
	require.NoError(t, err)

	// Parse the converted request
	bytes, err := dstBody.Bytes()
	require.NoError(t, err)

	if !assert.JSONEq(t, expectedClaudeRespJSON, string(bytes)) {
		t.Logf("Got: %s", string(bytes))
	}
}

func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_SimpleTextFinishLength(t *testing.T) {

	openaiRespJSON := `{
		"id": "chatcmpl-123",
		"object": "chat.completion",
		"created": 1677652288,
		"model": "gpt-4",
		"choices": [{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": "I'm doing well, thank you!"
			},
			"finish_reason": "length"
		}],
		"usage": {
			"prompt_tokens": 10,
			"completion_tokens": 8,
			"total_tokens": 18
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4",
		"content": [
			{
				"type": "text",
				"text": "I'm doing well, thank you!"
			}
		],
		"stop_reason": "max_tokens",
		"usage": {
			"input_tokens": 10,
			"output_tokens": 8
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_WithCachedTokens(t *testing.T) {

	openaiRespJSON := `{
		"id": "chatcmpl-123",
		"object": "chat.completion",
		"created": 1677652288,
		"model": "gpt-4",
		"choices": [{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": "I'm doing well, thank you!"
			},
			"finish_reason": "length"
		}],
		"usage": {
			"prompt_tokens": 10,
			"completion_tokens": 8,
			"total_tokens": 18,
			"prompt_tokens_details": {
				"cached_tokens": 2
			}
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4",
		"content": [
			{
				"type": "text",
				"text": "I'm doing well, thank you!"
			}
		],
		"stop_reason": "max_tokens",
		"usage": {
			"input_tokens": 8,
			"output_tokens": 8,
			"cache_read_input_tokens": 2
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_ToolCallWithoutContent(t *testing.T) {
	openaiRespJSON := `{
		"id": "chatcmpl-abc123",
		"object": "chat.completion",
		"created": 1699896916,
		"model": "gpt-4o-mini",
		"choices": [
			{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": null,
				"tool_calls": [
					{
						"id": "call_abc123",
						"type": "function",
						"function": {
							"name": "get_current_weather",
							"arguments": "{\n\"location\": \"Boston, MA\"\n}"
						}
					}
				]
			},
			"logprobs": null,
			"finish_reason": "tool_calls"
			}
		],
		"usage": {
			"prompt_tokens": 82,
			"completion_tokens": 17,
			"total_tokens": 99,
			"completion_tokens_details": {
			"reasoning_tokens": 0,
			"accepted_prediction_tokens": 0,
			"rejected_prediction_tokens": 0
			}
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-abc123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4o-mini",
		"content": [
			{
				"type": "tool_use",
				"id": "call_abc123",
				"name": "get_current_weather",
				"input": {"location": "Boston, MA"}
			}
		],
		"stop_reason": "tool_use",
		"usage": {
			"input_tokens": 82,
			"output_tokens": 17
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_ToolCallInvalidArguments(t *testing.T) {
	// Truncated arguments (unbalanced braces), as emitted when a tool call is cut
	// off mid-generation.
	openaiRespJSON := `{
		"id": "chatcmpl-abc123",
		"object": "chat.completion",
		"created": 1699896916,
		"model": "gpt-4o-mini",
		"choices": [
			{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": null,
				"tool_calls": [
					{
						"id": "call_abc123",
						"type": "function",
						"function": {
							"name": "get_current_weather",
							"arguments": "{\"location\": \"Boston, MA\""
						}
					}
				]
			},
			"finish_reason": "tool_calls"
			}
		],
		"usage": {
			"prompt_tokens": 82,
			"completion_tokens": 17,
			"total_tokens": 99
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-abc123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4o-mini",
		"content": [
			{
				"type": "tool_use",
				"id": "call_abc123",
				"name": "get_current_weather",
				"input": {}
			}
		],
		"stop_reason": "tool_use",
		"usage": {
			"input_tokens": 82,
			"output_tokens": 17
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_ToolCallEmptyArguments(t *testing.T) {
	openaiRespJSON := `{
		"id": "chatcmpl-abc123",
		"object": "chat.completion",
		"created": 1699896916,
		"model": "gpt-4o-mini",
		"choices": [
			{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": null,
				"tool_calls": [
					{
						"id": "call_abc123",
						"type": "function",
						"function": {
							"name": "get_current_time",
							"arguments": ""
						}
					}
				]
			},
			"finish_reason": "tool_calls"
			}
		],
		"usage": {
			"prompt_tokens": 82,
			"completion_tokens": 17,
			"total_tokens": 99
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-abc123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4o-mini",
		"content": [
			{
				"type": "tool_use",
				"id": "call_abc123",
				"name": "get_current_time",
				"input": {}
			}
		],
		"stop_reason": "tool_use",
		"usage": {
			"input_tokens": 82,
			"output_tokens": 17
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_ToolCallWithContent(t *testing.T) {
	openaiRespJSON := `{
		"id": "chatcmpl-abc123",
		"object": "chat.completion",
		"created": 1699896916,
		"model": "gpt-4o-mini",
		"choices": [
			{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": "Hello, how are you?",
				"tool_calls": [
					{
						"id": "call_abc123",
						"type": "function",
						"function": {
							"name": "get_current_weather",
							"arguments": "{\n\"location\": \"Boston, MA\"\n}"
						}
					}
				]
			},
			"logprobs": null,
			"finish_reason": "tool_calls"
			}
		],
		"usage": {
			"prompt_tokens": 82,
			"completion_tokens": 17,
			"total_tokens": 99,
			"completion_tokens_details": {
			"reasoning_tokens": 0,
			"accepted_prediction_tokens": 0,
			"rejected_prediction_tokens": 0
			}
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-abc123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4o-mini",
		"content": [
			{
				"type": "text",
				"text": "Hello, how are you?"
			},
			{
				"type": "tool_use",
				"id": "call_abc123",
				"name": "get_current_weather",
				"input": {"location": "Boston, MA"}
			}
		],
		"stop_reason": "tool_use",
		"usage": {
			"input_tokens": 82,
			"output_tokens": 17
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_MultipleToolCallWithContent(t *testing.T) {
	openaiRespJSON := `{
		"id": "chatcmpl-abc123",
		"object": "chat.completion",
		"created": 1699896916,
		"model": "gpt-4o-mini",
		"choices": [
			{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": "Hello, how are you?",
				"tool_calls": [
					{
						"id": "call_abc123",
						"type": "function",
						"function": {
							"name": "get_current_weather",
							"arguments": "{\n\"location\": \"Boston, MA\"\n}"
						}
					},
					{
						"id": "call_abc124",
						"type": "function",
						"function": {
							"name": "get_stock_price",
							"arguments": "{\n\"ticker\": \"AAPL\"\n}"
						}
					}
				]
			},
			"logprobs": null,
			"finish_reason": "tool_calls"
			}
		],
		"usage": {
			"prompt_tokens": 82,
			"completion_tokens": 17,
			"total_tokens": 99,
			"completion_tokens_details": {
			"reasoning_tokens": 0,
			"accepted_prediction_tokens": 0,
			"rejected_prediction_tokens": 0
			}
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-abc123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4o-mini",
		"content": [
			{
				"type": "text",
				"text": "Hello, how are you?"
			},
			{
				"type": "tool_use",
				"id": "call_abc123",
				"name": "get_current_weather",
				"input": {"location": "Boston, MA"}
			},
			{
				"type": "tool_use",
				"id": "call_abc124",
				"name": "get_stock_price",
				"input": {"ticker": "AAPL"}
			}
		],
		"stop_reason": "tool_use",
		"usage": {
			"input_tokens": 82,
			"output_tokens": 17
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
}

func testChatCompletionsToClaudeMessages_convertStreamResponse(t *testing.T, openaiRespJSON, expectedClaudeRespJSON []string) {
	httpReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/", nil)
	req := octollm.NewRequest(httpReq, octollm.APIFormatChatCompletions)
	converter := NewChatCompletionToClaudeMessages(nil)

	inCh := make(chan *octollm.StreamChunk)
	closed := false
	closeFunc := func() { closed = true }

	go func() {
		defer close(inCh)
		for _, chunk := range openaiRespJSON {
			body := octollm.NewBodyFromBytes([]byte(chunk), &octollm.JSONParser[openai.ChatCompletionStreamChunk]{})
			inCh <- &octollm.StreamChunk{Body: body}
		}
	}()
	inStream := octollm.NewStreamChan(inCh, closeFunc)

	dstStream, err := converter.convertStreamResponse(req, inStream)
	require.NoError(t, err)

	i := 0
	for dstChunk := range dstStream.Chan() {
		bodyBytes, err := dstChunk.Body.Bytes()
		require.NoError(t, err)

		// check event type, anthropic msg body always have type field
		typeStr := gjson.GetBytes(bodyBytes, "type").String()
		require.Equal(t, typeStr, dstChunk.Metadata["event"])

		require.JSONEq(t, expectedClaudeRespJSON[i], string(bodyBytes))
		i++
	}
	dstStream.Close()

	require.Equal(t, i, len(expectedClaudeRespJSON))
	require.True(t, closed)
}

func TestChatCompletionsToClaudeMessages_convertStreamResponse_SimpleText(t *testing.T) {
	openaiRespJSON := []string{
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"role":"assistant","content":"","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"I'm","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" Kim","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"i","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":",","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" a","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" large","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" language","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" model","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" trained","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" by","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" Moon","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"shot","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" AI","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":".","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":null},"logprobs":null,"finish_reason":"stop","matched_stop":163586}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[],"usage":{"prompt_tokens":31,"total_tokens":46,"completion_tokens":15,"prompt_tokens_details":null,"reasoning_tokens":0}}`,
		`[DONE]`,
	}

	expectedClaudeRespJSON := []string{
		`{"type":"message_start","message":{"id":"c91dda37dc3c4018ac0fecf81cf0052d","type":"message","role":"assistant","content":[],"model":"Kimi-K2-Instruct","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"I'm"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" Kim"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"i"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":","}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" a"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" large"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" language"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" model"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" trained"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" by"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" Moon"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"shot"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" AI"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"."}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":31,"output_tokens":15}}`,
		`{"type":"message_stop"}`,
	}

	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertStreamResponse_WithCachedTokens(t *testing.T) {
	openaiRespJSON := []string{
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"role":"assistant","content":"","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"I'm","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" Kim","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"i","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":",","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" a","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" large","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" language","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" model","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" trained","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" by","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" Moon","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"shot","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" AI","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":".","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":null},"logprobs":null,"finish_reason":"stop","matched_stop":163586}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[],"usage":{"prompt_tokens":31,"total_tokens":46,"completion_tokens":15,"prompt_tokens_details":{"cached_tokens":2},"reasoning_tokens":0}}`,
		`[DONE]`,
	}

	expectedClaudeRespJSON := []string{
		`{"type":"message_start","message":{"id":"c91dda37dc3c4018ac0fecf81cf0052d","type":"message","role":"assistant","content":[],"model":"Kimi-K2-Instruct","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"I'm"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" Kim"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"i"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":","}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" a"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" large"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" language"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" model"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" trained"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" by"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" Moon"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"shot"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" AI"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"."}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":29,"output_tokens":15,"cache_read_input_tokens":2}}`,
		`{"type":"message_stop"}`,
	}

	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertStreamResponse_SimpleText_Finish1(t *testing.T) {
	openaiRespJSON := []string{
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"role":"assistant","content":"","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"I'm","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" Kim","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"i","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":",","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" a","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" large","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" language","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" model","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" trained","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" by","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" Moon","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"shot","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" AI","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":".","tool_calls":null},"logprobs":null,"finish_reason":"stop","matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[],"usage":{"prompt_tokens":31,"total_tokens":46,"completion_tokens":15,"prompt_tokens_details":null,"reasoning_tokens":0}}`,
		`[DONE]`,
	}

	expectedClaudeRespJSON := []string{
		`{"type":"message_start","message":{"id":"c91dda37dc3c4018ac0fecf81cf0052d","type":"message","role":"assistant","content":[],"model":"Kimi-K2-Instruct","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"I'm"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" Kim"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"i"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":","}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" a"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" large"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" language"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" model"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" trained"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" by"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" Moon"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"shot"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" AI"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"."}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":31,"output_tokens":15}}`,
		`{"type":"message_stop"}`,
	}

	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertStreamResponse_SimpleText_Finish2(t *testing.T) {
	openaiRespJSON := []string{
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"role":"assistant","content":"","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"I'm","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" Kim","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"i","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":",","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" a","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" large","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" language","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" model","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" trained","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" by","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" Moon","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"shot","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" AI","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":".","tool_calls":null},"logprobs":null,"finish_reason":"stop","matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":46,"completion_tokens":15,"prompt_tokens_details":null,"reasoning_tokens":0}}`,
		`[DONE]`,
	}

	expectedClaudeRespJSON := []string{
		`{"type":"message_start","message":{"id":"c91dda37dc3c4018ac0fecf81cf0052d","type":"message","role":"assistant","content":[],"model":"Kimi-K2-Instruct","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"I'm"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" Kim"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"i"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":","}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" a"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" large"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" language"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" model"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" trained"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" by"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" Moon"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"shot"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" AI"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"."}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":31,"output_tokens":15}}`,
		`{"type":"message_stop"}`,
	}

	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertStreamResponse_SimpleText_ContinousUsage(t *testing.T) {
	openaiRespJSON := []string{
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"role":"assistant","content":"","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":0,"total_tokens":0,"completion_tokens":0}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"I'm","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":32,"completion_tokens":1}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" Kim","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":33,"completion_tokens":2}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"i","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":34,"completion_tokens":3}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":",","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":35,"completion_tokens":4}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" a","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":36,"completion_tokens":5}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" large","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":37,"completion_tokens":6}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" language","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":38,"completion_tokens":7}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" model","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":39,"completion_tokens":8}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" trained","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":40,"completion_tokens":9}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" by","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":41,"completion_tokens":10}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" Moon","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":42,"completion_tokens":11}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"shot","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":43,"completion_tokens":12}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":" AI","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":44,"completion_tokens":13}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":".","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}],"usage":{"prompt_tokens":31,"total_tokens":45,"completion_tokens":14}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":null},"logprobs":null,"finish_reason":"stop","matched_stop":163586}],"usage":{"prompt_tokens":31,"total_tokens":46,"completion_tokens":15}}`,
		`{"id":"c91dda37dc3c4018ac0fecf81cf0052d","object":"chat.completion.chunk","created":1765734075,"model":"Kimi-K2-Instruct","choices":[],"usage":{"prompt_tokens":31,"total_tokens":47,"completion_tokens":16,"prompt_tokens_details":null,"reasoning_tokens":0}}`,
		`[DONE]`,
	}

	expectedClaudeRespJSON := []string{
		`{"type":"message_start","message":{"id":"c91dda37dc3c4018ac0fecf81cf0052d","type":"message","role":"assistant","content":[],"model":"Kimi-K2-Instruct","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"I'm"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" Kim"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"i"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":","}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" a"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" large"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" language"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" model"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" trained"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" by"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" Moon"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"shot"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" AI"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"."}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":31,"output_tokens":16}}`,
		`{"type":"message_stop"}`,
	}

	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertStreamResponse_ToolCall(t *testing.T) {
	openaiRespJSON := []string{
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"role":"assistant","content":"","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"我来","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"帮你","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"查","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"一下","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"。","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":"functions.search:0","index":0,"type":"function","function":{"name":"search","arguments":""}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":0,"type":"function","function":{"name":null,"arguments":"{\"queries"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":0,"type":"function","function":{"name":null,"arguments":"\":"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":0,"type":"function","function":{"name":null,"arguments":"1"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":0,"type":"function","function":{"name":null,"arguments":"}"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124076,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":null},"logprobs":null,"finish_reason":"tool_calls","matched_stop":163586}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124076,"model":"Kimi-K2-Instruct","choices":[],"usage":{"prompt_tokens":177,"total_tokens":246,"completion_tokens":69,"prompt_tokens_details":null}}`,
		`[DONE]`,
	}

	expectedClaudeRespJSON := []string{
		`{"type":"message_start","message":{"id":"1480f67c3ad545f580a0742339bb391b","type":"message","role":"assistant","content":[],"model":"Kimi-K2-Instruct","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"我来"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"帮你"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"查"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"一下"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"。"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"functions.search:0","name":"search","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"queries"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\":"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"1"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"}"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"input_tokens":177,"output_tokens":69}}`,
		`{"type":"message_stop"}`,
	}

	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertStreamResponse_MultipleToolCall(t *testing.T) {
	openaiRespJSON := []string{
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"role":"assistant","content":"","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"我来","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"帮你","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"查","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"一下","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"。","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":"functions.search:0","index":0,"type":"function","function":{"name":"search","arguments":""}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":0,"type":"function","function":{"name":null,"arguments":"{\"queries"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":0,"type":"function","function":{"name":null,"arguments":"\":"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":0,"type":"function","function":{"name":null,"arguments":"1"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":0,"type":"function","function":{"name":null,"arguments":"}"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":"functions.fetch:1","index":1,"type":"function","function":{"name":"fetch","arguments":""}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":1,"type":"function","function":{"name":null,"arguments":"{\"queries"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":1,"type":"function","function":{"name":null,"arguments":"\":"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":1,"type":"function","function":{"name":null,"arguments":"2"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":1,"type":"function","function":{"name":null,"arguments":"}"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124076,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":null},"logprobs":null,"finish_reason":"tool_calls","matched_stop":163586}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124076,"model":"Kimi-K2-Instruct","choices":[],"usage":{"prompt_tokens":177,"total_tokens":246,"completion_tokens":69,"prompt_tokens_details":null}}`,
		`[DONE]`,
	}

	expectedClaudeRespJSON := []string{
		`{"type":"message_start","message":{"id":"1480f67c3ad545f580a0742339bb391b","type":"message","role":"assistant","content":[],"model":"Kimi-K2-Instruct","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"我来"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"帮你"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"查"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"一下"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"。"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"functions.search:0","name":"search","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"queries"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\":"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"1"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"}"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"functions.fetch:1","name":"fetch","input":{}}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"queries"}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\":"}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"2"}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"}"}}`,
		`{"type":"content_block_stop","index":2}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"input_tokens":177,"output_tokens":69}}`,
		`{"type":"message_stop"}`,
	}

	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertStreamResponse_MultipleToolCall_Sandwich(t *testing.T) {
	openaiRespJSON := []string{
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"role":"assistant","content":"","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":"functions.search:0","index":0,"type":"function","function":{"name":"search","arguments":""}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":0,"type":"function","function":{"name":null,"arguments":"{\"queries"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":0,"type":"function","function":{"name":null,"arguments":"\":"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":0,"type":"function","function":{"name":null,"arguments":"1"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":0,"type":"function","function":{"name":null,"arguments":"}"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"我来","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"帮你","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"查","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"一下","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"。","tool_calls":null},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":"functions.fetch:1","index":1,"type":"function","function":{"name":"fetch","arguments":""}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":1,"type":"function","function":{"name":null,"arguments":"{\"queries"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":1,"type":"function","function":{"name":null,"arguments":"\":"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124074,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":1,"type":"function","function":{"name":null,"arguments":"2"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124075,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":[{"id":null,"index":1,"type":"function","function":{"name":null,"arguments":"}"}}]},"logprobs":null,"finish_reason":null,"matched_stop":null}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124076,"model":"Kimi-K2-Instruct","choices":[{"index":0,"delta":{"content":"","tool_calls":null},"logprobs":null,"finish_reason":"tool_calls","matched_stop":163586}]}`,
		`{"id":"1480f67c3ad545f580a0742339bb391b","object":"chat.completion.chunk","created":1756124076,"model":"Kimi-K2-Instruct","choices":[],"usage":{"prompt_tokens":177,"total_tokens":246,"completion_tokens":69,"prompt_tokens_details":null}}`,
		`[DONE]`,
	}

	expectedClaudeRespJSON := []string{
		`{"type":"message_start","message":{"id":"1480f67c3ad545f580a0742339bb391b","type":"message","role":"assistant","content":[],"model":"Kimi-K2-Instruct","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"functions.search:0","name":"search","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"queries"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"\":"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"1"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"}"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"我来"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"帮你"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"查"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"一下"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"。"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"content_block_start","index":2,"content_block":{"type":"tool_use","id":"functions.fetch:1","name":"fetch","input":{}}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"{\"queries"}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"\":"}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"2"}}`,
		`{"type":"content_block_delta","index":2,"delta":{"type":"input_json_delta","partial_json":"}"}}`,
		`{"type":"content_block_stop","index":2}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"input_tokens":177,"output_tokens":69}}`,
		`{"type":"message_stop"}`,
	}

	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_convertNonStreamResponse_WithReasoning(t *testing.T) {
	openaiResp := `{
		"choices": [
			{
				"finish_reason": "stop",
				"index": 0,
				"message": {
					"content": "\n您好！我是智谱AI训练的GLM大语言模型，旨在通过自然语言处理技术为用户提供信息和帮助。",
					"reasoning_content": "\n收到用户的问候“你好，你是谁”，这是一个典型的身份确认问题。需要以专业且友好的方式回应，同时清晰传达自己的核心定位。",
					"role": "assistant"
				}
			}
		],
		"created": 1770631146,
		"id": "2026020917585695a7e8be40254c7c",
		"model": "glm-4.6",
		"object": "chat.completion",
		"request_id": "2026020917585695a7e8be40254c7c",
		"usage": {
			"completion_tokens": 329,
			"completion_tokens_details": {
				"reasoning_tokens": 253
			},
			"prompt_tokens": 9,
			"prompt_tokens_details": {
				"cached_tokens": 4
			},
			"total_tokens": 338
		}
	}`
	exceptClaudeResp := `{
		"id": "2026020917585695a7e8be40254c7c",
		"type": "message",
		"role": "assistant",
		"model": "glm-4.6",
		"content": [
			{
				"type": "thinking",
				"signature": "",
				"thinking": "\n收到用户的问候“你好，你是谁”，这是一个典型的身份确认问题。需要以专业且友好的方式回应，同时清晰传达自己的核心定位。"
			},
			{
				"type": "text",
				"text": "\n您好！我是智谱AI训练的GLM大语言模型，旨在通过自然语言处理技术为用户提供信息和帮助。"
			}
		],
		"stop_reason": "end_turn",
		"usage": {
			"input_tokens": 5,
			"output_tokens": 329,
			"cache_read_input_tokens": 4
		}
	}`
	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiResp, exceptClaudeResp)
}

func TestChatCompletionsToClaudeMessages_convertStreamResponse_WithReasoning(t *testing.T) {
	openaiResp := []string{
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"\n"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"1"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"."}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":" "}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":" **"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"分析"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"用户的"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"查询"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"："}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","content":"\n"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","content":"你好"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","content":"！\n\n"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","content":"我是一个"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","content":"大型"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","content":"语言"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"delta":{"role":"assistant","content":"模型"}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"object":"chat.completion.chunk","model":"glm-4.6","choices":[{"index":0,"finish_reason":"stop","delta":{"role":"assistant","content":""}}]}`,
		`{"id":"2026021010253871cb1b6ec9e54d6b","created":1770690338,"model":"glm-4.6","choices":[],"usage":{"completion_tokens":1024,"prompt_tokens":9,"total_tokens":1033,"prompt_tokens_details":{"cached_tokens":7}},"object":"chat.completion.chunk"}`,
		`[DONE]`,
	}

	exceptClaudeResp := []string{
		`{"type": "message_start", "message": {"id": "2026021010253871cb1b6ec9e54d6b", "type": "message", "role": "assistant", "model": "glm-4.6", "content": [], "usage": {"input_tokens": 0, "output_tokens": 0}}}`,
		`{"type": "content_block_start", "index": 0, "content_block": {"type": "thinking", "thinking": "", "signature": ""}}`,
		`{"type": "content_block_delta", "index": 0, "delta": {"type": "thinking_delta", "thinking": "\n"}}`,
		`{"type": "content_block_delta", "index": 0, "delta": {"type": "thinking_delta", "thinking": "1"}}`,
		`{"type": "content_block_delta", "index": 0, "delta": {"type": "thinking_delta", "thinking": "."}}`,
		`{"type": "content_block_delta", "index": 0, "delta": {"type": "thinking_delta", "thinking": " "}}`,
		`{"type": "content_block_delta", "index": 0, "delta": {"type": "thinking_delta", "thinking": " **"}}`,
		`{"type": "content_block_delta", "index": 0, "delta": {"type": "thinking_delta", "thinking": "分析"}}`,
		`{"type": "content_block_delta", "index": 0, "delta": {"type": "thinking_delta", "thinking": "用户的"}}`,
		`{"type": "content_block_delta", "index": 0, "delta": {"type": "thinking_delta", "thinking": "查询"}}`,
		`{"type": "content_block_delta", "index": 0, "delta": {"type": "thinking_delta", "thinking": "："}}`,
		`{"type": "content_block_stop", "index": 0}`,
		`{"type": "content_block_start", "index": 1, "content_block": {"type": "text", "text": ""}}`,
		`{"type": "content_block_delta", "index": 1, "delta": {"type": "text_delta", "text": "\n"}}`,
		`{"type": "content_block_delta", "index": 1, "delta": {"type": "text_delta", "text": "你好"}}`,
		`{"type": "content_block_delta", "index": 1, "delta": {"type": "text_delta", "text": "！\n\n"}}`,
		`{"type": "content_block_delta", "index": 1, "delta": {"type": "text_delta", "text": "我是一个"}}`,
		`{"type": "content_block_delta", "index": 1, "delta": {"type": "text_delta", "text": "大型"}}`,
		`{"type": "content_block_delta", "index": 1, "delta": {"type": "text_delta", "text": "语言"}}`,
		`{"type": "content_block_delta", "index": 1, "delta": {"type": "text_delta", "text": "模型"}}`,
		`{"type": "content_block_stop", "index": 1}`,
		`{"type": "message_delta", "delta": {"stop_reason": "end_turn"}, "usage": {"input_tokens": 2, "output_tokens": 1024, "cache_read_input_tokens": 7}}`,
		`{"type": "message_stop"}`,
	}
	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiResp, exceptClaudeResp)
}

// Reproduces the qwen3.8-max case: reasoning (thinking) is immediately followed by a
// tool call with no text block in between. The tool_use arguments must land in a new
// tool_use block, not be appended to the still-open thinking block. Uses a real captured
// upstream stream (note: tool-call chunks still carry empty reasoning_content/content,
// and there is no trailing usage chunk).
func TestChatCompletionsToClaudeMessages_convertStreamResponse_ThinkingThenToolCall(t *testing.T) {
	openaiRespJSON := []string{
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","created":1785757599,"object":"chat.completion.chunk","choices":[{"logprobs":null,"index":0,"delta":{"content":"","role":"assistant","reasoning_content":""},"finish_reason":null}]}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{"content":"","reasoning_content":"The"},"index":0,"finish_reason":null,"logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{"content":"","reasoning_content":" user is"},"index":0,"finish_reason":null,"logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{"content":"","reasoning_content":" asking me to call"},"index":0,"finish_reason":null,"logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{"content":"","reasoning_content":" the read tool with"},"index":0,"finish_reason":null,"logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{"content":"","reasoning_content":" the path README.md"},"index":0,"finish_reason":null,"logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{"content":"","reasoning_content":"."},"index":0,"finish_reason":null,"logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_c289210436e94c8da502c0e0","type":"function","function":{"name":"read","arguments":""}}],"content":"","reasoning_content":""},"index":0,"finish_reason":null,"logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{"tool_calls":[{"index":0,"id":"","type":"function","function":{"arguments":"{\"path\": "}}],"content":"","reasoning_content":""},"index":0,"finish_reason":null,"logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{"tool_calls":[{"index":0,"id":"","type":"function","function":{"arguments":"\"README.md"}}],"content":"","reasoning_content":""},"index":0,"finish_reason":null,"logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{"tool_calls":[{"index":0,"id":"","type":"function","function":{"arguments":"\""}}],"content":"","reasoning_content":""},"index":0,"finish_reason":null,"logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{"tool_calls":[{"index":0,"id":"","type":"function","function":{"arguments":"}"}}],"content":"","reasoning_content":""},"index":0,"finish_reason":null,"logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{"tool_calls":[{"function":{"arguments":""},"index":0,"id":"","type":"function"}],"content":""},"index":0,"finish_reason":null,"logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`{"model":"qwen3.8-max-preview","id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","choices":[{"delta":{},"index":0,"finish_reason":"tool_calls","logprobs":null}],"created":1785757599,"object":"chat.completion.chunk"}`,
		`[DONE]`,
	}

	expectedClaudeRespJSON := []string{
		`{"type":"message_start","message":{"id":"chatcmpl-67225e04-4d88-93ec-be85-a6d4c091cfaf","type":"message","role":"assistant","content":[],"model":"qwen3.8-max-preview","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"The"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":" user is"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":" asking me to call"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":" the read tool with"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":" the path README.md"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"."}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_c289210436e94c8da502c0e0","name":"read","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\": "}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"README.md"}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"}"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
		`{"type":"message_stop"}`,
	}

	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiRespJSON, expectedClaudeRespJSON)
}

func TestChatCompletionsToClaudeMessages_Close_Once_NonStream(t *testing.T) {
	httpReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/", nil)
	req := octollm.NewRequest(httpReq, octollm.APIFormatClaudeMessages)
	req.Body = octollm.NewBodyFromBytes(
		[]byte(`{"model":"claude-3-5-haiku","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`),
		&octollm.JSONParser[anthropic.ClaudeMessagesRequest]{},
	)

	openaiRespJSON := `{"id":"x","object":"chat.completion","created":1,"model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`

	mockEng := newMockEngine(t)
	mockEng.responseToReturn = &octollm.Response{
		StatusCode: 200,
		Header:     http.Header{},
		Body: octollm.NewBodyFromBytes(
			[]byte(openaiRespJSON),
			&octollm.JSONParser[openai.ChatCompletionResponse]{},
		),
	}

	next := testhelper.NewCloseCountingEngine(t, mockEng)
	converter := NewChatCompletionToClaudeMessages(next)

	resp, err := converter.Process(req)
	require.NoError(t, err)
	require.NotNil(t, resp.Body)

	_, err = resp.Body.Bytes()
	require.NoError(t, err)
	resp.Body.Close()
}

// errReader is an io.ReadCloser that fails on the first Read call.
type errReader struct {
	closed bool
}

func (r *errReader) Read(p []byte) (int, error) { return 0, fmt.Errorf("mock read error") }
func (r *errReader) Close() error               { r.closed = true; return nil }

var _ io.ReadCloser = (*errReader)(nil)

func TestChatCompletionsToClaudeMessages_Close_Once_NonStream_ReadError(t *testing.T) {
	httpReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/", nil)
	req := octollm.NewRequest(httpReq, octollm.APIFormatClaudeMessages)
	req.Body = octollm.NewBodyFromBytes(
		[]byte(`{"model":"claude-3-5-haiku","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`),
		&octollm.JSONParser[anthropic.ClaudeMessagesRequest]{},
	)

	mockEng := newMockEngine(t)
	mockEng.responseToReturn = &octollm.Response{
		StatusCode: 200,
		Header:     http.Header{},
		Body: octollm.NewBodyFromReader(
			&errReader{},
			&octollm.JSONParser[openai.ChatCompletionResponse]{},
		),
	}

	next := testhelper.NewCloseCountingEngine(t, mockEng)
	converter := NewChatCompletionToClaudeMessages(next)

	resp, err := converter.Process(req)
	require.Error(t, err)
	require.Nil(t, resp)
}

func TestChatCompletionsToClaudeMessages_Close_Once_Stream(t *testing.T) {
	httpReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/", nil)
	req := octollm.NewRequest(httpReq, octollm.APIFormatClaudeMessages)
	req.Body = octollm.NewBodyFromBytes(
		[]byte(`{"model":"claude-3-5-haiku","max_tokens":16,"messages":[{"role":"user","content":"hi"}],"stream":true}`),
		&octollm.JSONParser[anthropic.ClaudeMessagesRequest]{},
	)

	openaiChunks := []string{
		`{"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"},"finish_reason":null}]}`,
		`{"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":""},"finish_reason":"stop"}]}`,
		`[DONE]`,
	}

	inCh := make(chan *octollm.StreamChunk)
	go func() {
		defer close(inCh)
		for _, c := range openaiChunks {
			body := octollm.NewBodyFromBytes([]byte(c), &octollm.JSONParser[openai.ChatCompletionStreamChunk]{})
			inCh <- &octollm.StreamChunk{Body: body}
		}
	}()
	inStream := octollm.NewStreamChan(inCh, func() {})

	mockEng := newMockEngine(t)
	mockEng.responseToReturn = &octollm.Response{
		StatusCode: 200,
		Header:     http.Header{},
		Stream:     inStream,
	}

	next := testhelper.NewCloseCountingEngine(t, mockEng)
	converter := NewChatCompletionToClaudeMessages(next)

	resp, err := converter.Process(req)
	require.NoError(t, err)
	require.NotNil(t, resp.Stream)

	for range resp.Stream.Chan() {
	}
	resp.Stream.Close()
}

// A historical assistant message that carries an explicit empty content (the
// Claude-format equivalent of content: "") together with a tool use must keep
// text:"" in the converted OpenAI message. Currently the empty text is dropped
// (MessageContentItem.Text is omitempty), so the converted assistant message lacks
// the text field and the engine rejects it with 400 param_error.
func TestChatCompletionsToClaudeMessages_convertRequestBody_ExplicitEmptyContent(t *testing.T) {
	claudeReqJSON := `{
		"model": "glm-5.2",
		"stream": true,
		"tool_choice": {"type": "auto"},
		"tools": [
			{
				"name": "get_weather",
				"description": "获取指定城市的当前天气信息",
				"input_schema": {
					"type": "object",
					"properties": {
						"city": {"type": "string"}
					},
					"required": ["city"]
				}
			}
		],
		"messages": [
			{
				"role": "user",
				"content": "北京今天天气怎么样？"
			},
			{
				"role": "assistant",
				"content": [
					{"type": "text", "text": ""},
					{
						"type": "tool_use",
						"id": "toolu_d136fa1e9dac43c49bbf0559",
						"name": "get_weather",
						"input": {"city": "北京"}
					}
				]
			},
			{
				"role": "user",
				"content": [
					{
						"type": "tool_result",
						"tool_use_id": "toolu_d136fa1e9dac43c49bbf0559",
						"content": "{\"temp\": 22, \"condition\": \"晴\"}"
					}
				]
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "glm-5.2",
		"stream": true,
		"tool_choice": "auto",
		"tools": [
			{
				"type": "function",
				"function": {
					"name": "get_weather",
					"description": "获取指定城市的当前天气信息",
					"parameters": {
						"type": "object",
						"properties": {
							"city": {"type": "string"}
						},
						"required": ["city"]
					}
				}
			}
		],
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "北京今天天气怎么样？"}
				]
			},
			{
				"role": "assistant",
				"content": [
					{"type": "text", "text": ""}
				],
				"tool_calls": [
					{
						"id": "toolu_d136fa1e9dac43c49bbf0559",
						"index": 0,
						"type": "function",
						"function": {
							"name": "get_weather",
							"arguments": "{\"city\":\"北京\"}"
						}
					}
				]
			},
			{
				"role": "tool",
				"content": "{\"temp\": 22, \"condition\": \"晴\"}",
				"tool_call_id": "toolu_d136fa1e9dac43c49bbf0559"
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

// cache_read_input_tokens must be retained even when cached_tokens is 0. Currently
// the field is only emitted when cached_tokens > 0, so a response with an explicit
// cached_tokens: 0 loses usage.cache_read_input_tokens entirely.
func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_ZeroCachedTokens(t *testing.T) {

	openaiRespJSON := `{
		"id": "chatcmpl-123",
		"object": "chat.completion",
		"created": 1677652288,
		"model": "gpt-4",
		"choices": [{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": "I'm doing well, thank you!"
			},
			"finish_reason": "stop"
		}],
		"usage": {
			"prompt_tokens": 10,
			"completion_tokens": 8,
			"total_tokens": 18,
			"prompt_tokens_details": {
				"cached_tokens": 0
			}
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4",
		"content": [
			{
				"type": "text",
				"text": "I'm doing well, thank you!"
			}
		],
		"stop_reason": "end_turn",
		"usage": {
			"input_tokens": 10,
			"output_tokens": 8,
			"cache_read_input_tokens": 0
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
}

// Boundary of the cached-token handling: when the upstream response does not carry a
// cached_tokens field at all (no prompt_tokens_details), the converted usage must not
// include cache_read_input_tokens. This is distinct from the explicit cached_tokens: 0
// case above, where the field must be preserved.
func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_NoCachedTokens(t *testing.T) {
	openaiRespJSON := `{
		"id": "chatcmpl-123",
		"object": "chat.completion",
		"created": 1677652288,
		"model": "gpt-4",
		"choices": [{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": "I'm doing well, thank you!"
			},
			"finish_reason": "stop"
		}],
		"usage": {
			"prompt_tokens": 10,
			"completion_tokens": 8,
			"total_tokens": 18
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4",
		"content": [
			{
				"type": "text",
				"text": "I'm doing well, thank you!"
			}
		],
		"stop_reason": "end_turn",
		"usage": {
			"input_tokens": 10,
			"output_tokens": 8
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
}

// Streaming variant: usage.cache_read_input_tokens must be retained even when
// cached_tokens is 0. Currently the field is dropped from message_delta because it is
// only emitted when cached_tokens > 0.
func TestChatCompletionsToClaudeMessages_convertStreamResponse_ZeroCachedTokens(t *testing.T) {
	openaiRespJSON := []string{
		`{"id":"chatcmpl-123","object":"chat.completion.chunk","created":1765734075,"model":"gpt-4","choices":[{"index":0,"delta":{"role":"assistant","content":"I'm","tool_calls":null},"logprobs":null,"finish_reason":null}]}`,
		`{"id":"chatcmpl-123","object":"chat.completion.chunk","created":1765734075,"model":"gpt-4","choices":[{"index":0,"delta":{"content":" fine","tool_calls":null},"logprobs":null,"finish_reason":"stop","matched_stop":null}]}`,
		`{"id":"chatcmpl-123","object":"chat.completion.chunk","created":1765734075,"model":"gpt-4","choices":[],"usage":{"prompt_tokens":10,"total_tokens":18,"completion_tokens":8,"prompt_tokens_details":{"cached_tokens":0}}}`,
		`[DONE]`,
	}

	expectedClaudeRespJSON := []string{
		`{"type":"message_start","message":{"id":"chatcmpl-123","type":"message","role":"assistant","content":[],"model":"gpt-4","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"I'm"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" fine"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":10,"output_tokens":8,"cache_read_input_tokens":0}}`,
		`{"type":"message_stop"}`,
	}

	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiRespJSON, expectedClaudeRespJSON)
}

// Streaming boundary: when the usage chunk carries no cached_tokens field, the
// message_delta must not include cache_read_input_tokens either.
func TestChatCompletionsToClaudeMessages_convertStreamResponse_NoCachedTokens(t *testing.T) {
	openaiRespJSON := []string{
		`{"id":"chatcmpl-123","object":"chat.completion.chunk","created":1765734075,"model":"gpt-4","choices":[{"index":0,"delta":{"role":"assistant","content":"I'm","tool_calls":null},"logprobs":null,"finish_reason":null}]}`,
		`{"id":"chatcmpl-123","object":"chat.completion.chunk","created":1765734075,"model":"gpt-4","choices":[{"index":0,"delta":{"content":" fine","tool_calls":null},"logprobs":null,"finish_reason":"stop","matched_stop":null}]}`,
		`{"id":"chatcmpl-123","object":"chat.completion.chunk","created":1765734075,"model":"gpt-4","choices":[],"usage":{"prompt_tokens":10,"total_tokens":18,"completion_tokens":8}}`,
		`[DONE]`,
	}

	expectedClaudeRespJSON := []string{
		`{"type":"message_start","message":{"id":"chatcmpl-123","type":"message","role":"assistant","content":[],"model":"gpt-4","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"I'm"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" fine"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":10,"output_tokens":8}}`,
		`{"type":"message_stop"}`,
	}

	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiRespJSON, expectedClaudeRespJSON)
}

// cache_write_tokens maps onto the aggregate cache_creation_input_tokens, and is
// subtracted out of input_tokens along with the cache reads: prompt_tokens is the
// grand total on the OpenAI side, whereas Anthropic's input_tokens counts only the
// uncached remainder. The 5m/1h cache_creation breakdown must stay absent — the
// OpenAI side carries no cache TTL to derive it from.
func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_CacheWriteTokens(t *testing.T) {
	openaiRespJSON := `{
		"id": "chatcmpl-123",
		"object": "chat.completion",
		"created": 1677652288,
		"model": "gpt-4",
		"choices": [{
			"index": 0,
			"message": {
				"role": "assistant",
				"content": "I'm doing well, thank you!"
			},
			"finish_reason": "stop"
		}],
		"usage": {
			"prompt_tokens": 100,
			"completion_tokens": 8,
			"total_tokens": 108,
			"prompt_tokens_details": {
				"cached_tokens": 20,
				"cache_write_tokens": 30
			}
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4",
		"content": [
			{
				"type": "text",
				"text": "I'm doing well, thank you!"
			}
		],
		"stop_reason": "end_turn",
		"usage": {
			"input_tokens": 50,
			"output_tokens": 8,
			"cache_read_input_tokens": 20,
			"cache_creation_input_tokens": 30
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
}

// An explicit cache_write_tokens: 0 is a real accounting of "nothing was written to
// the cache" and must survive as cache_creation_input_tokens: 0.
func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_ZeroCacheWriteTokens(t *testing.T) {
	openaiRespJSON := `{
		"id": "chatcmpl-123",
		"object": "chat.completion",
		"created": 1677652288,
		"model": "gpt-4",
		"choices": [{
			"index": 0,
			"message": {"role": "assistant", "content": "hi"},
			"finish_reason": "stop"
		}],
		"usage": {
			"prompt_tokens": 10,
			"completion_tokens": 8,
			"total_tokens": 18,
			"prompt_tokens_details": {
				"cached_tokens": 0,
				"cache_write_tokens": 0
			}
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4",
		"content": [{"type": "text", "text": "hi"}],
		"stop_reason": "end_turn",
		"usage": {
			"input_tokens": 10,
			"output_tokens": 8,
			"cache_read_input_tokens": 0,
			"cache_creation_input_tokens": 0
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
}

// Upstreams that report reads plus writes exceeding prompt_tokens would otherwise
// produce a negative input_tokens; it is clamped to 0 instead.
func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_CacheWriteExceedsPromptTokens(t *testing.T) {
	openaiRespJSON := `{
		"id": "chatcmpl-123",
		"object": "chat.completion",
		"created": 1677652288,
		"model": "gpt-4",
		"choices": [{
			"index": 0,
			"message": {"role": "assistant", "content": "hi"},
			"finish_reason": "stop"
		}],
		"usage": {
			"prompt_tokens": 10,
			"completion_tokens": 8,
			"total_tokens": 18,
			"prompt_tokens_details": {
				"cached_tokens": 6,
				"cache_write_tokens": 30
			}
		}
	}`

	expectedClaudeRespJSON := `{
		"id": "chatcmpl-123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4",
		"content": [{"type": "text", "text": "hi"}],
		"stop_reason": "end_turn",
		"usage": {
			"input_tokens": 0,
			"output_tokens": 8,
			"cache_read_input_tokens": 6,
			"cache_creation_input_tokens": 30
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
}

// Streaming variant of the cache_write_tokens mapping.
func TestChatCompletionsToClaudeMessages_convertStreamResponse_CacheWriteTokens(t *testing.T) {
	openaiRespJSON := []string{
		`{"id":"chatcmpl-123","object":"chat.completion.chunk","created":1765734075,"model":"gpt-4","choices":[{"index":0,"delta":{"role":"assistant","content":"I'm","tool_calls":null},"logprobs":null,"finish_reason":null}]}`,
		`{"id":"chatcmpl-123","object":"chat.completion.chunk","created":1765734075,"model":"gpt-4","choices":[{"index":0,"delta":{"content":" fine","tool_calls":null},"logprobs":null,"finish_reason":"stop","matched_stop":null}]}`,
		`{"id":"chatcmpl-123","object":"chat.completion.chunk","created":1765734075,"model":"gpt-4","choices":[],"usage":{"prompt_tokens":100,"total_tokens":108,"completion_tokens":8,"prompt_tokens_details":{"cached_tokens":20,"cache_write_tokens":30}}}`,
		`[DONE]`,
	}

	expectedClaudeRespJSON := []string{
		`{"type":"message_start","message":{"id":"chatcmpl-123","type":"message","role":"assistant","content":[],"model":"gpt-4","usage":{"input_tokens":0,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"I'm"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" fine"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":50,"output_tokens":8,"cache_read_input_tokens":20,"cache_creation_input_tokens":30}}`,
		`{"type":"message_stop"}`,
	}

	testChatCompletionsToClaudeMessages_convertStreamResponse(t, openaiRespJSON, expectedClaudeRespJSON)
}

// A non-thinking response that carries reasoning_content: null must not produce an
// empty thinking block. Currently reasoning_content: null parses to a non-nil empty
// MessageContentString, so the converter emits a thinking block with thinking: "";
// the upstream response omits the thinking field/content entirely.
func TestChatCompletionsToClaudeMessages_convertNonStreamResponse_NullReasoningContent(t *testing.T) {
	openaiResp := `{
		"id": "chatcmpl-123",
		"object": "chat.completion",
		"created": 1677652288,
		"model": "glm-5.2",
		"choices": [
			{
				"index": 0,
				"message": {
					"role": "assistant",
					"content": "你好，我是智谱AI训练的GLM模型。",
					"reasoning_content": null
				},
				"finish_reason": "stop"
			}
		],
		"usage": {
			"prompt_tokens": 10,
			"completion_tokens": 8,
			"total_tokens": 18
		}
	}`

	exceptClaudeResp := `{
		"id": "chatcmpl-123",
		"type": "message",
		"role": "assistant",
		"model": "glm-5.2",
		"content": [
			{
				"type": "text",
				"text": "你好，我是智谱AI训练的GLM模型。"
			}
		],
		"stop_reason": "end_turn",
		"usage": {
			"input_tokens": 10,
			"output_tokens": 8
		}
	}`

	testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiResp, exceptClaudeResp)
}

// Anthropic-defined (server) tools such as web_search_20250305 cannot be run by a
// chat/completions backend, so they are dropped; null entries are skipped; tools
// with no type or type "custom" are client tools and become functions.
func TestChatCompletionsToClaudeMessages_convertRequestBody_SkipsServerAndNullTools(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [{"role": "user", "content": "What are the latest news headlines today?"}],
		"tools": [
			null,
			{"type": "web_search_20250305", "name": "web_search", "max_uses": 8},
			{"type": "custom", "name": "get_weather", "input_schema": {"type": "object"}},
			{"name": "get_time", "description": "Get the time.", "input_schema": {"type": "object"}}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [{"role": "user", "content": [{"type": "text", "text": "What are the latest news headlines today?"}]}],
		"tools": [
			{"type": "function", "function": {"name": "get_weather", "description": "", "parameters": {"type": "object"}}},
			{"type": "function", "function": {"name": "get_time", "description": "Get the time.", "parameters": {"type": "object"}}}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

// Some clients put role "system" messages inside `messages` instead of the
// top-level `system`; they stay in place as chat system messages instead of
// being dropped.
func TestChatCompletionsToClaudeMessages_convertRequestBody_SystemRoleMessage(t *testing.T) {
	claudeReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"system": "You are a helpful assistant.",
		"messages": [
			{"role": "system", "content": "Answer in English."},
			{"role": "user", "content": "Hello"},
			{"role": "assistant", "content": "Hi!"},
			{"role": "system", "content": [{"type": "text", "text": "Be brief."}]},
			{"role": "user", "content": "How are you?"}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-3-5-haiku",
		"max_tokens": 1024,
		"messages": [
			{"role": "system", "content": "You are a helpful assistant."},
			{"role": "system", "content": "Answer in English."},
			{"role": "user", "content": [{"type": "text", "text": "Hello"}]},
			{"role": "assistant", "content": [{"type": "text", "text": "Hi!"}]},
			{"role": "system", "content": "Be brief."},
			{"role": "user", "content": [{"type": "text", "text": "How are you?"}]}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_ToolResultWithImage(t *testing.T) {
	// The image stays on the tool message alongside the text: a chat/completions
	// tool message accepts text parts and image_url parts.
	claudeReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"tools": [
			{"name": "screenshot", "input_schema": {"type": "object", "properties": {}}}
		],
		"messages": [
			{"role": "user", "content": "Take a screenshot"},
			{
				"role": "assistant",
				"content": [
					{"type": "text", "text": "Taking a screenshot."},
					{"type": "tool_use", "id": "toolu_t1", "name": "screenshot", "input": {}}
				]
			},
			{
				"role": "user",
				"content": [
					{
						"type": "tool_result",
						"tool_use_id": "toolu_t1",
						"content": [
							{"type": "text", "text": "screenshot"},
							{
								"type": "image",
								"source": {
									"type": "base64",
									"media_type": "image/png",
									"data": "iVBORw0KGgo="
								}
							}
						]
					}
				]
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "Take a screenshot"}]},
			{
				"role": "assistant",
				"content": [{"type": "text", "text": "Taking a screenshot."}],
				"tool_calls": [
					{
						"id": "toolu_t1",
						"index": 0,
						"type": "function",
						"function": {"name": "screenshot", "arguments": "{}"}
					}
				]
			},
			{
				"role": "tool",
				"tool_call_id": "toolu_t1",
				"content": [
					{"type": "text", "text": "screenshot"},
					{
						"type": "image_url",
						"image_url": {"url": "data:image/png;base64,iVBORw0KGgo="}
					}
				]
			}
		],
		"tools": [
			{
				"type": "function",
				"function": {
					"name": "screenshot",
					"description": "",
					"parameters": {"type": "object", "properties": {}}
				}
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_ToolResultImageOnly(t *testing.T) {
	// A media-only tool result keeps the image on the tool message, with no text
	// part and no reference to another message.
	claudeReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": "Show me the diagram"},
			{
				"role": "assistant",
				"content": [
					{"type": "tool_use", "id": "toolu_t1", "name": "render", "input": {}}
				]
			},
			{
				"role": "user",
				"content": [
					{
						"type": "tool_result",
						"tool_use_id": "toolu_t1",
						"content": [
							{
								"type": "image",
								"source": {"type": "url", "url": "https://example.com/diagram.png"}
							}
						]
					}
				]
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "Show me the diagram"}]},
			{
				"role": "assistant",
				"tool_calls": [
					{
						"id": "toolu_t1",
						"index": 0,
						"type": "function",
						"function": {"name": "render", "arguments": "{}"}
					}
				]
			},
			{
				"role": "tool",
				"tool_call_id": "toolu_t1",
				"content": [
					{"type": "image_url", "image_url": {"url": "https://example.com/diagram.png"}}
				]
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_MultipleToolResultsWithImages(t *testing.T) {
	// Parallel tool use: each result keeps its own image on its own tool message,
	// and no user message is inserted between the tool messages.
	claudeReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": "Screenshot both pages"},
			{
				"role": "assistant",
				"content": [
					{"type": "tool_use", "id": "toolu_a", "name": "screenshot", "input": {"page": 1}},
					{"type": "tool_use", "id": "toolu_b", "name": "screenshot", "input": {"page": 2}}
				]
			},
			{
				"role": "user",
				"content": [
					{
						"type": "tool_result",
						"tool_use_id": "toolu_a",
						"content": [
							{"type": "text", "text": "page 1"},
							{"type": "image", "source": {"type": "url", "url": "https://example.com/p1.png"}}
						]
					},
					{
						"type": "tool_result",
						"tool_use_id": "toolu_b",
						"content": [
							{"type": "image", "source": {"type": "url", "url": "https://example.com/p2.png"}}
						]
					}
				]
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "Screenshot both pages"}]},
			{
				"role": "assistant",
				"tool_calls": [
					{
						"id": "toolu_a",
						"index": 0,
						"type": "function",
						"function": {"name": "screenshot", "arguments": "{\"page\":1}"}
					},
					{
						"id": "toolu_b",
						"index": 1,
						"type": "function",
						"function": {"name": "screenshot", "arguments": "{\"page\":2}"}
					}
				]
			},
			{
				"role": "tool",
				"tool_call_id": "toolu_a",
				"content": [
					{"type": "text", "text": "page 1"},
					{"type": "image_url", "image_url": {"url": "https://example.com/p1.png"}}
				]
			},
			{
				"role": "tool",
				"tool_call_id": "toolu_b",
				"content": [
					{"type": "image_url", "image_url": {"url": "https://example.com/p2.png"}}
				]
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_ToolResultUnusableImageSource(t *testing.T) {
	// A source the converter cannot turn into a URL yields no image part at all:
	// an empty URL would be rejected by the backend. A result left with text only
	// keeps the plain-string form.
	claudeReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": "Run it"},
			{
				"role": "assistant",
				"content": [
					{"type": "tool_use", "id": "toolu_t1", "name": "run", "input": {}}
				]
			},
			{
				"role": "user",
				"content": [
					{
						"type": "tool_result",
						"tool_use_id": "toolu_t1",
						"content": [
							{"type": "text", "text": "done"},
							{"type": "image", "source": {"type": "base64", "media_type": "image/png"}}
						]
					}
				]
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "Run it"}]},
			{
				"role": "assistant",
				"tool_calls": [
					{
						"id": "toolu_t1",
						"index": 0,
						"type": "function",
						"function": {"name": "run", "arguments": "{}"}
					}
				]
			},
			{"role": "tool", "tool_call_id": "toolu_t1", "content": "done"}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_ToolResultClaudeCodeImage(t *testing.T) {
	// The shape Claude Code sends when its Read tool opens an image: a tool_result
	// whose content is a single base64 image, with no text block at all.
	claudeReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": "what is in this file?"},
			{
				"role": "assistant",
				"content": [
					{
						"type": "tool_use",
						"id": "toolu_01sfhCOLaZESUKyoPCWKZ64A",
						"name": "Read",
						"input": {"file_path": "/tmp/diagram.png"}
					}
				]
			},
			{
				"role": "user",
				"content": [
					{
						"tool_use_id": "toolu_01sfhCOLaZESUKyoPCWKZ64A",
						"type": "tool_result",
						"content": [
							{
								"type": "image",
								"source": {
									"type": "base64",
									"data": "iVBORw0KGgo=",
									"media_type": "image/png"
								}
							}
						]
					}
				]
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "what is in this file?"}]},
			{
				"role": "assistant",
				"tool_calls": [
					{
						"id": "toolu_01sfhCOLaZESUKyoPCWKZ64A",
						"index": 0,
						"type": "function",
						"function": {
							"name": "Read",
							"arguments": "{\"file_path\":\"/tmp/diagram.png\"}"
						}
					}
				]
			},
			{
				"role": "tool",
				"tool_call_id": "toolu_01sfhCOLaZESUKyoPCWKZ64A",
				"content": [
					{
						"type": "image_url",
						"image_url": {"url": "data:image/png;base64,iVBORw0KGgo="}
					}
				]
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_ThinkingReplayed(t *testing.T) {
	// Thinking blocks are replayed as reasoning_content, separately from the
	// text that goes into content.
	claudeReqJSON := `{
		"model": "glm-5.3",
		"max_tokens": 1024,
		"thinking": {"type": "enabled", "budget_tokens": 1024},
		"messages": [
			{"role": "user", "content": "2+2?"},
			{
				"role": "assistant",
				"content": [
					{"type": "thinking", "thinking": "Let me add 2 and 2.", "signature": "sig"},
					{"type": "text", "text": "4"}
				]
			},
			{"role": "user", "content": "and 2+3?"}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "glm-5.3",
		"max_tokens": 1024,
		"thinking": {"type": "enabled"},
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "2+2?"}]},
			{
				"role": "assistant",
				"reasoning_content": "Let me add 2 and 2.",
				"content": [{"type": "text", "text": "4"}]
			},
			{"role": "user", "content": [{"type": "text", "text": "and 2+3?"}]}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_ThinkingWithToolUse(t *testing.T) {
	// A reasoning turn that ends in a tool call keeps both: reasoning_content
	// alongside tool_calls.
	claudeReqJSON := `{
		"model": "glm-5.3",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": "weather in Beijing?"},
			{
				"role": "assistant",
				"content": [
					{"type": "thinking", "thinking": "I should call the weather tool.", "signature": "sig"},
					{"type": "tool_use", "id": "toolu_t1", "name": "get_weather", "input": {"city": "Beijing"}}
				]
			},
			{
				"role": "user",
				"content": [
					{"type": "tool_result", "tool_use_id": "toolu_t1", "content": "22C"}
				]
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "glm-5.3",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "weather in Beijing?"}]},
			{
				"role": "assistant",
				"reasoning_content": "I should call the weather tool.",
				"tool_calls": [
					{
						"id": "toolu_t1",
						"index": 0,
						"type": "function",
						"function": {"name": "get_weather", "arguments": "{\"city\":\"Beijing\"}"}
					}
				]
			},
			{"role": "tool", "tool_call_id": "toolu_t1", "content": "22C"}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_MultipleThinkingBlocks(t *testing.T) {
	claudeReqJSON := `{
		"model": "glm-5.3",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": "hi"},
			{
				"role": "assistant",
				"content": [
					{"type": "thinking", "thinking": "first", "signature": "s1"},
					{"type": "thinking", "thinking": "second", "signature": "s2"},
					{"type": "text", "text": "hello"}
				]
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "glm-5.3",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "hi"}]},
			{
				"role": "assistant",
				"reasoning_content": "first\nsecond",
				"content": [{"type": "text", "text": "hello"}]
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

func TestChatCompletionsToClaudeMessages_convertRequestBody_RedactedThinkingDropped(t *testing.T) {
	// redacted_thinking carries only encrypted data with no readable text, so it
	// cannot become reasoning_content. An assistant turn holding nothing else
	// must be skipped rather than emitted as a bare {"role": "assistant"}.
	claudeReqJSON := `{
		"model": "glm-5.3",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": "hi"},
			{"role": "assistant", "content": [{"type": "redacted_thinking", "data": "EroBCkYI..."}]},
			{"role": "user", "content": "still there?"}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "glm-5.3",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "hi"}]},
			{"role": "user", "content": [{"type": "text", "text": "still there?"}]}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

// Tool arguments are a JSON object on both wire formats. A tool_use block whose
// input is absent, null, or valid JSON that is not an object cannot become
// chat/completions arguments: forwarding it hands the backend a payload its
// tool-call parser cannot read, and failing the conversion would drop the whole
// turn over one bad block.
func TestChatCompletionsToClaudeMessages_convertRequestBody_ToolUseNonObjectInput(t *testing.T) {
	expectedOpenaiReqJSON := `{
		"model": "glm-5.3",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "go"}]},
			{
				"role": "assistant",
				"tool_calls": [
					{
						"id": "t1",
						"index": 0,
						"type": "function",
						"function": {"name": "f", "arguments": "{}"}
					}
				]
			}
		]
	}`

	for name, block := range map[string]string{
		"missing": `{"type": "tool_use", "id": "t1", "name": "f"}`,
		"null":    `{"type": "tool_use", "id": "t1", "name": "f", "input": null}`,
		"array":   `{"type": "tool_use", "id": "t1", "name": "f", "input": [1, 2]}`,
		"string":  `{"type": "tool_use", "id": "t1", "name": "f", "input": "x"}`,
	} {
		t.Run(name, func(t *testing.T) {
			claudeReqJSON := `{
				"model": "glm-5.3",
				"max_tokens": 1024,
				"messages": [
					{"role": "user", "content": "go"},
					{"role": "assistant", "content": [` + block + `]}
				]
			}`
			testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
		})
	}
}

// A usable object input still reaches the backend compacted, not reformatted
// beyond whitespace removal.
func TestChatCompletionsToClaudeMessages_convertRequestBody_ToolUseObjectInputCompacted(t *testing.T) {
	claudeReqJSON := `{
		"model": "glm-5.3",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": "go"},
			{
				"role": "assistant",
				"content": [
					{"type": "tool_use", "id": "t1", "name": "f", "input": {"a": 1, "b": [2, 3]}}
				]
			}
		]
	}`

	expectedOpenaiReqJSON := `{
		"model": "glm-5.3",
		"max_tokens": 1024,
		"messages": [
			{"role": "user", "content": [{"type": "text", "text": "go"}]},
			{
				"role": "assistant",
				"tool_calls": [
					{
						"id": "t1",
						"index": 0,
						"type": "function",
						"function": {"name": "f", "arguments": "{\"a\":1,\"b\":[2,3]}"}
					}
				]
			}
		]
	}`

	testChatCompletionsToClaudeMessages_convertRequestBody(t, claudeReqJSON, expectedOpenaiReqJSON)
}

// The reverse direction: arguments that parse as JSON but are not an object
// ("null" from a backend parser, or an array or scalar) must not become a
// tool_use input, which Anthropic models as an object.
func TestChatCompletionsToClaudeMessages_convertNonStreamResponseBody_ToolCallNonObjectArguments(t *testing.T) {
	expectedClaudeRespJSON := `{
		"id": "chatcmpl-abc123",
		"type": "message",
		"role": "assistant",
		"model": "gpt-4o-mini",
		"content": [
			{
				"type": "tool_use",
				"id": "call_abc123",
				"name": "get_current_time",
				"input": {}
			}
		],
		"stop_reason": "tool_use",
		"usage": {
			"input_tokens": 82,
			"output_tokens": 17
		}
	}`

	for name, args := range map[string]string{
		"null":   "null",
		"array":  "[1,2]",
		"scalar": `"x"`,
	} {
		t.Run(name, func(t *testing.T) {
			openaiRespJSON := fmt.Sprintf(`{
				"id": "chatcmpl-abc123",
				"object": "chat.completion",
				"created": 1699896916,
				"model": "gpt-4o-mini",
				"choices": [
					{
					"index": 0,
					"message": {
						"role": "assistant",
						"content": null,
						"tool_calls": [
							{
								"id": "call_abc123",
								"type": "function",
								"function": {
									"name": "get_current_time",
									"arguments": %q
								}
							}
						]
					},
					"finish_reason": "tool_calls"
					}
				],
				"usage": {
					"prompt_tokens": 82,
					"completion_tokens": 17,
					"total_tokens": 99
				}
			}`, args)
			testChatCompletionsToClaudeMessages_convertNonStreamResponseBody(t, openaiRespJSON, expectedClaudeRespJSON)
		})
	}
}
