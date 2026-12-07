package converter

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/infinigence/octollm/pkg/octollm"
	"github.com/infinigence/octollm/pkg/types/openai"
)

// ChatCompletionToResponses converts OpenAI Responses API (POST /v1/responses)
// requests to Chat Completions (POST /v1/chat/completions) before handing them
// to the downstream engine, and converts the Chat Completions responses back to
// the Responses API shape.
//
// It mirrors ChatCompletionToClaudeMessages: the downstream engine natively
// speaks Chat Completions, and this engine adapts Responses traffic onto it.
type ChatCompletionToResponses struct {
	next    octollm.Engine
	options ChatCompletionToResponsesOptions
}

var _ octollm.Engine = (*ChatCompletionToResponses)(nil)

type ResponsesReasoningOutput string

const (
	ResponsesReasoningOutputSummary ResponsesReasoningOutput = "summary"
	ResponsesReasoningOutputRaw     ResponsesReasoningOutput = "raw"
)

type ResponsesReasoningReplay string

const (
	ResponsesReasoningReplayOff              ResponsesReasoningReplay = "off"
	ResponsesReasoningReplayPreserve         ResponsesReasoningReplay = "preserve"
	ResponsesReasoningReplayRequiredForTools ResponsesReasoningReplay = "required_for_tools"
)

// ChatCompletionToResponsesOptions defaults to summary output and preserved replay.
type ChatCompletionToResponsesOptions struct {
	ReasoningOutput ResponsesReasoningOutput
	ReasoningReplay ResponsesReasoningReplay
}

func NewChatCompletionToResponses(next octollm.Engine) *ChatCompletionToResponses {
	return &ChatCompletionToResponses{next: next}
}

func NewChatCompletionToResponsesWithOptions(next octollm.Engine, opts ChatCompletionToResponsesOptions) (*ChatCompletionToResponses, error) {
	switch opts.ReasoningOutput {
	case "", ResponsesReasoningOutputSummary, ResponsesReasoningOutputRaw:
	default:
		return nil, fmt.Errorf("invalid responses_reasoning_output %q", opts.ReasoningOutput)
	}
	switch opts.ReasoningReplay {
	case "", ResponsesReasoningReplayOff, ResponsesReasoningReplayPreserve, ResponsesReasoningReplayRequiredForTools:
	default:
		return nil, fmt.Errorf("invalid responses_reasoning_replay %q", opts.ReasoningReplay)
	}
	return &ChatCompletionToResponses{next: next, options: opts}, nil
}

func (e *ChatCompletionToResponses) Process(req *octollm.Request) (*octollm.Response, error) {
	slog.InfoContext(req.Context(), "converting request body to ChatCompletions format from Responses")
	newBody, err := e.convertRequestBody(req.Context(), req.Body)
	if err != nil {
		return nil, fmt.Errorf("failed to convert request body: %w", err)
	}
	newReq := req.WithBody(newBody)
	newReq.Format = octollm.APIFormatChatCompletions

	// Call Next Engine
	resp, err := e.next.Process(newReq)
	if err != nil {
		return nil, err
	}

	// Convert Response
	if resp.Stream != nil {
		stream, err := e.convertStreamResponse(newReq, resp.Stream)
		if err != nil {
			resp.Stream.Close()
			return nil, fmt.Errorf("failed to convert stream response body: %w", err)
		}
		resp.Stream = stream
	} else {
		nonStreamResp, err := e.convertNonStreamResponseBody(req.Context(), resp.Body)
		if err != nil {
			resp.Body.Close()
			return nil, fmt.Errorf("failed to convert non-stream response body: %w", err)
		}
		resp.Body = nonStreamResp
	}

	return resp, nil
}

// convertRequestBody flattens a Responses request into a Chat Completions request.
func (e *ChatCompletionToResponses) convertRequestBody(ctx context.Context, srcBody *octollm.UnifiedBody) (*octollm.UnifiedBody, error) {
	parsed, err := srcBody.Parsed()
	if err != nil {
		return nil, fmt.Errorf("failed to parse request body: %w", err)
	}

	src, ok := parsed.(*openai.ResponsesRequest)
	if !ok {
		return nil, fmt.Errorf("parsed body is not *openai.ResponsesRequest, got %T", parsed)
	}

	dst := &openai.ChatCompletionRequest{}

	// Stream
	if src.Stream != nil {
		dst.Stream = src.Stream
	}

	// Model
	dst.Model = src.Model

	// MaxOutputTokens -> MaxTokens
	if src.MaxOutputTokens != nil {
		maxTokens := *src.MaxOutputTokens
		dst.MaxTokens = &maxTokens
	}

	// Temperature / TopP
	dst.Temperature = src.Temperature
	dst.TopP = src.TopP

	// Reasoning effort
	if src.Reasoning != nil && src.Reasoning.Effort != "" {
		effort := src.Reasoning.Effort
		dst.ReasoningEffort = &effort
	}

	dst.Messages = ResponsesToChatMessages(src, e.options.ReasoningReplay)

	// Tools
	for _, tool := range src.Tools {
		if tool == nil || tool.Type != "function" {
			continue
		}
		name := tool.Name
		desc := tool.Description
		dst.Tools = append(dst.Tools, &openai.Tool{
			Type: "function",
			Function: &openai.ToolFunction{
				Name:        &name,
				Description: &desc,
				Parameters:  tool.Parameters,
			},
		})
	}

	// ToolChoice
	if src.ToolChoice != nil {
		dst.ToolChoice = convertResponsesToolChoice(src.ToolChoice)
	}

	// Text format -> response_format
	if src.Text != nil && src.Text.Format != nil {
		dst.ResponseFormat = convertResponsesTextFormat(src.Text.Format)
	}

	return octollm.NewBodyFromParsed(dst, &octollm.JSONParser[openai.ChatCompletionRequest]{}), nil
}

// convertResponsesTextFormat maps a Responses `text.format` onto a chat-completions
// `response_format`. The two share their type names; only json_schema differs in
// shape, nesting the schema fields under a `json_schema` object.
func convertResponsesTextFormat(src *openai.ResponsesTextFormat) *openai.ResponseFormat {
	switch src.Type {
	case "text", "json_object":
		return &openai.ResponseFormat{Type: src.Type}
	case "json_schema":
		return &openai.ResponseFormat{
			Type: "json_schema",
			JSONSchema: &openai.ResponseFormatJSONSchema{
				Name:        src.Name,
				Description: src.Description,
				Schema:      src.Schema,
				Strict:      src.Strict,
			},
		}
	}
	return nil
}

func convertResponsesInputMessage(src *openai.ResponsesInputMessage) *openai.Message {
	// "developer" is the Responses API's higher-precedence instruction role. Chat
	// Completions defines it too, but most OpenAI-compatible backends accept only
	// "system", and convertRequestBody already renders Responses "instructions" as a
	// system message. Fold developer into system so both spellings of developer-authored
	// instructions land in the same chat role.
	role := src.Role
	if role == "developer" {
		role = "system"
	}
	msg := &openai.Message{Role: role}
	switch content := src.Content.(type) {
	case openai.ResponsesInputMessageContentString:
		msg.Content = openai.MessageContentString(content)
	case openai.ResponsesInputMessageContentArray:
		var parts []*openai.MessageContentItem
		for _, part := range content {
			if part == nil {
				continue
			}
			switch part.Type {
			case "input_text", "output_text":
				// output_text is what an assistant turn replayed from a previous
				// response carries; both map onto a chat text part.
				parts = append(parts, &openai.MessageContentItem{Type: "text", Text: part.Text})
			case "refusal":
				parts = append(parts, &openai.MessageContentItem{Type: "text", Text: part.Refusal})
			case "input_image":
				if part.ImageURL != nil {
					parts = append(parts, &openai.MessageContentItem{
						Type:     "image_url",
						ImageURL: &openai.MessageContentItemImageURL{URL: part.ImageURL.GetImageUrl()},
					})
				}
			}
		}
		if len(parts) == 0 {
			return nil
		}
		msg.Content = openai.MessageContentArray(parts)
	default:
		return nil
	}
	return msg
}

func convertResponsesToolChoice(tc openai.ResponsesToolChoiceValue) openai.ToolChoiceValue {
	switch v := tc.(type) {
	case openai.ResponsesToolChoiceString:
		return openai.ToolChoiceString(v)
	case openai.ResponsesToolChoiceObject:
		if v.Type == "function" {
			return openai.ToolChoiceObject{
				Type:     "function",
				Function: &openai.ToolChoiceFunction{Name: v.Name},
			}
		}
	}
	return nil
}

func (e *ChatCompletionToResponses) convertNonStreamResponseBody(ctx context.Context, srcBody *octollm.UnifiedBody) (*octollm.UnifiedBody, error) {
	parsed, err := srcBody.Parsed()
	if err != nil {
		return nil, fmt.Errorf("failed to parse response body: %w", err)
	}
	srcBody.Close()

	chatResp, ok := parsed.(*openai.ChatCompletionResponse)
	if !ok {
		return nil, fmt.Errorf("parsed body is not *openai.ChatCompletionResponse, got %T", parsed)
	}

	dst := &openai.ResponsesResponse{
		Id:      responsesResponseID(chatResp.ID),
		Object:  "response",
		Created: chatResp.Created,
		Model:   chatResp.Model,
		Status:  "completed",
		Output:  []*openai.ResponsesOutputItem{},
		Usage:   convertResponsesUsage(chatResp.Usage),
	}

	for _, choice := range chatResp.Choices {
		if choice == nil || choice.Index != 0 {
			continue
		}
		dst.IncompleteDetails = responsesIncompleteDetails(choice.FinishReason)
		if dst.IncompleteDetails != nil {
			dst.Status = "incomplete"
		}
		if choice.Message != nil {
			e.appendNonStreamItems(dst, choice.Message, choice.FinishReason)
		} else if choice.FinishReason == "tool_calls" {
			dst.Status = "failed"
			dst.Error = responsesUpstreamError(responsesMissingToolCallMessage)
		}
		break
	}

	return octollm.NewBodyFromParsed(dst, &octollm.JSONParser[openai.ResponsesResponse]{}), nil
}

func (e *ChatCompletionToResponses) appendNonStreamItems(dst *openai.ResponsesResponse, msg *openai.Message, finishReason string) {
	toolCalls := responsesToolCalls{}
	if dst.Status == "completed" {
		for index, toolCall := range msg.ToolCalls {
			if toolCall == nil {
				continue
			}
			if err := toolCalls.add(&openai.MessageToolCall{
				ID: toolCall.ID, Index: index, Function: toolCall.Function,
			}); err != nil {
				dst.Error = responsesUpstreamError(err.Error())
				break
			}
		}
	}

	var tools []*openai.ResponsesOutputItem
	if dst.Error == nil {
		var err error
		tools, err = toolCalls.items(dst.Id)
		if err != nil {
			dst.Error = responsesUpstreamError(err.Error())
		} else if finishReason == "tool_calls" && len(tools) == 0 {
			dst.Error = responsesUpstreamError(responsesMissingToolCallMessage)
		}
	}
	if dst.Error != nil {
		dst.Status = "failed"
	}
	itemStatus := dst.Status
	if itemStatus == "failed" {
		itemStatus = "incomplete"
	}
	var text, reasoning string
	if msg.Content != nil {
		text = msg.Content.ExtractText()
	}
	if msg.ReasoningContent != nil {
		reasoning = msg.ReasoningContent.ExtractText()
	}
	if reasoning != "" {
		reasoningStatus := itemStatus
		if text != "" {
			reasoningStatus = "completed"
		}
		dst.Output = append(dst.Output, e.reasoningTextKind().item(dst.Id, len(dst.Output), reasoningStatus, reasoning))
	}
	if text != "" {
		item := responsesOutputText.item(dst.Id, len(dst.Output), itemStatus, text)
		if len(tools) > 0 {
			item.Phase = "commentary"
		}
		dst.Output = append(dst.Output, item)
	}
	for _, item := range tools {
		item.ID = responsesItemID("fc", dst.Id, len(dst.Output))
		dst.Output = append(dst.Output, item)
	}
}

// convertResponsesUsage maps Chat Completions usage onto the Responses API usage
// shape (input_tokens / output_tokens / total_tokens plus token details).
func convertResponsesUsage(u *openai.Usage) *openai.ResponsesUsage {
	if u == nil {
		return nil
	}
	usage := &openai.ResponsesUsage{
		InputTokens:  u.PromptTokens,
		OutputTokens: u.CompletionTokens,
		TotalTokens:  u.TotalTokens,
	}
	if d := u.PromptTokensDetails; d != nil {
		details := &openai.ResponsesInputTokenDetails{}
		hasInfo := false
		if d.CachedTokens != nil {
			details.CachedTokens = d.CachedTokens
			hasInfo = true
		}
		if d.CacheWriteTokens != nil {
			details.CacheWriteTokens = d.CacheWriteTokens
			hasInfo = true
		}
		if hasInfo {
			usage.InputTokensDetails = details
		}
	}
	if d := u.CompletionTokensDetails; d != nil && d.ReasoningTokens != nil {
		usage.OutputTokensDetails = &openai.ResponsesOutputTokenDetails{
			ReasoningTokens: d.ReasoningTokens,
		}
	}
	return usage
}
