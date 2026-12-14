package converter

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/infinigence/octollm/pkg/octollm"
	"github.com/infinigence/octollm/pkg/types/anthropic"
	"github.com/infinigence/octollm/pkg/types/openai"
)

type ChatCompletionToClaudeMessages struct {
	next octollm.Engine // the engine that can handle ChatCompletions requests
}

var _ octollm.Engine = (*ChatCompletionToClaudeMessages)(nil)

func NewChatCompletionToClaudeMessages(next octollm.Engine) *ChatCompletionToClaudeMessages {
	return &ChatCompletionToClaudeMessages{next: next}
}

func (e *ChatCompletionToClaudeMessages) Process(req *octollm.Request) (*octollm.Response, error) {
	slog.InfoContext(req.Context(), "converting request body to ChatCompletions format from ClaudeMessages")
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
		newStream, err := e.convertStreamResponse(req, resp.Stream)
		if err != nil {
			resp.Stream.Close()
			return nil, fmt.Errorf("failed to convert stream response body: %w", err)
		}
		resp.Stream = newStream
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

func (e *ChatCompletionToClaudeMessages) convertRequestBody(ctx context.Context, srcBody *octollm.UnifiedBody) (*octollm.UnifiedBody, error) {
	// Parse Input as Anthropic Request
	anthropicReq, err := srcBody.Parsed()
	if err != nil {
		return nil, fmt.Errorf("failed to parse request body: %w", err)
	}

	src, ok := anthropicReq.(*anthropic.ClaudeMessagesRequest)
	if !ok {
		return nil, fmt.Errorf("parsed body is not *anthropic.ClaudeMessagesRequest, got %T", anthropicReq)
	}

	dst := &openai.ChatCompletionRequest{}

	// Stream
	if src.Stream != nil {
		dst.Stream = src.Stream
	}

	if src.Thinking != nil && src.Thinking.Type != "" {
		dst.Thinking = &openai.Thinking{
			Type: src.Thinking.Type,
		}
	}

	if src.OutputConfig != nil && src.OutputConfig.Effort != nil {
		dst.ReasoningEffort = src.OutputConfig.Effort
	}

	// Structured outputs. Anthropic's format carries no schema name, but chat
	// completions requires one, so a fixed placeholder name is used.
	if src.OutputConfig != nil && src.OutputConfig.Format != nil && src.OutputConfig.Format.Type == "json_schema" {
		dst.ResponseFormat = &openai.ResponseFormat{
			Type: "json_schema",
			JSONSchema: &openai.ResponseFormatJSONSchema{
				Name:   "output",
				Schema: src.OutputConfig.Format.Schema,
			},
		}
	}

	// Model
	dst.Model = src.Model

	// MaxTokens
	if src.MaxTokens > 0 {
		maxTokens := int(src.MaxTokens)
		dst.MaxTokens = &maxTokens
	}

	// Temperature
	if src.Temperature != nil {
		dst.Temperature = src.Temperature
	}

	// TopP
	if src.TopP != nil {
		dst.TopP = src.TopP
	}

	// TopK
	if src.TopK != nil {
		topK := int(*src.TopK)
		dst.TopK = &topK
	}

	// Stop Sequences
	if len(src.StopSequences) > 0 {
		dst.Stop = openai.StopArray(src.StopSequences)
	}

	// Convert System Prompt to Messages
	var messages []*openai.Message
	if src.System != nil {
		switch sys := src.System.(type) {
		case anthropic.SystemString:
			messages = append(messages, &openai.Message{
				Role:    anthropic.MessageParamRoleSystem,
				Content: openai.MessageContentString(sys),
			})
		case anthropic.SystemBlocks:
			for i, block := range sys {
				if i == 0 && strings.HasPrefix(block.Text, "x-anthropic-billing-header:") {
					continue
				}
				messages = append(messages, &openai.Message{
					Role:    anthropic.MessageParamRoleSystem,
					Content: openai.MessageContentString(block.Text),
				})
			}
		}
	}

	// Convert Messages
	for _, msg := range src.Messages {
		if msg == nil {
			continue
		}
		role := msg.Role
		if role == anthropic.MessageParamRoleSystem {
			// Not part of the Anthropic spec, but some clients put system prompts in
			// `messages`; keep them in place rather than dropping them.
			if msg.Content != nil {
				messages = append(messages, &openai.Message{
					Role:    anthropic.MessageParamRoleSystem,
					Content: openai.MessageContentString(anthropicContentText(msg.Content)),
				})
			}
		} else if role == anthropic.MessageParamRoleUser {
			var contentParts []*openai.MessageContentItem
			switch content := msg.Content.(type) {
			case anthropic.MessageContentString:
				contentParts = append(contentParts, &openai.MessageContentItem{
					Type: anthropic.MessageContentTextType,
					Text: string(content),
				})
			case anthropic.MessageContentBlockArray:
				for _, block := range content {
					switch b := block.(type) {
					case *anthropic.TextBlockParam:
						contentParts = append(contentParts, &openai.MessageContentItem{
							Type: anthropic.MessageContentTextType,
							Text: b.Text,
						})
					case *anthropic.ImageBlockParam:
						if b.Source != nil {
							if part := openaiImagePart(b.Source); part != nil {
								contentParts = append(contentParts, part)
							}
						}
					case *anthropic.ToolResultBlockParam:
						// Tool result should be converted to tool message
						if b.ToolUseID != "" {
							messages = append(messages, &openai.Message{
								Role:       anthropic.MessageParamRoleTool,
								Content:    toolResultContent(b.Content),
								ToolCallID: b.ToolUseID,
							})
						}
					}
				}
			}

			if len(contentParts) > 0 {
				messages = append(messages, &openai.Message{
					Role:    anthropic.MessageParamRoleUser,
					Content: openai.MessageContentArray(contentParts),
				})
			}

		} else if role == anthropic.MessageParamRoleAssistant {
			var contentParts []*openai.MessageContentItem
			var toolCalls []*openai.MessageToolCall
			// Thinking is replayed as reasoning_content so a backend that reasons
			// over prior turns sees what it concluded instead of just the answer.
			var thinkingParts []string
			toolCallIndex := 0

			switch content := msg.Content.(type) {
			case anthropic.MessageContentString:
				contentParts = append(contentParts, &openai.MessageContentItem{
					Type: anthropic.MessageContentTextType,
					Text: string(content),
				})
			case anthropic.MessageContentBlockArray:
				for _, block := range content {
					switch b := block.(type) {
					case *anthropic.TextBlockParam:
						contentParts = append(contentParts, &openai.MessageContentItem{
							Type: anthropic.MessageContentTextType,
							Text: b.Text,
						})
					case *anthropic.ThinkingBlockParam:
						// redacted_thinking carries encrypted data with no readable
						// text, so only plain thinking blocks contribute.
						if b != nil && b.Thinking != "" {
							thinkingParts = append(thinkingParts, b.Thinking)
						}
					case *anthropic.ToolUseBlockParam:
						toolCalls = append(toolCalls, &openai.MessageToolCall{
							ID:    b.ID,
							Index: toolCallIndex,
							Type:  "function",
							Function: &openai.ToolCallFunction{
								Name:      b.Name,
								Arguments: string(toolInputObject(b.Input, true)),
							},
						})
						toolCallIndex++
					}
				}
			}

			assistantMsg := &openai.Message{
				Role: anthropic.MessageParamRoleAssistant,
			}
			if len(contentParts) > 0 {
				assistantMsg.Content = openai.MessageContentArray(contentParts)
			}
			if len(toolCalls) > 0 {
				assistantMsg.ToolCalls = toolCalls
			}
			if len(thinkingParts) > 0 {
				assistantMsg.ReasoningContent = openai.MessageContentString(strings.Join(thinkingParts, "\n"))
			}
			// A turn that carried nothing convertible (only redacted_thinking, or
			// an empty content array) has nothing to say to the backend, and an
			// assistant message with no content and no tool_calls is rejected by
			// strict upstreams, so drop it rather than emit a bare role.
			if assistantMsg.Content == nil && len(assistantMsg.ToolCalls) == 0 && assistantMsg.ReasoningContent == nil {
				continue
			}
			messages = append(messages, assistantMsg)
		}
	}
	dst.Messages = messages

	// Convert Tools
	for _, tool := range src.Tools {
		if tool == nil || tool.Name == "" {
			continue
		}
		// Anthropic-defined tools (web_search_20250305, code_execution_*, ...) carry
		// a versioned type and are run by the Anthropic server, which a
		// chat/completions backend cannot do; only client tools become functions.
		if tool.Type != "" && tool.Type != "custom" {
			continue
		}
		dst.Tools = append(dst.Tools, &openai.Tool{
			Type: "function",
			Function: &openai.ToolFunction{
				Name:        &tool.Name,
				Description: &tool.Description,
				Parameters:  tool.InputSchema,
			},
		})
	}

	// Convert ToolChoice
	if src.ToolChoice != nil {
		switch src.ToolChoice.Type {
		case "none":
			dst.ToolChoice = openai.ToolChoiceString("none")
		case "auto":
			dst.ToolChoice = openai.ToolChoiceString("auto")
		case "any":
			dst.ToolChoice = openai.ToolChoiceString("required")
		case "tool":
			if src.ToolChoice.Name != nil {
				dst.ToolChoice = openai.ToolChoiceObject{
					Type: "function",
					Function: &openai.ToolChoiceFunction{
						Name: *src.ToolChoice.Name,
					},
				}
			}
		}
	}

	// Convert to UnifiedBody
	newBody := octollm.NewBodyFromParsed(dst, &octollm.JSONParser[openai.ChatCompletionRequest]{})

	return newBody, nil
}

func (e *ChatCompletionToClaudeMessages) convertNonStreamResponseBody(ctx context.Context, srcBody *octollm.UnifiedBody) (*octollm.UnifiedBody, error) {
	// Parse Input as OpenAI Response
	parsed, err := srcBody.Parsed()
	if err != nil {
		return nil, fmt.Errorf("failed to parse response body: %w", err)
	}
	srcBody.Close()

	openaiResp, ok := parsed.(*openai.ChatCompletionResponse)
	if !ok {
		return nil, fmt.Errorf("parsed body is not *openai.ChatCompletionResponse, got %T", parsed)
	}

	// Construct Claude Response
	claudeResp := &anthropic.ClaudeMessagesResponse{
		ID:    openaiResp.ID,
		Type:  "message",
		Role:  "assistant",
		Model: openaiResp.Model,
	}

	// Usage
	claudeResp.Usage = convertUsage(openaiResp.Usage)

	// Choices
	if len(openaiResp.Choices) > 0 {
		choice := openaiResp.Choices[0]
		// Finish Reason
		claudeResp.StopReason = e.mapFinishReason(choice.FinishReason)

		msg := choice.Message
		if msg != nil {
			// An explicit reasoning_content: null parses to an empty but non-nil
			// content, so gate on the extracted text: a non-thinking response must
			// not grow an empty thinking block.
			if msg.ReasoningContent != nil {
				if thinking := openaiContentText(msg.ReasoningContent); thinking != "" {
					claudeResp.Content = append(claudeResp.Content, &anthropic.ThinkingBlockParam{
						Type:      "thinking",
						Thinking:  thinking,
						Signature: "",
					})
				}
			}
			// Content
			if msg.Content != nil {
				text := openaiContentText(msg.Content)
				if text != "" {
					claudeResp.Content = append(claudeResp.Content, &anthropic.TextBlockParam{
						Type: "text",
						Text: text,
					})
				}
			}

			// Tool Calls
			for _, toolCall := range msg.ToolCalls {
				if toolCall.Function == nil {
					continue
				}
				// Arguments is opaque upstream text and can be empty, truncated
				// (e.g. a tool call cut off by max_tokens) or not an object
				// ("null" from some backends). It is emitted as the tool_use
				// input, so anything unusable becomes an empty object.
				input := toolInputObject(json.RawMessage(toolCall.Function.Arguments), false)
				claudeResp.Content = append(claudeResp.Content, &anthropic.ToolUseBlockParam{
					Type:  "tool_use",
					ID:    toolCall.ID,
					Name:  toolCall.Function.Name,
					Input: input,
				})
			}
		}
	}

	// Marshal Claude Response
	claudeBytes, err := json.Marshal(claudeResp)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal claude response: %w", err)
	}

	newBody := octollm.NewBodyFromBytes(claudeBytes, &octollm.JSONParser[anthropic.ClaudeMessagesResponse]{})

	return newBody, nil
}

func (e *ChatCompletionToClaudeMessages) convertStreamResponse(req *octollm.Request, src *octollm.StreamChan) (*octollm.StreamChan, error) {
	inCh := src.Chan()
	outCh := make(chan *octollm.StreamChunk)
	ctx, cancel := context.WithCancel(req.Context())

	intPtr := func(i int) *int { return &i }

	octollm.SafeGo(req, func() {
		defer close(outCh)
		defer src.Close()
		defer cancel()

		started := false
		msgID := ""
		model := ""
		currentBlockIndex := -1 // Start at -1, will increment to 0 for first block

		// Track current block state
		type blockType int
		const (
			blockTypeNone blockType = iota
			blockTypeThinking
			blockTypeText
			blockTypeTool
		)
		currentBlockType := blockTypeNone
		currentToolCallIndex := -1 // Track which OpenAI tool call index is in current block

		var pendingFinishReason *string
		var pendingUsage *openai.Usage

		for chunk := range inCh {
			if ctx.Err() != nil {
				break
			}

			// Parse Chunk
			parsed, err := chunk.Body.Parsed()
			if err != nil {
				if !errors.Is(err, octollm.ErrStreamDone) {
					slog.ErrorContext(ctx, fmt.Sprintf("failed to parse stream chunk: %v", err))
					continue
				}

				// [DONE]

				// The loop stops reading here, so release the producer before the
				// terminal events go downstream: forwarding them first lets the
				// consumer finish the response and cancel ctx, which would cut the
				// drain short. See [octollm.StreamChan.DrainRemaining].
				drainCtx, cancelDrain := context.WithTimeout(context.WithoutCancel(ctx), octollm.DefaultDrainTimeout)
				src.DrainRemaining(drainCtx)
				cancelDrain()

				// Send content_block_stop for current block if one exists
				if currentBlockType != blockTypeNone {
					blockStop := &anthropic.ClaudeMessagesStreamEvent{
						Type:  "content_block_stop",
						Index: intPtr(currentBlockIndex),
					}
					if err := e.sendEvent(ctx, outCh, blockStop); err != nil {
						slog.ErrorContext(ctx, fmt.Sprintf("failed to send content_block_stop event: %v", err))
						break
					}
					currentBlockType = blockTypeNone
				}

				// When we have both finish_reason and usage, send message_delta and message_stop
				if pendingFinishReason != nil {
					mappedFr := e.mapFinishReason(*pendingFinishReason)
					msgDelta := &anthropic.ClaudeMessagesStreamEvent{
						Type: "message_delta",
						Delta: &anthropic.DeltaUnion{
							MessageDelta: anthropic.MessageDelta{
								StopReason: &mappedFr,
							},
						},
					}

					msgDelta.Usage = convertUsage(pendingUsage)
					if err := e.sendEvent(ctx, outCh, msgDelta); err != nil {
						slog.ErrorContext(ctx, fmt.Sprintf("failed to send message_delta event: %v", err))
						break
					}
					pendingFinishReason = nil
				}

				// Send message_stop
				msgStop := &anthropic.ClaudeMessagesStreamEvent{
					Type: "message_stop",
				}
				if err := e.sendEvent(ctx, outCh, msgStop); err != nil {
					slog.ErrorContext(ctx, fmt.Sprintf("failed to send message_stop event: %v", err))
				}
				break
			}

			openaiChunk, ok := parsed.(*openai.ChatCompletionStreamChunk)
			if !ok {
				slog.ErrorContext(ctx, fmt.Sprintf("parsed stream chunk is not *openai.ChatCompletionStreamResponse, got %T", parsed))
				continue
			}

			if !started {
				msgID = openaiChunk.ID
				model = openaiChunk.Model
				// Send message_start
				zeroInput, zeroOutput := int64(0), int64(0)
				msgStart := &anthropic.ClaudeMessagesStreamEvent{
					Type: "message_start",
					Message: &anthropic.ClaudeMessagesResponse{
						ID:      msgID,
						Type:    "message",
						Role:    "assistant",
						Model:   model,
						Content: anthropic.MessageContentBlockArray{},
						Usage:   &anthropic.Usage{InputTokens: &zeroInput, OutputTokens: &zeroOutput}, // Placeholder
					},
				}
				if err := e.sendEvent(ctx, outCh, msgStart); err != nil {
					slog.ErrorContext(ctx, fmt.Sprintf("failed to send message_start event: %v", err))
					continue
				}
				started = true
			}

			// Extract Delta
			var deltaContent string
			var reasoningContent string
			var toolCalls []*openai.MessageToolCall

			if len(openaiChunk.Choices) > 0 {
				choice := openaiChunk.Choices[0]
				if choice.Delta != nil {
					if choice.Delta.Content != nil {
						deltaContent = openaiContentText(choice.Delta.Content)
					}
					if choice.Delta.ReasoningContent != nil {
						reasoningContent = openaiContentText(choice.Delta.ReasoningContent)
					}
					toolCalls = choice.Delta.ToolCalls
				}
				if finishReason := choice.FinishReason; finishReason != "" {
					pendingFinishReason = &choice.FinishReason
				}
			}

			// Check if this chunk has usage info
			if openaiChunk.Usage != nil {
				pendingUsage = openaiChunk.Usage
			}

			// Handle reasoning content (thinking)
			if reasoningContent != "" {
				// Check if we need to start a new block
				needNewBlock := false
				switch currentBlockType {
				case blockTypeNone:
					needNewBlock = true
				case blockTypeText:
					needNewBlock = true
				case blockTypeTool:
					needNewBlock = true
				}

				if needNewBlock {
					// Close previous block if exists
					if currentBlockType != blockTypeNone {
						blockStop := &anthropic.ClaudeMessagesStreamEvent{
							Type:  "content_block_stop",
							Index: intPtr(currentBlockIndex),
						}
						if err := e.sendEvent(ctx, outCh, blockStop); err != nil {
							slog.ErrorContext(ctx, fmt.Sprintf("failed to send content_block_stop event: %v", err))
							continue
						}
					}

					// Create new thinking block
					currentBlockIndex++

					// Start thinking block
					blockStart := &anthropic.ClaudeMessagesStreamEvent{
						Type:  "content_block_start",
						Index: &currentBlockIndex,
						ContentBlock: &anthropic.ThinkingBlockParam{
							Type:      "thinking",
							Thinking:  "",
							Signature: "",
						},
					}
					if err := e.sendEvent(ctx, outCh, blockStart); err != nil {
						slog.ErrorContext(ctx, fmt.Sprintf("failed to send content_block_start event: %v", err))
						continue
					}
					currentBlockType = blockTypeThinking
				}

				// Send thinking delta
				deltaEvent := &anthropic.ClaudeMessagesStreamEvent{
					Type:  "content_block_delta",
					Index: intPtr(currentBlockIndex),
					Delta: &anthropic.DeltaUnion{
						ContentBlockDelta: anthropic.ContentBlockDelta{
							Type:     "thinking_delta",
							Thinking: &reasoningContent,
						},
					},
				}

				if err := e.sendEvent(ctx, outCh, deltaEvent); err != nil {
					slog.ErrorContext(ctx, fmt.Sprintf("failed to send content_block_delta event: %v", err))
					continue
				}
			}

			// Handle text content
			if deltaContent != "" {
				// Check if we need to start a new block
				needNewBlock := false
				switch currentBlockType {
				case blockTypeNone:
					needNewBlock = true
				case blockTypeThinking:
					needNewBlock = true
				case blockTypeTool:
					needNewBlock = true
				}

				if needNewBlock {
					// Close previous block if exists
					if currentBlockType != blockTypeNone {
						blockStop := &anthropic.ClaudeMessagesStreamEvent{
							Type:  "content_block_stop",
							Index: intPtr(currentBlockIndex),
						}
						if err := e.sendEvent(ctx, outCh, blockStop); err != nil {
							slog.ErrorContext(ctx, fmt.Sprintf("failed to send content_block_stop event: %v", err))
							continue
						}
					}

					// Create new text block
					currentBlockIndex++

					// Start text block
					blockStart := &anthropic.ClaudeMessagesStreamEvent{
						Type:  "content_block_start",
						Index: intPtr(currentBlockIndex),
						ContentBlock: &anthropic.TextBlockParam{
							Type: "text",
							Text: "",
						},
					}
					if err := e.sendEvent(ctx, outCh, blockStart); err != nil {
						slog.ErrorContext(ctx, fmt.Sprintf("failed to send content_block_start for text event: %v", err))
						continue
					}
					currentBlockType = blockTypeText
				}

				// Send text delta
				deltaEvent := &anthropic.ClaudeMessagesStreamEvent{
					Type:  "content_block_delta",
					Index: intPtr(currentBlockIndex),
					Delta: &anthropic.DeltaUnion{
						ContentBlockDelta: anthropic.ContentBlockDelta{
							Type: "text_delta",
							Text: &deltaContent,
						},
					},
				}

				if err := e.sendEvent(ctx, outCh, deltaEvent); err != nil {
					slog.ErrorContext(ctx, fmt.Sprintf("failed to send content_block_delta event: %v", err))
					continue
				}
			}

			// Handle tool calls
			if len(toolCalls) > 0 {
				for _, toolCall := range toolCalls {
					// Check if we need to start a new block
					needNewBlock := false
					switch currentBlockType {
					case blockTypeNone:
						needNewBlock = true
					case blockTypeThinking:
						needNewBlock = true
					case blockTypeText:
						needNewBlock = true
					case blockTypeTool:
						if currentToolCallIndex != toolCall.Index {
							needNewBlock = true
						}
					}

					if needNewBlock {
						// Close previous block if exists
						if currentBlockType != blockTypeNone {
							blockStop := &anthropic.ClaudeMessagesStreamEvent{
								Type:  "content_block_stop",
								Index: intPtr(currentBlockIndex),
							}
							if err := e.sendEvent(ctx, outCh, blockStop); err != nil {
								slog.ErrorContext(ctx, fmt.Sprintf("failed to send content_block_stop event: %v", err))
								continue
							}
						}

						// Create new block for this tool call
						currentBlockIndex++

						// Start tool_use block
						blockStart := &anthropic.ClaudeMessagesStreamEvent{
							Type:  "content_block_start",
							Index: intPtr(currentBlockIndex),
							ContentBlock: &anthropic.ToolUseBlockParam{
								Type:  "tool_use",
								ID:    toolCall.ID,
								Name:  toolCall.Function.Name,
								Input: json.RawMessage("{}"),
							},
						}
						if err := e.sendEvent(ctx, outCh, blockStart); err != nil {
							slog.ErrorContext(ctx, fmt.Sprintf("failed to send content_block_start for tool_use event: %v", err))
							continue
						}
						currentBlockType = blockTypeTool
						currentToolCallIndex = toolCall.Index
					}

					// Send input_json_delta for tool call arguments
					if toolCall.Function != nil && toolCall.Function.Arguments != "" {
						deltaEvent := &anthropic.ClaudeMessagesStreamEvent{
							Type:  "content_block_delta",
							Index: intPtr(currentBlockIndex),
							Delta: &anthropic.DeltaUnion{
								ContentBlockDelta: anthropic.ContentBlockDelta{
									Type:        "input_json_delta",
									PartialJSON: &toolCall.Function.Arguments,
								},
							},
						}

						if err := e.sendEvent(ctx, outCh, deltaEvent); err != nil {
							slog.ErrorContext(ctx, fmt.Sprintf("failed to send input_json_delta event: %v", err))
							continue
						}
					}
				}
			}
		}
	})

	newStream := octollm.NewStreamChan(outCh, cancel)
	return newStream, nil
}

func (e *ChatCompletionToClaudeMessages) sendEvent(ctx context.Context, ch chan<- *octollm.StreamChunk, event *anthropic.ClaudeMessagesStreamEvent) error {
	bytes, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("failed to marshal claude stream event: %w", err)
	}
	body := octollm.NewBodyFromBytes(bytes, &octollm.JSONParser[anthropic.ClaudeMessagesStreamEvent]{})
	select {
	case ch <- &octollm.StreamChunk{Body: body, Metadata: map[string]string{"event": event.Type}}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// convertUsage maps an OpenAI usage object onto Anthropic usage accounting.
//
// Anthropic reports cache reads and cache writes separately from input tokens, so
// both are subtracted out of prompt_tokens. cache_read_input_tokens is emitted
// whenever the upstream reported prompt_tokens_details at all: an explicit zero is
// a real cache accounting of "nothing hit the cache" and must survive the
// conversion, while an absent prompt_tokens_details means the upstream reported no
// cache info to relay.
//
// cache_write_tokens maps onto the aggregate cache_creation_input_tokens only. The
// OpenAI side carries no cache TTL, so the cache_creation 5m/1h breakdown is left
// unset rather than guessed at.
func convertUsage(u *openai.Usage) *anthropic.Usage {
	if u == nil {
		return nil
	}
	details := u.PromptTokensDetails
	cached := int64(0)
	if details != nil && details.CachedTokens != nil {
		cached = int64(*details.CachedTokens)
	}
	var cacheWrite *int64
	if details != nil && details.CacheWriteTokens != nil {
		v := int64(*details.CacheWriteTokens)
		cacheWrite = &v
	}
	// prompt_tokens is the grand total, so reads plus writes exceeding it would
	// make input_tokens negative; clamp instead.
	inputTokens := int64(u.PromptTokens) - cached
	if cacheWrite != nil {
		inputTokens -= *cacheWrite
	}
	inputTokens = max(inputTokens, 0)
	outputTokens := int64(u.CompletionTokens)
	usage := &anthropic.Usage{
		InputTokens:              &inputTokens,
		OutputTokens:             &outputTokens,
		CacheCreationInputTokens: cacheWrite,
	}
	if details != nil {
		usage.CacheReadInputTokens = &cached
	}
	return usage
}

func (e *ChatCompletionToClaudeMessages) mapFinishReason(fr string) string {
	switch fr {
	case "stop":
		return "end_turn"
	case "length":
		return "max_tokens"
	case "tool_calls":
		return "tool_use"
	default:
		return fr // Fallback
	}
}

// openaiImagePart converts an Anthropic image source into a chat/completions
// image_url part. It returns nil when the source carries no usable image: an
// image_url part with an empty URL is rejected by most backends, so emitting
// nothing beats emitting a broken part.
func openaiImagePart(src *anthropic.MessageContentSource) *openai.MessageContentItem {
	if src == nil {
		return nil
	}
	var url string
	switch src.Type {
	case "base64":
		if len(src.Data) == 0 {
			return nil
		}
		var data string
		if err := json.Unmarshal(src.Data, &data); err != nil || data == "" {
			return nil
		}
		mediaType := src.MediaType
		if mediaType == "" {
			mediaType = "image/jpeg"
		}
		url = fmt.Sprintf("data:%s;base64,%s", mediaType, data)
	case "url":
		url = src.Url
	}
	if url == "" {
		return nil
	}
	return &openai.MessageContentItem{
		Type:     "image_url",
		ImageURL: &openai.MessageContentItemImageURL{URL: url},
	}
}

// toolResultContent converts an Anthropic tool_result content into the content
// of a chat/completions `tool` message.
//
// Text blocks and images both stay on the tool message: the message content is
// a plain string when the result is text only, and a multipart array otherwise,
// with the text parts first and every image part after them. A result that
// carries nothing convertible yields an empty string, which is what a result
// with no content produced before.
func toolResultContent(content anthropic.MessageContent) openai.MessageContent {
	var blocks anthropic.MessageContentBlockArray
	switch c := content.(type) {
	case anthropic.MessageContentString:
		return openai.MessageContentString(c)
	case anthropic.MessageContentBlockArray:
		blocks = c
	case *anthropic.MessageContentBlockArray:
		if c == nil {
			return openai.MessageContentString("")
		}
		blocks = *c
	default:
		return openai.MessageContentString("")
	}

	text := anthropicContentText(blocks)
	var parts []*openai.MessageContentItem
	if text != "" {
		parts = append(parts, &openai.MessageContentItem{
			Type: anthropic.MessageContentTextType,
			Text: text,
		})
	}
	for _, block := range blocks {
		if b, ok := block.(*anthropic.ImageBlockParam); ok && b != nil {
			if part := openaiImagePart(b.Source); part != nil {
				parts = append(parts, part)
			}
		}
	}

	// A text-only result keeps the plain-string form the converter has always
	// emitted for tool messages; only a result carrying media needs the array.
	if len(parts) == 0 {
		return openai.MessageContentString("")
	}
	if len(parts) == 1 && parts[0].Type == anthropic.MessageContentTextType {
		return openai.MessageContentString(parts[0].Text)
	}
	return openai.MessageContentArray(parts)
}

// toolInputObject returns raw as a JSON object, falling back to {} when it is
// empty, not valid JSON, or valid JSON that is not an object (null, a string,
// an array). Tool arguments cross this converter in both directions and are
// objects on both wire formats, so anything else is unusable downstream: a
// truncated tool call cut off by max_tokens, or a backend parser emitting
// "null" for a no-argument tool, would otherwise reach the other side intact.
//
// compact strips whitespace from an accepted object; chat/completions
// arguments are rewritten compacted, while Anthropic tool_use input is only
// substituted, never reformatted.
func toolInputObject(raw json.RawMessage, compact bool) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return json.RawMessage("{}")
	}
	if !compact {
		return raw
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, trimmed); err != nil {
		return json.RawMessage("{}")
	}
	return json.RawMessage(buf.Bytes())
}

// anthropicContentText returns the text of an Anthropic message content.
//
// It deliberately does not use MessageContent.ExtractText: that flattens every
// block type into one string (tool_use JSON, image/document placeholders, ...),
// so it cannot tell an actual text block from a fallback rendering. Only text
// blocks contribute here; non-text blocks are not representable as plain text
// and are skipped. Text blocks are joined with a newline so adjacent blocks do
// not run together.
func anthropicContentText(content anthropic.MessageContent) string {
	switch c := content.(type) {
	case nil:
		return ""
	case anthropic.MessageContentString:
		return string(c)
	case anthropic.MessageContentBlockArray:
		return joinAnthropicTextBlocks(c)
	case *anthropic.MessageContentBlockArray:
		if c == nil {
			return ""
		}
		return joinAnthropicTextBlocks(*c)
	default:
		return ""
	}
}

func joinAnthropicTextBlocks(blocks anthropic.MessageContentBlockArray) string {
	var texts []string
	for _, block := range blocks {
		switch b := block.(type) {
		case *anthropic.TextBlockParam:
			if b != nil {
				texts = append(texts, b.Text)
			}
		case *anthropic.ImageBlockParam,
			*anthropic.DocumentBlockParam,
			*anthropic.ThinkingBlockParam,
			*anthropic.RedactedThinkingBlockParam,
			*anthropic.ToolUseBlockParam,
			*anthropic.ToolResultBlockParam,
			*anthropic.GeneralBlockParam:
			// Non-text blocks are not representable as system/tool text and must
			// be handled by their own conversion path.
		case nil:
			// Null block entry; skip it.
		default:
			// Unknown block type; skip it.
		}
	}
	return strings.Join(texts, "\n")
}

// openaiContentText returns the text of an OpenAI message content.
//
// It deliberately does not use MessageContent.ExtractText, which appends
// placeholder strings for image/video/file parts. Only text parts contribute
// here; non-text parts are skipped. Text parts are concatenated without a
// separator because streaming deltas must stay byte-accurate.
func openaiContentText(content openai.MessageContent) string {
	switch c := content.(type) {
	case nil:
		return ""
	case openai.MessageContentString:
		return string(c)
	case openai.MessageContentArray:
		var sb strings.Builder
		for _, item := range c {
			if item == nil {
				continue
			}
			switch item.Type {
			case "text":
				sb.WriteString(item.Text)
			case "image_url", "video_url", "file", "audio_url", "input_audio":
				// Non-text parts cannot be represented as text; skip them.
			default:
				// Unknown part type; skip it.
			}
		}
		return sb.String()
	default:
		return ""
	}
}
