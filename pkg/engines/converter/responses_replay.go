package converter

import (
	"strings"

	"github.com/infinigence/octollm/pkg/types/openai"
)

// ResponsesToChatMessages replays Responses input as Chat messages. The rule
// engine uses the same grouping to compute message hashes before conversion.
func ResponsesToChatMessages(req *openai.ResponsesRequest, replay ResponsesReasoningReplay) []*openai.Message {
	if req == nil {
		return nil
	}
	var messages []*openai.Message
	if req.Instructions != "" {
		messages = append(messages, &openai.Message{
			Role: "system", Content: openai.MessageContentString(req.Instructions),
		})
	}
	switch input := req.Input.(type) {
	case openai.ResponsesInputString:
		return append(messages, &openai.Message{Role: "user", Content: openai.MessageContentString(input)})
	case openai.ResponsesInputItemArray:
		return replayResponsesItems(messages, input, replay)
	}
	return messages
}

func replayResponsesItems(messages []*openai.Message, items openai.ResponsesInputItemArray, replay ResponsesReasoningReplay) []*openai.Message {
	var pendingReasoning strings.Builder
	var assistant *openai.Message
	var assistantPhase string
	toolCallIndex := 0

	attachReasoning := func() {
		if assistant != nil && pendingReasoning.Len() > 0 {
			text := pendingReasoning.String()
			if assistant.ReasoningContent != nil {
				text = assistant.ReasoningContent.ExtractText() + text
			}
			assistant.ReasoningContent = openai.MessageContentString(text)
		}
		pendingReasoning.Reset()
	}
	endTurn := func() {
		attachReasoning()
		assistant = nil
		assistantPhase = ""
	}

	for _, item := range items {
		switch it := item.(type) {
		case *openai.ResponsesInputReasoning:
			if replay != ResponsesReasoningReplayOff {
				pendingReasoning.WriteString(it.ExtractText())
			}
		case *openai.ResponsesInputMessage:
			if it == nil {
				continue
			}
			msg := convertResponsesInputMessage(it)
			if it.Role != "assistant" {
				endTurn()
				if msg != nil {
					messages = append(messages, msg)
				}
				continue
			}
			if msg == nil {
				continue
			}
			// A stream can yield more commentary and reasoning before the final
			// message or tool calls in the same assistant turn.
			if assistantPhase == "commentary" && len(assistant.ToolCalls) == 0 {
				assistant.Content = append(chatContentParts(assistant.Content), chatContentParts(msg.Content)...)
			} else {
				assistant = msg
				messages = append(messages, assistant)
			}
			assistantPhase = it.Phase
			attachReasoning()
		case *openai.ResponsesInputFunctionCall:
			if it == nil {
				continue
			}
			if assistant == nil || assistantPhase == "final_answer" {
				assistant = &openai.Message{Role: "assistant"}
				assistantPhase = ""
				messages = append(messages, assistant)
			}
			assistant.ToolCalls = append(assistant.ToolCalls, &openai.MessageToolCall{
				ID: it.CallID, Type: "function", Index: toolCallIndex,
				Function: &openai.ToolCallFunction{Name: it.Name, Arguments: it.Arguments},
			})
			toolCallIndex++
			attachReasoning()
		case *openai.ResponsesInputFunctionCallOutput:
			if it == nil {
				continue
			}
			endTurn()
			messages = append(messages, &openai.Message{
				Role:       "tool",
				ToolCallID: it.CallID,
				Content:    openai.MessageContentString(it.ExtractText()),
			})
		}
	}
	endTurn()

	if replay == ResponsesReasoningReplayRequiredForTools {
		// Backfill only after trailing reasoning has had a chance to attach.
		for _, msg := range messages {
			if len(msg.ToolCalls) > 0 && (msg.ReasoningContent == nil || strings.TrimSpace(msg.ReasoningContent.ExtractText()) == "") {
				msg.ReasoningContent = openai.MessageContentString("tool call")
			}
		}
	}
	return messages
}

func chatContentParts(content openai.MessageContent) openai.MessageContentArray {
	switch v := content.(type) {
	case openai.MessageContentString:
		return openai.MessageContentArray{{Type: "text", Text: string(v)}}
	case openai.MessageContentArray:
		return v
	default:
		return nil
	}
}
