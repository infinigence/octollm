package openai

import (
	"encoding/json"
	"fmt"
)

// ResponsesRequest is the request body of POST /v1/responses (Responses API).
//
// Only the fields the gateway or the converter engine needs are typed; any other
// JSON keys are ignored on unmarshal. Callers that forward unmodified bodies
// should rely on octollm.UnifiedBody raw bytes rather than this struct.
type ResponsesRequest struct {
	Model      string                   `json:"model,omitempty"`
	Stream     *bool                    `json:"stream,omitempty"`
	Input      ResponsesInputValue      `json:"input,omitempty"`
	Tools      []*ResponseTool          `json:"tools,omitempty"`
	ToolChoice ResponsesToolChoiceValue `json:"tool_choice,omitempty"`

	Instructions      string             `json:"instructions,omitempty"`
	MaxOutputTokens   *int               `json:"max_output_tokens,omitempty"`
	Temperature       *float64           `json:"temperature,omitempty"`
	TopP              *float64           `json:"top_p,omitempty"`
	Reasoning         *ResponseReasoning `json:"reasoning,omitempty"`
	ParallelToolCalls *bool              `json:"parallel_tool_calls,omitempty"`
	Text              *ResponsesText     `json:"text,omitempty"`
}

func (r *ResponsesRequest) UnmarshalJSON(data []byte) error {
	type Alias ResponsesRequest
	aux := struct {
		Input      responsesInputField      `json:"input,omitempty"`
		ToolChoice responsesToolChoiceField `json:"tool_choice,omitempty"`
		*Alias
	}{
		Alias: (*Alias)(r),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	r.Input = aux.Input.Value
	r.ToolChoice = aux.ToolChoice.Value
	return nil
}

// ResponseReasoning controls the reasoning effort for reasoning models.
type ResponseReasoning struct {
	Effort string `json:"effort,omitempty"`
}

// ResponsesText configures the text output of a response.
type ResponsesText struct {
	Format *ResponsesTextFormat `json:"format,omitempty"`
}

// ResponsesTextFormat is the Responses counterpart of the chat-completions
// `response_format`. Type is one of "text", "json_object" or "json_schema". Unlike
// the chat-completions shape, the json_schema fields sit at the top level rather
// than nested under a `json_schema` object.
type ResponsesTextFormat struct {
	Type        string          `json:"type"`
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
	Strict      *bool           `json:"strict,omitempty"`
}

// ResponseTool is a tool definition in the Responses API. Function and custom
// tools carry their metadata at the top level; a namespace contains child tools.
type ResponseTool struct {
	Type        string          `json:"type"` // "function", "custom", "tool_search", "namespace"
	Name        string          `json:"name,omitempty"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Format      json.RawMessage `json:"format,omitempty"`
	Execution   string          `json:"execution,omitempty"`
	Tools       []*ResponseTool `json:"tools,omitempty"`
}

// ResponsesToolChoiceValue is the Responses `tool_choice` field: a string
// ("none", "auto", "required") or a forced function selector object.
type ResponsesToolChoiceValue interface {
	isResponsesToolChoice()
}

type ResponsesToolChoiceString string

func (ResponsesToolChoiceString) isResponsesToolChoice() {}

type ResponsesToolChoiceObject struct {
	Type      string `json:"type"` // "function", "custom", "tool_search", "namespace"
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

func (ResponsesToolChoiceObject) isResponsesToolChoice() {}

type responsesToolChoiceField struct {
	Value ResponsesToolChoiceValue
}

func (t *responsesToolChoiceField) UnmarshalJSON(data []byte) error {
	if string(data) == "null" || len(data) == 0 {
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		t.Value = ResponsesToolChoiceString(s)
		return nil
	}
	var obj ResponsesToolChoiceObject
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	t.Value = obj
	return nil
}

// ResponsesInputValue is the Responses `input` field: a plain string prompt or
// an array of input items.
type ResponsesInputValue interface {
	ExtractText() string
}

type ResponsesInputString string

func (s ResponsesInputString) ExtractText() string { return string(s) }

type ResponsesInputItemArray []ResponsesInputItem

func (a ResponsesInputItemArray) ExtractText() string {
	text := ""
	for _, item := range a {
		if item == nil {
			continue
		}
		text += item.ExtractText()
	}
	return text
}

type responsesInputField struct {
	Value ResponsesInputValue
}

func (f *responsesInputField) UnmarshalJSON(data []byte) error {
	if string(data) == "null" || len(data) == 0 {
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		f.Value = ResponsesInputString(s)
		return nil
	}
	var items ResponsesInputItemArray
	if err := json.Unmarshal(data, &items); err != nil {
		return err
	}
	f.Value = items
	return nil
}

// ResponsesInputItem is one item in the Responses `input` array. Items are
// discriminated by their `type` field (function_call, function_call_output,
// reasoning); message items carry only a `role` field.
type ResponsesInputItem interface {
	ExtractText() string
}

func (a *ResponsesInputItemArray) UnmarshalJSON(data []byte) error {
	if string(data) == "null" || len(data) == 0 {
		return nil
	}
	var raws []json.RawMessage
	if err := json.Unmarshal(data, &raws); err != nil {
		return err
	}
	out := make(ResponsesInputItemArray, len(raws))
	for i, raw := range raws {
		item, err := unmarshalResponsesInputItem(raw)
		if err != nil {
			return err
		}
		out[i] = item
	}
	*a = out
	return nil
}

func unmarshalResponsesInputItem(data []byte) (ResponsesInputItem, error) {
	var peek struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(data, &peek); err != nil {
		return nil, err
	}
	switch peek.Type {
	case "function_call":
		var v ResponsesInputFunctionCall
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	case "function_call_output":
		var v ResponsesInputFunctionCallOutput
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	case "custom_tool_call":
		var v ResponsesInputCustomToolCall
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	case "custom_tool_call_output":
		var v ResponsesInputCustomToolCallOutput
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	case "tool_search_call":
		var v ResponsesInputToolSearchCall
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	case "tool_search_output":
		var v ResponsesInputToolSearchOutput
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	case "reasoning":
		var v ResponsesInputReasoning
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	case "message", "":
		var v ResponsesInputMessage
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	default:
		// Unknown future item types: preserve them verbatim so re-marshaling
		// does not silently drop data.
		var v ResponsesInputRawItem
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, err
		}
		return &v, nil
	}
}

// ResponsesInputRawItem preserves an unrecognized input item verbatim.
type ResponsesInputRawItem struct {
	Raw json.RawMessage
}

func (i *ResponsesInputRawItem) ExtractText() string { return "" }

func (i *ResponsesInputRawItem) UnmarshalJSON(data []byte) error {
	i.Raw = append(i.Raw[:0], data...)
	return nil
}

func (i ResponsesInputRawItem) MarshalJSON() ([]byte, error) {
	return i.Raw, nil
}

// ResponsesInputMessage is a message input item (role + content).
type ResponsesInputMessage struct {
	Role    string                       `json:"role,omitempty"`
	Content ResponsesInputMessageContent `json:"content,omitempty"`
}

func (i *ResponsesInputMessage) UnmarshalJSON(data []byte) error {
	type Alias ResponsesInputMessage
	aux := struct {
		Content responsesInputMessageContentField `json:"content,omitempty"`
		*Alias
	}{
		Alias: (*Alias)(i),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	i.Content = aux.Content.Value
	return nil
}

func (i *ResponsesInputMessage) ExtractText() string {
	if i == nil || i.Content == nil {
		return ""
	}
	return i.Content.ExtractText()
}

// ResponsesInputFunctionCall is a function_call input item.
type ResponsesInputFunctionCall struct {
	Type      string `json:"type"` // "function_call"
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

func (i *ResponsesInputFunctionCall) ExtractText() string {
	if i == nil {
		return ""
	}
	return i.Arguments
}

// ResponsesInputCustomToolCall is a custom_tool_call input item. Input is an
// opaque freeform string, not JSON function arguments.
type ResponsesInputCustomToolCall struct {
	Type   string `json:"type"` // "custom_tool_call"
	CallID string `json:"call_id,omitempty"`
	Name   string `json:"name,omitempty"`
	Input  string `json:"input"`
}

func (i *ResponsesInputCustomToolCall) ExtractText() string {
	if i == nil {
		return ""
	}
	return i.Input
}

// ResponsesInputCustomToolCallOutput is a custom_tool_call_output input item.
type ResponsesInputCustomToolCallOutput struct {
	Type   string                           `json:"type"` // "custom_tool_call_output"
	CallID string                           `json:"call_id,omitempty"`
	Output ResponsesFunctionCallOutputValue `json:"output,omitempty"`
}

func (i *ResponsesInputCustomToolCallOutput) UnmarshalJSON(data []byte) error {
	type Alias ResponsesInputCustomToolCallOutput
	aux := struct {
		Output responsesFunctionCallOutputField `json:"output,omitempty"`
		*Alias
	}{
		Alias: (*Alias)(i),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	i.Output = aux.Output.Value
	return nil
}

func (i *ResponsesInputCustomToolCallOutput) ExtractText() string {
	if i == nil || i.Output == nil {
		return ""
	}
	return i.Output.ExtractText()
}

// ResponsesInputToolSearchCall is a client-executed tool search call. Unlike
// function_call arguments, Arguments is a JSON object on the Responses wire.
type ResponsesInputToolSearchCall struct {
	Type      string          `json:"type"` // "tool_search_call"
	CallID    string          `json:"call_id,omitempty"`
	Status    string          `json:"status,omitempty"`
	Execution string          `json:"execution,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

func (i *ResponsesInputToolSearchCall) ExtractText() string {
	if i == nil {
		return ""
	}
	return string(i.Arguments)
}

// ResponsesInputToolSearchOutput carries a tool search result and any tools it
// dynamically loaded. The converter preserves the whole item as tool output.
type ResponsesInputToolSearchOutput struct {
	Type   string          `json:"type"` // "tool_search_output"
	CallID string          `json:"call_id,omitempty"`
	Output json.RawMessage `json:"output,omitempty"`
	Tools  []*ResponseTool `json:"tools,omitempty"`
}

func (i *ResponsesInputToolSearchOutput) ExtractText() string {
	if i == nil {
		return ""
	}
	return string(i.Output)
}

// ResponsesInputFunctionCallOutput is a function_call_output input item.
type ResponsesInputFunctionCallOutput struct {
	Type   string                           `json:"type"` // "function_call_output"
	CallID string                           `json:"call_id,omitempty"`
	Output ResponsesFunctionCallOutputValue `json:"output,omitempty"`
}

func (i *ResponsesInputFunctionCallOutput) UnmarshalJSON(data []byte) error {
	type Alias ResponsesInputFunctionCallOutput
	aux := struct {
		Output responsesFunctionCallOutputField `json:"output,omitempty"`
		*Alias
	}{
		Alias: (*Alias)(i),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	i.Output = aux.Output.Value
	return nil
}

func (i *ResponsesInputFunctionCallOutput) ExtractText() string {
	if i == nil || i.Output == nil {
		return ""
	}
	return i.Output.ExtractText()
}

// ResponsesFunctionCallOutputValue is the `output` of a function_call_output
// item: a string or an array of input content parts.
type ResponsesFunctionCallOutputValue interface {
	ExtractText() string
}

type ResponsesFunctionCallOutputString string

func (s ResponsesFunctionCallOutputString) ExtractText() string { return string(s) }

type ResponsesFunctionCallOutputArray []*ResponsesInputMessageContentPart

func (a ResponsesFunctionCallOutputArray) ExtractText() string {
	text := ""
	for _, part := range a {
		if part == nil {
			continue
		}
		text += part.ExtractText()
	}
	return text
}

type responsesFunctionCallOutputField struct {
	Value ResponsesFunctionCallOutputValue
}

func (f *responsesFunctionCallOutputField) UnmarshalJSON(data []byte) error {
	if string(data) == "null" || len(data) == 0 {
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		f.Value = ResponsesFunctionCallOutputString(s)
		return nil
	}
	var arr ResponsesFunctionCallOutputArray
	if err := json.Unmarshal(data, &arr); err != nil {
		return err
	}
	f.Value = arr
	return nil
}

// ResponsesInputReasoning is a reasoning input item (a prior reasoning turn).
type ResponsesInputReasoning struct {
	Type             string                           `json:"type"` // "reasoning"
	ID               string                           `json:"id,omitempty"`
	Content          []*ResponsesReasoningContentPart `json:"content,omitempty"`
	Summary          []*ResponsesReasoningSummaryPart `json:"summary,omitempty"`
	EncryptedContent string                           `json:"encrypted_content,omitempty"`
}

func (i *ResponsesInputReasoning) ExtractText() string {
	if i == nil {
		return ""
	}
	text := ""
	for _, part := range i.Summary {
		if part == nil {
			continue
		}
		text += part.Text
	}
	return text
}

// ResponsesReasoningContentPart is one raw reasoning content part.
type ResponsesReasoningContentPart struct {
	Type string `json:"type"` // "reasoning_text"
	Text string `json:"text,omitempty"`
}

// ResponsesReasoningSummaryPart is one part of a reasoning summary.
type ResponsesReasoningSummaryPart struct {
	Type string `json:"type"` // "summary_text"
	Text string `json:"text,omitempty"`
}

// ResponsesInputMessageContent supports Responses input item `content`
// polymorphism: a string or an array of content parts (input_text, input_image,
// input_file, ...). Assistant turns replayed from a previous response use
// output_text and refusal instead of input_text.
type ResponsesInputMessageContent interface {
	ExtractText() string
}

type ResponsesInputMessageContentString string

func (c ResponsesInputMessageContentString) ExtractText() string { return string(c) }

type ResponsesInputMessageContentArray []*ResponsesInputMessageContentPart

func (c ResponsesInputMessageContentArray) ExtractText() string {
	text := ""
	for _, part := range c {
		if part == nil {
			continue
		}
		text += part.ExtractText()
	}
	return text
}

type responsesInputMessageContentField struct {
	Value ResponsesInputMessageContent
}

func (f *responsesInputMessageContentField) UnmarshalJSON(data []byte) error {
	if string(data) == "null" || len(data) == 0 {
		return nil
	}
	var s string
	if err := json.Unmarshal(data, &s); err == nil {
		f.Value = ResponsesInputMessageContentString(s)
		return nil
	}
	var items ResponsesInputMessageContentArray
	if err := json.Unmarshal(data, &items); err != nil {
		return err
	}
	f.Value = items
	return nil
}

type ResponsesInputMessageContentPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	Refusal  string          `json:"refusal,omitempty"`
	ImageURL ImageURLContent `json:"image_url,omitempty"`
	FileURL  string          `json:"file_url,omitempty"`
	FileID   string          `json:"file_id,omitempty"`
	Filename string          `json:"filename,omitempty"`
}

func (i *ResponsesInputMessageContentPart) UnmarshalJSON(data []byte) error {
	type Alias ResponsesInputMessageContentPart
	aux := struct {
		ImageURL imageURLField `json:"image_url,omitempty"`
		*Alias
	}{
		Alias: (*Alias)(i),
	}
	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}
	i.ImageURL = aux.ImageURL.Value
	return nil
}

func (i *ResponsesInputMessageContentPart) ExtractText() string {
	if i == nil {
		return ""
	}

	switch i.Type {
	case "input_text", "output_text":
		// output_text is the assistant-role counterpart of input_text: it is what the
		// API emits in a response's output[] and what a client sends back when it
		// replays that output as input. Both carry their text in the same field.
		return i.Text
	case "refusal":
		return i.Refusal
	case "input_image":
		// Rendered the same way MessageContentArray.ExtractText renders a chat
		// image_url item, so text derived from a Responses request matches text
		// derived from the chat request the converter builds out of it.
		if i.ImageURL != nil {
			return fmt.Sprintf("[img:%s]", i.ImageURL.GetImageUrl())
		}
	}
	return ""
}
