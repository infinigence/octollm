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
					Content: openai.MessageContentString(msg.Content.ExtractText()),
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
							url := ""
							if b.Source.Type == "base64" && len(b.Source.Data) > 0 {
								mediaType := "image/jpeg"
								if b.Source.MediaType != "" {
									mediaType = b.Source.MediaType
								}
								var dataStr string
								if err := json.Unmarshal(b.Source.Data, &dataStr); err == nil {
									url = fmt.Sprintf("data:%s;base64,%s", mediaType, dataStr)
								}
							} else if b.Source.Type == "url" {
								url = b.Source.Url
							}
							contentParts = append(contentParts, &openai.MessageContentItem{
								Type: "image_url",
								ImageURL: &openai.MessageContentItemImageURL{
									URL: url,
								},
							})
						}
					case *anthropic.ToolResultBlockParam:
						// Tool result should be converted to tool message
						if b.ToolUseID != "" {
							resultText := ""
							if b.Content != nil {
								resultText = b.Content.ExtractText()
							}
							messages = append(messages, &openai.Message{
								Role:       anthropic.MessageParamRoleTool,
								Content:    openai.MessageContentString(resultText),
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
					case *anthropic.ToolUseBlockParam:
						var compacted bytes.Buffer
						if err := json.Compact(&compacted, b.Input); err != nil {
							return nil, fmt.Errorf("failed to compact tool use input: %w", err)
						}
						toolCalls = append(toolCalls, &openai.MessageToolCall{
							ID:    b.ID,
							Index: toolCallIndex,
							Type:  "function",
							Function: &openai.ToolCallFunction{
								Name:      b.Name,
								Arguments: compacted.String(),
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
				if thinking := msg.ReasoningContent.ExtractText(); thinking != "" {
					claudeResp.Content = append(claudeResp.Content, &anthropic.ThinkingBlockParam{
						Type:      "thinking",
						Thinking:  thinking,
						Signature: "",
					})
				}
			}
			// Content
			if msg.Content != nil {
				text := msg.Content.ExtractText()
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
				// Arguments is opaque upstream text and can be empty or truncated
				// (e.g. a tool call cut off by max_tokens). It is emitted verbatim as
				// the tool_use input, so invalid JSON would fail the whole response
				// marshal below; fall back to an empty object instead.
				input := json.RawMessage(toolCall.Function.Arguments)
				if !json.Valid(input) {
					input = json.RawMessage("{}")
				}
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
						deltaContent = choice.Delta.Content.ExtractText()
					}
					if choice.Delta.ReasoningContent != nil {
						reasoningContent = choice.Delta.ReasoningContent.ExtractText()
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
