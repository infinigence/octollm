package ruleengine

import (
	"github.com/infinigence/octollm/pkg/engines/converter"
	"github.com/infinigence/octollm/pkg/types/openai"
)

type replayedMessage struct {
	contentText       string
	firstToolCallArgs string
}

// Use the converter's grouping for features that read visible message text
// or tool arguments. Reasoning replay does not affect either field.
func replayResponsesMessages(req *openai.ResponsesRequest) []replayedMessage {
	messages := converter.ResponsesToChatMessages(req, converter.ResponsesReasoningReplayOff)
	if len(messages) == 0 {
		return nil
	}
	result := make([]replayedMessage, 0, len(messages))
	for _, msg := range messages {
		result = append(result, replayedMessage{combinedTextForChatCompletionsMessage(msg), firstToolCallArgs(msg.ToolCalls)})
	}
	return result
}

func computeResponsesMessageNHashesV2(r *openai.ResponsesRequest, n int) []string {
	if n <= 0 {
		return nil
	}
	return computeMessageNHashesV2(converter.ResponsesToChatMessages(r, converter.ResponsesReasoningReplayOff), n)
}

func computeResponsesMessage5Hashes(r *openai.ResponsesRequest) []string {
	return computeMessage5Hashes(converter.ResponsesToChatMessages(r, converter.ResponsesReasoningReplayOff))
}
