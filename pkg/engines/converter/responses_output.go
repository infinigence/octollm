package converter

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"

	"github.com/infinigence/octollm/pkg/types/openai"
)

type responsesTextKind string

const (
	responsesOutputText    responsesTextKind = "output_text"
	responsesReasoningText responsesTextKind = "reasoning_text"
	responsesSummaryText   responsesTextKind = "summary_text"
)

const responsesMissingToolCallMessage = "Chat Completions finished with tool_calls but returned no usable call"

func (e *ChatCompletionToResponses) reasoningTextKind() responsesTextKind {
	if e.options.ReasoningOutput == ResponsesReasoningOutputRaw {
		return responsesReasoningText
	}
	return responsesSummaryText
}

func responsesResponseID(id string) string {
	if id == "" {
		return "resp_" + uuid.NewString()
	}
	return id
}

func responsesItemID(prefix, responseID string, index int) string {
	return fmt.Sprintf("%s_%s_%d", prefix, responseID, index)
}

func (kind responsesTextKind) item(responseID string, index int, status, text string) *openai.ResponsesOutputItem {
	item := &openai.ResponsesOutputItem{Type: "reasoning", Status: status}
	if kind == responsesOutputText {
		item.ID = responsesItemID("msg", responseID, index)
		item.Type = "message"
		item.Role = "assistant"
	} else {
		item.ID = responsesItemID("rs", responseID, index)
	}
	if kind == responsesSummaryText {
		if text != "" {
			item.Summary = []*openai.ResponsesReasoningSummaryPart{{Type: string(kind), Text: text}}
		}
	} else if text != "" {
		item.Content = []*openai.ResponsesOutputContentItem{kind.part(text)}
	} else {
		item.Content = []*openai.ResponsesOutputContentItem{}
	}
	return item
}

func (kind responsesTextKind) part(text string) *openai.ResponsesOutputContentItem {
	part := &openai.ResponsesOutputContentItem{Type: string(kind), Text: text}
	if kind == responsesOutputText {
		part.Annotations = json.RawMessage(`[]`)
	}
	return part
}

func responsesIncompleteDetails(finishReason string) *openai.ResponsesIncompleteDetails {
	switch finishReason {
	case "length":
		return &openai.ResponsesIncompleteDetails{Reason: "max_output_tokens"}
	case "content_filter":
		return &openai.ResponsesIncompleteDetails{Reason: "content_filter"}
	}
	return nil
}

func responsesUpstreamError(message string) *openai.ResponsesError {
	return &openai.ResponsesError{Type: "server_error", Code: "server_error", Message: message}
}

// Chat can interleave fragments of several calls. Keep their identities and
// arguments until a successful finish, then emit each complete call in order.
type responsesToolCalls struct {
	calls []*responsesToolCall
	byIdx map[int]*responsesToolCall
	byID  map[string]*responsesToolCall
}

type responsesToolCall struct {
	id, name  string
	arguments strings.Builder
	index     int
	hasIndex  bool
}

func (calls *responsesToolCalls) add(delta *openai.MessageToolCall) error {
	if delta == nil {
		return nil
	}
	var name, arguments string
	if delta.Function != nil {
		name = delta.Function.Name
		arguments = delta.Function.Arguments
	}
	if delta.ID == "" && name == "" && arguments == "" {
		return nil
	}

	call := calls.byID[delta.ID]
	if delta.HasIndex() {
		if delta.Index < 0 {
			return fmt.Errorf("negative Chat tool call index %d", delta.Index)
		}
		indexed := calls.byIdx[delta.Index]
		if indexed != nil {
			if call != nil && indexed != call {
				return fmt.Errorf("conflicting Chat tool call identity at index %d", delta.Index)
			}
			call = indexed
		}
		if call == nil && len(calls.calls) == 1 {
			previous := calls.calls[0]
			if !previous.hasIndex && (delta.ID == "" || previous.id == "") {
				call = previous
			}
		}
	} else if call == nil {
		for _, existing := range calls.calls {
			if delta.ID != "" && existing.id != "" {
				continue
			}
			if name != "" && existing.name != "" && existing.name != name {
				continue
			}
			if call != nil {
				return fmt.Errorf("ambiguous Chat tool call fragment without an index")
			}
			call = existing
		}
		if call == nil && delta.ID == "" && len(calls.calls) > 0 {
			return fmt.Errorf("Chat tool call fragment has no matching index or ID")
		}
	}
	if call == nil {
		call = &responsesToolCall{}
		calls.calls = append(calls.calls, call)
	}
	if delta.HasIndex() {
		if call.hasIndex && call.index != delta.Index {
			return fmt.Errorf("Chat tool call changed index from %d to %d", call.index, delta.Index)
		}
		if calls.byIdx == nil {
			calls.byIdx = make(map[int]*responsesToolCall)
		}
		calls.byIdx[delta.Index] = call
		call.hasIndex, call.index = true, delta.Index
	}
	if delta.ID != "" {
		if call.id != "" && call.id != delta.ID {
			return fmt.Errorf("Chat tool call changed ID at index %d", call.index)
		}
		if calls.byID == nil {
			calls.byID = make(map[string]*responsesToolCall)
		}
		calls.byID[delta.ID] = call
		call.id = delta.ID
	}
	if name != "" {
		if call.name != "" && call.name != name {
			return fmt.Errorf("Chat tool call changed name at index %d", call.index)
		}
		call.name = name
	}
	call.arguments.WriteString(arguments)
	return nil
}

func (calls *responsesToolCalls) items(responseID string) ([]*openai.ResponsesOutputItem, error) {
	if len(calls.calls) == 0 {
		return nil, nil
	}
	sort.SliceStable(calls.calls, func(i, j int) bool {
		a, b := calls.calls[i], calls.calls[j]
		if a.hasIndex != b.hasIndex {
			return a.hasIndex
		}
		return a.index < b.index
	})
	items := make([]*openai.ResponsesOutputItem, 0, len(calls.calls))
	for i, call := range calls.calls {
		if strings.TrimSpace(call.name) == "" {
			return nil, fmt.Errorf("Chat tool call %d has no function name", i)
		}
		arguments := call.arguments.String()
		if arguments == "" {
			arguments = "{}"
		} else if !json.Valid([]byte(arguments)) {
			return nil, fmt.Errorf("Chat tool call %d has invalid JSON arguments", i)
		}
		id := call.id
		if id == "" {
			id = responsesItemID("call", responseID, i)
			for calls.byID[id] != nil {
				id += "_"
			}
		}
		items = append(items, &openai.ResponsesOutputItem{
			Type:      "function_call",
			Status:    "completed",
			CallID:    id,
			Name:      call.name,
			Arguments: arguments,
		})
	}
	return items, nil
}
