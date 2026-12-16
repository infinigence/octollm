package openai

import "encoding/json"

// ResponsesResponse is a POST /v1/responses (Responses API) response object.
// Only the fields the gateway or the converter engine needs are typed; any
// other JSON keys are ignored on unmarshal.
type ResponsesResponse struct {
	Id      string                 `json:"id,omitempty"`
	Object  string                 `json:"object,omitempty"`
	Created int                    `json:"created_at,omitempty"`
	Status  string                 `json:"status,omitempty"`
	Model   string                 `json:"model,omitempty"`
	Error   *ResponsesError        `json:"error,omitempty"`
	Output  []*ResponsesOutputItem `json:"output,omitempty"`
	Usage   *ResponsesUsage        `json:"usage,omitempty"`

	// IncompleteDetails is present when Status is "incomplete", carrying the
	// reason the response was cut short (e.g. "max_output_tokens").
	IncompleteDetails *ResponsesIncompleteDetails `json:"incomplete_details,omitempty"`
}

// ResponsesError is the error envelope of a failed Responses response.
type ResponsesError struct {
	Type    string `json:"type,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Param   string `json:"param,omitempty"`
}

// ResponsesIncompleteDetails explains why a response is incomplete.
type ResponsesIncompleteDetails struct {
	Reason string `json:"reason,omitempty"`
}

// ResponsesOutputItem is one item in the Responses API `output` array.
type ResponsesOutputItem struct {
	ID      string                        `json:"id,omitempty"`
	Type    string                        `json:"type,omitempty"`
	Role    string                        `json:"role,omitempty"`
	Status  string                        `json:"status,omitempty"`
	Content []*ResponsesOutputContentItem `json:"content,omitempty"`

	// function_call, custom_tool_call and tool_search_call item fields.
	CallID    string  `json:"call_id,omitempty"`
	Name      string  `json:"name,omitempty"`
	Namespace string  `json:"namespace,omitempty"`
	Arguments *string `json:"arguments,omitempty"`
	Input     string  `json:"input,omitempty"`
	Execution string  `json:"execution,omitempty"`

	// ToolSearchArguments is the object-valued arguments of a tool_search_call.
	// Function calls continue to use the string-valued Arguments field above.
	ToolSearchArguments json.RawMessage `json:"-"`

	// reasoning item fields.
	Summary          []*ResponsesReasoningSummaryPart `json:"summary,omitempty"`
	EncryptedContent string                           `json:"encrypted_content,omitempty"`
}

// MarshalJSON keeps the required empty arrays on message and reasoning items.
// Codex uses output_item.added to create its active item; omitting content or
// summary there makes it discard all subsequent deltas for that item.
func (i ResponsesOutputItem) MarshalJSON() ([]byte, error) {
	type Alias ResponsesOutputItem
	emptyContent := func() []*ResponsesOutputContentItem {
		return make([]*ResponsesOutputContentItem, 0)
	}
	emptySummary := func() []*ResponsesReasoningSummaryPart {
		return make([]*ResponsesReasoningSummaryPart, 0)
	}

	switch i.Type {
	case "message":
		if i.Content == nil {
			i.Content = emptyContent()
		}
		return json.Marshal(struct {
			*Alias
			Content []*ResponsesOutputContentItem `json:"content"`
		}{Alias: (*Alias)(&i), Content: i.Content})
	case "reasoning":
		if i.Content == nil {
			i.Content = emptyContent()
		}
		if i.Summary == nil {
			i.Summary = emptySummary()
		}
		return json.Marshal(struct {
			*Alias
			Content []*ResponsesOutputContentItem    `json:"content"`
			Summary []*ResponsesReasoningSummaryPart `json:"summary"`
		}{Alias: (*Alias)(&i), Content: i.Content, Summary: i.Summary})
	case "custom_tool_call":
		return json.Marshal(struct {
			*Alias
			Input string `json:"input"`
		}{Alias: (*Alias)(&i), Input: i.Input})
	case "tool_search_call":
		arguments := i.ToolSearchArguments
		if len(arguments) == 0 {
			arguments = json.RawMessage("{}")
		}
		return json.Marshal(struct {
			*Alias
			Arguments json.RawMessage `json:"arguments"`
		}{Alias: (*Alias)(&i), Arguments: arguments})
	default:
		return json.Marshal((*Alias)(&i))
	}
}

// UnmarshalJSON handles function_call's string arguments and tool_search_call's
// object arguments without weakening either wire type into an interface{}.
func (i *ResponsesOutputItem) UnmarshalJSON(data []byte) error {
	type Alias ResponsesOutputItem
	aux := struct {
		Arguments json.RawMessage `json:"arguments"`
		*Alias
	}{Alias: (*Alias)(i)}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	if len(aux.Arguments) == 0 || string(aux.Arguments) == "null" {
		return nil
	}
	if i.Type == "tool_search_call" {
		i.ToolSearchArguments = aux.Arguments
		return nil
	}
	return json.Unmarshal(aux.Arguments, &i.Arguments)
}

func (i *ResponsesOutputItem) ExtractText() string {
	if i == nil {
		return ""
	}

	text := ""
	for _, part := range i.Content {
		if part == nil {
			continue
		}
		text += part.ExtractText()
	}
	return text
}

// ResponsesOutputContentItem is one message content part inside Responses output.
type ResponsesOutputContentItem struct {
	Type    string `json:"type,omitempty"`
	Text    string `json:"text,omitempty"`
	Refusal string `json:"refusal,omitempty"`
}

// MarshalJSON keeps text on reasoning_text parts, including the empty part in
// response.content_part.added.
func (p ResponsesOutputContentItem) MarshalJSON() ([]byte, error) {
	type Alias ResponsesOutputContentItem
	if p.Type == "reasoning_text" {
		return json.Marshal(struct {
			*Alias
			Text string `json:"text"`
		}{Alias: (*Alias)(&p), Text: p.Text})
	}
	return json.Marshal((*Alias)(&p))
}

func (i *ResponsesOutputContentItem) ExtractText() string {
	if i == nil {
		return ""
	}

	switch i.Type {
	case "output_text":
		return i.Text
	case "refusal":
		return i.Refusal
	default:
		return ""
	}
}

// ResponsesUsage is token usage on completed responses (fixed OpenAI shape).
type ResponsesUsage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
	TotalTokens  int `json:"total_tokens"`

	InputTokensDetails  *ResponsesInputTokenDetails  `json:"input_tokens_details,omitempty"`
	OutputTokensDetails *ResponsesOutputTokenDetails `json:"output_tokens_details,omitempty"`
}

// ResponsesInputTokenDetails breaks down input tokens (e.g. prompt caching).
//
// The counts are pointers so an upstream that omits one is distinguishable from
// one reporting an explicit zero, matching PromptTokensDetails on the
// chat/completions side.
type ResponsesInputTokenDetails struct {
	CachedTokens *int `json:"cached_tokens,omitempty"`

	// CacheWriteTokens is the prompt-caching write count: tokens that were
	// written into the cache by this request rather than read from it.
	CacheWriteTokens *int `json:"cache_write_tokens,omitempty"`

	// CacheWriteTokensDetails splits CacheWriteTokens by cache TTL. Only sent
	// by models that support prompt_cache_options; the buckets are disjoint and
	// sum to CacheWriteTokens.
	CacheWriteTokensDetails *ResponsesCacheWriteTokensDetails `json:"cache_write_tokens_details,omitempty"`
}

// ResponsesCacheWriteTokensDetails splits cache-write input tokens by the TTL
// of the cache entry they were written to. Upgrading a live 30m entry to 12h
// counts as a new 12h write.
type ResponsesCacheWriteTokensDetails struct {
	// TTL30mTokens are tokens written to a 30-minute cache entry.
	TTL30mTokens *int `json:"ttl_30m_tokens,omitempty"`
	// TTL12hTokens are tokens written to a 12-hour cache entry.
	TTL12hTokens *int `json:"ttl_12h_tokens,omitempty"`
}

// ResponsesOutputTokenDetails breaks down output tokens (e.g. reasoning).
type ResponsesOutputTokenDetails struct {
	ReasoningTokens *int `json:"reasoning_tokens,omitempty"`
}

// ResponseStreamChunk is one SSE JSON object from POST /v1/responses with stream=true.
//
// Reference: https://platform.openai.com/docs/api-reference/responses-streaming
type ResponseStreamChunk struct {
	SequenceNumber *int   `json:"sequence_number,omitempty"`
	Type           string `json:"type"`

	// response.output_text.delta
	Delta string `json:"delta,omitempty"`
	// response.output_text.done
	Text string `json:"text,omitempty"`

	// response.content_part.added / response.content_part.done
	Part *ResponsesOutputContentItem `json:"part,omitempty"`
	// response.output_item.added / response.output_item.done
	Item *ResponsesOutputItem `json:"item,omitempty"`

	// Lifecycle snapshots (response.created, response.in_progress, response.completed, …).
	Response *ResponsesResponse `json:"response,omitempty"`

	// function_call argument streaming events.
	ItemID     string `json:"item_id,omitempty"`
	OutputIdx  *int   `json:"output_index,omitempty"`
	ContentIdx *int   `json:"content_index,omitempty"`
	CallID     string `json:"call_id,omitempty"`
	Name       string `json:"name,omitempty"`
	// response.function_call_arguments.done
	Arguments *string `json:"arguments,omitempty"`
	// response.custom_tool_call_input.done
	Input string `json:"input,omitempty"`

	// Error carries the raw top-level error object of an in-stream error
	// event (see ChatCompletionStreamChunk.Error). Lifecycle snapshot errors
	// are on Response.Error instead.
	Error json.RawMessage `json:"error,omitempty"`
}
