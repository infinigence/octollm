package openai

import (
	"encoding/json"
	"fmt"
	"strings"
)

// String formats the struct safely for logging (no sensitive data).
func (m Message) String() string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "Role: %q, ", m.Role)
	writeMsgContent := func(fieldName string, mc MessageContent) {
		switch v := mc.(type) {
		case MessageContentString:
			fmt.Fprintf(w, "%s: len(%d), ", fieldName, len(v))
		case MessageContentArray:
			fmt.Fprintf(w, "%s: [", fieldName)
			for _, item := range v {
				if item == nil {
					continue
				}
				switch item.Type {
				case "text":
					fmt.Fprintf(w, "text(len=%d), ", len(item.Text))
				case "image_url":
					if item.ImageURL == nil {
						fmt.Fprintf(w, "image_url(nil), ")
					} else {
						url := item.ImageURL.GetImageUrl()
						if obj, ok := item.ImageURL.(*MessageContentItemImageURL); ok {
							fmt.Fprintf(w, "image_url(len=%d,detail=%s), ", len(url), obj.Detail)
						} else {
							fmt.Fprintf(w, "image_url(len=%d), ", len(url))
						}
					}
				case "video_url":
					if item.VideoURL == nil {
						fmt.Fprintf(w, "video_url(nil), ")
					} else {
						fmt.Fprintf(w, "video_url(len=%d), ", len(item.VideoURL.GetVideoUrl()))
					}
				case "audio_url":
					if item.AudioURL == nil {
						fmt.Fprintf(w, "audio_url(nil), ")
					} else {
						fmt.Fprintf(w, "audio_url(len=%d), ", len(item.AudioURL.URL))
					}
				case "input_audio":
					if item.InputAudio == nil {
						fmt.Fprintf(w, "input_audio(nil), ")
					} else {
						fmt.Fprintf(w, "input_audio(len=%d,format=%s), ", len(item.InputAudio.Data), item.InputAudio.Format)
					}
				default:
					fmt.Fprintf(w, "%s, ", item.Type)
				}
			}
			w.WriteString("], ")
		}
	}
	if m.Content != nil {
		writeMsgContent("Content", m.Content)
	}
	if m.ReasoningContent != nil {
		writeMsgContent("ReasoningContent", m.ReasoningContent)
	}
	if m.Name != "" {
		fmt.Fprintf(w, "Name: %q, ", m.Name)
	}
	if len(m.ToolCalls) > 0 {
		fmt.Fprintf(w, "ToolCalls: len(%d), ", len(m.ToolCalls))
	}
	if m.ToolCallID != "" {
		fmt.Fprintf(w, "ToolCallID: %q", m.ToolCallID)
	}
	return fmt.Sprintf("(Message) {%s}", w.String())
}

func (t ToolChoiceObject) String() string {
	switch t.Type {
	case "function":
		if t.Function != nil {
			return fmt.Sprintf("function(%s)", t.Function.Name)
		}
	case "allowed_tools":
		return "allowed_tools"
	case "custom":
		if t.Custom != nil {
			return fmt.Sprintf("custom(%s)", t.Custom.Name)
		}
	}
	return t.Type
}

// String formats the struct safely for logging (no sensitive data).
func (r CompletionRequest) String() string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "  Model: %q\n", r.Model)
	if len(r.Prompt) > 0 {
		switch r.Prompt[0] {
		case '"':
			fmt.Fprintf(w, "  Prompt: len(%d)\n", len(r.Prompt))
		case '[':
			fmt.Fprintf(w, "  Prompt: array(%d)\n", len(r.Prompt))
		default:
			fmt.Fprintf(w, "  Prompt: other(%d)\n", len(r.Prompt))
		}
	}
	if r.MaxTokens != nil {
		fmt.Fprintf(w, "  MaxTokens: %d\n", *r.MaxTokens)
	}
	if r.Temperature != nil {
		fmt.Fprintf(w, "  Temperature: %.6f\n", *r.Temperature)
	}
	if r.TopP != nil {
		fmt.Fprintf(w, "  TopP: %.6f\n", *r.TopP)
	}
	if r.FrequencyPenalty != nil {
		fmt.Fprintf(w, "  FrequencyPenalty: %.6f\n", *r.FrequencyPenalty)
	}
	if r.PresencePenalty != nil {
		fmt.Fprintf(w, "  PresencePenalty: %.6f\n", *r.PresencePenalty)
	}
	if r.Stop != nil {
		fmt.Fprintf(w, "  Stop: %v\n", r.Stop)
	}
	if r.Seed != nil {
		fmt.Fprintf(w, "  Seed: %d\n", *r.Seed)
	}
	fmt.Fprintf(w, "  Stream: %t\n", r.Stream)
	if r.LogProbs != nil {
		fmt.Fprintf(w, "  LogProbs: %t\n", *r.LogProbs)
	}
	if r.N != nil {
		fmt.Fprintf(w, "  N: %d\n", *r.N)
	}
	if r.BestOf != nil {
		fmt.Fprintf(w, "  BestOf: %d\n", *r.BestOf)
	}
	if r.Echo != nil {
		fmt.Fprintf(w, "  Echo: %t\n", *r.Echo)
	}
	if len(r.LogitBias) > 0 {
		fmt.Fprintf(w, "  LogitBias: len(%d)\n", len(r.LogitBias))
	}
	return fmt.Sprintf("(CompletionRequest) {\n%s}", w.String())
}

// String formats the struct safely for logging (no sensitive data).
func (r ChatCompletionRequest) String() string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "  Model: %q\n", r.Model)
	fmt.Fprintf(w, "  Messages: len(%d)\n", len(r.Messages))
	for _, m := range r.Messages {
		if m == nil {
			continue
		}
		fmt.Fprintf(w, "    %s\n", m.String())
	}
	if r.MaxTokens != nil {
		fmt.Fprintf(w, "  MaxTokens: %d\n", *r.MaxTokens)
	}
	if r.MaxCompletionTokens != nil {
		fmt.Fprintf(w, "  MaxCompletionTokens: %d\n", *r.MaxCompletionTokens)
	}
	if r.Temperature != nil {
		fmt.Fprintf(w, "  Temperature: %.6f\n", *r.Temperature)
	}
	if r.TopP != nil {
		fmt.Fprintf(w, "  TopP: %.6f\n", *r.TopP)
	}
	if r.TopK != nil {
		fmt.Fprintf(w, "  TopK: %d\n", *r.TopK)
	}
	if r.Stop != nil {
		fmt.Fprintf(w, "  Stop: %s\n", r.Stop)
	}
	if r.Stream != nil {
		fmt.Fprintf(w, "  Stream: %t\n", *r.Stream)
	}
	if len(r.Tools) > 0 {
		fmt.Fprintf(w, "  Tools: len(%d)\n", len(r.Tools))
		for _, t := range r.Tools {
			if t == nil {
				continue
			}
			name := ""
			switch {
			case t.Function != nil && t.Function.Name != nil:
				name = *t.Function.Name
			case t.Custom != nil:
				name = t.Custom.Name
			}
			fmt.Fprintf(w, "    Tool{type=%s, name=%s}\n", t.Type, name)
		}
	}
	if r.ToolChoice != nil {
		fmt.Fprintf(w, "  ToolChoice: %s\n", r.ToolChoice)
	}
	if r.Thinking != nil {
		fmt.Fprintf(w, "  Thinking: type=%s\n", r.Thinking.Type)
	}
	if r.ReasoningEffort != nil {
		fmt.Fprintf(w, "  ReasoningEffort: %s\n", *r.ReasoningEffort)
	}
	if r.ResponseFormat != nil {
		fmt.Fprintf(w, "  ResponseFormat: type=%s\n", r.ResponseFormat.Type)
	}
	return fmt.Sprintf("(ChatCompletionRequest) {\n%s}", w.String())
}

// String formats the struct safely for logging (no sensitive data).
func (r EmbeddingRequest) String() string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "  Model: %q\n", r.Model)
	if r.Input != nil {
		switch v := r.Input.(type) {
		case EmbeddingRequestInputString:
			fmt.Fprintf(w, "  Input: string(len=%d)\n", len(v))
		case EmbeddingRequestInputStringArray:
			fmt.Fprintf(w, "  Input: array(total_len=%d)\n", v.GetDataLength())
		default:
			fmt.Fprintf(w, "  Input: other\n")
		}
	}
	if r.NormalizeEmbeddings != nil {
		fmt.Fprintf(w, "  NormalizeEmbeddings: %t\n", *r.NormalizeEmbeddings)
	}
	return fmt.Sprintf("(EmbeddingRequest) {\n%s}", w.String())
}

// usageString formats a Usage safely for logging.
func usageString(u *Usage) string {
	if u == nil {
		return ""
	}
	w := &strings.Builder{}
	fmt.Fprintf(w, "prompt=%d, completion=%d, total=%d", u.PromptTokens, u.CompletionTokens, u.TotalTokens)
	if d := u.CompletionTokensDetails; d != nil {
		if d.ReasoningTokens != nil && *d.ReasoningTokens > 0 {
			fmt.Fprintf(w, ", reasoning=%d", *d.ReasoningTokens)
		}
		if d.AudioTokens != nil && *d.AudioTokens > 0 {
			fmt.Fprintf(w, ", completion_audio=%d", *d.AudioTokens)
		}
	}
	if d := u.PromptTokensDetails; d != nil {
		if d.CachedTokens != nil && *d.CachedTokens > 0 {
			fmt.Fprintf(w, ", cached=%d", *d.CachedTokens)
		}
		if d.CacheWriteTokens != nil && *d.CacheWriteTokens > 0 {
			fmt.Fprintf(w, ", cache_write=%d", *d.CacheWriteTokens)
		}
		if d.AudioTokens != nil && *d.AudioTokens > 0 {
			fmt.Fprintf(w, ", prompt_audio=%d", *d.AudioTokens)
		}
	}
	return w.String()
}

// String formats ChatCompletionResponse safely for logging (no sensitive data).
func (r ChatCompletionResponse) String() string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "  ID: %q\n", r.ID)
	fmt.Fprintf(w, "  Model: %q\n", r.Model)
	if r.Object != "" {
		fmt.Fprintf(w, "  Object: %q\n", r.Object)
	}
	fmt.Fprintf(w, "  Created: %d\n", r.Created)
	fmt.Fprintf(w, "  Choices: len(%d)\n", len(r.Choices))
	for _, c := range r.Choices {
		if c == nil {
			continue
		}
		fmt.Fprintf(w, "    Choice{index=%d, finish_reason=%s", c.Index, c.FinishReason)
		if c.Message != nil {
			fmt.Fprintf(w, ", message=%s", c.Message.String())
		}
		w.WriteString("}\n")
	}
	if u := usageString(r.Usage); u != "" {
		fmt.Fprintf(w, "  Usage: %s\n", u)
	}
	if r.Blocked != nil {
		fmt.Fprintf(w, "  Blocked: %t\n", *r.Blocked)
	}
	if r.SystemFingerprint != nil {
		fmt.Fprintf(w, "  SystemFingerprint: %q\n", *r.SystemFingerprint)
	}
	if r.ServiceTier != nil {
		fmt.Fprintf(w, "  ServiceTier: %q\n", *r.ServiceTier)
	}
	return fmt.Sprintf("(ChatCompletionResponse) {\n%s}", w.String())
}

// String formats CompletionResponse safely for logging (no sensitive data).
func (r CompletionResponse) String() string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "  ID: %q\n", r.ID)
	fmt.Fprintf(w, "  Model: %q\n", r.Model)
	if r.Object != "" {
		fmt.Fprintf(w, "  Object: %q\n", r.Object)
	}
	fmt.Fprintf(w, "  Created: %d\n", r.Created)
	fmt.Fprintf(w, "  Choices: len(%d)\n", len(r.Choices))
	for _, c := range r.Choices {
		finish := ""
		if c.FinishReason != nil {
			finish = *c.FinishReason
		}
		fmt.Fprintf(w, "    Choice{index=%d, text_len=%d, finish_reason=%s}\n", c.Index, len(c.Text), finish)
	}
	if u := usageString(r.Usage); u != "" {
		fmt.Fprintf(w, "  Usage: %s\n", u)
	}
	if r.SystemFingerprint != nil {
		fmt.Fprintf(w, "  SystemFingerprint: %q\n", *r.SystemFingerprint)
	}
	return fmt.Sprintf("(CompletionResponse) {\n%s}", w.String())
}

// String formats EmbeddingResponse safely for logging (no sensitive data).
func (r EmbeddingResponse) String() string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "  Model: %q\n", r.Model)
	if r.Object != "" {
		fmt.Fprintf(w, "  Object: %q\n", r.Object)
	}
	fmt.Fprintf(w, "  Data: len(%d)\n", len(r.Data))
	for _, d := range r.Data {
		fmt.Fprintf(w, "    Embedding{index=%d, dims=%d}\n", d.Index, len(d.Embedding))
	}
	fmt.Fprintf(w, "  Usage: prompt=%d, total=%d\n", r.Usage.PromptTokens, r.Usage.TotalTokens)
	return fmt.Sprintf("(EmbeddingResponse) {\n%s}", w.String())
}

// writeReasoningFields appends the summary part lengths and encrypted content
// length of a Responses reasoning item.
func writeReasoningFields(w *strings.Builder, summary []*ResponsesReasoningSummaryPart, encryptedContent string) {
	if len(summary) > 0 {
		w.WriteString(", summary=[")
		for _, part := range summary {
			if part == nil {
				continue
			}
			fmt.Fprintf(w, "%s(len=%d), ", part.Type, len(part.Text))
		}
		w.WriteString("]")
	}
	if encryptedContent != "" {
		fmt.Fprintf(w, ", encrypted_len=%d", len(encryptedContent))
	}
}

// responsesOutputItemString formats a ResponsesOutputItem safely for logging.
func responsesOutputItemString(i *ResponsesOutputItem) string {
	if i == nil {
		return "nil"
	}
	w := &strings.Builder{}
	fmt.Fprintf(w, "{id=%s, type=%s", i.ID, i.Type)
	if i.Role != "" {
		fmt.Fprintf(w, ", role=%s", i.Role)
	}
	if i.Type == "function_call" || i.Type == "custom_tool_call" || i.Type == "tool_search_call" {
		if i.CallID != "" {
			fmt.Fprintf(w, ", call_id=%s", i.CallID)
		}
		if i.Name != "" {
			fmt.Fprintf(w, ", name=%s", i.Name)
		}
		if i.Namespace != "" {
			fmt.Fprintf(w, ", namespace=%s", i.Namespace)
		}
		switch i.Type {
		case "function_call":
			if i.Arguments != nil {
				fmt.Fprintf(w, ", args_len=%d", len(*i.Arguments))
			}
		case "custom_tool_call":
			fmt.Fprintf(w, ", input_len=%d", len(i.Input))
		case "tool_search_call":
			fmt.Fprintf(w, ", args_len=%d", len(i.ToolSearchArguments))
			if i.Execution != "" {
				fmt.Fprintf(w, ", execution=%s", i.Execution)
			}
		}
	}
	if i.Type == "reasoning" {
		writeReasoningFields(w, i.Summary, i.EncryptedContent)
	}
	if len(i.Content) > 0 {
		fmt.Fprintf(w, ", content=[")
		for _, p := range i.Content {
			if p == nil {
				continue
			}
			switch p.Type {
			case "output_text":
				fmt.Fprintf(w, "output_text(len=%d), ", len(p.Text))
			case "refusal":
				fmt.Fprintf(w, "refusal(len=%d), ", len(p.Refusal))
			default:
				fmt.Fprintf(w, "%s, ", p.Type)
			}
		}
		w.WriteString("]")
	}
	w.WriteString("}")
	return w.String()
}

// String formats ResponsesResponse safely for logging (no sensitive data).
func (r ResponsesResponse) String() string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "  ID: %q\n", r.Id)
	if r.Object != "" {
		fmt.Fprintf(w, "  Object: %q\n", r.Object)
	}
	fmt.Fprintf(w, "  Created: %d\n", r.Created)
	if r.Status != "" {
		fmt.Fprintf(w, "  Status: %q\n", r.Status)
	}
	if r.IncompleteDetails != nil {
		fmt.Fprintf(w, "  IncompleteDetails: reason=%s\n", r.IncompleteDetails.Reason)
	}
	if e := r.Error; e != nil {
		// The upstream message may echo request content, so only its length is logged.
		fmt.Fprintf(w, "  Error: type=%s, code=%s, param=%s, message_len=%d\n", e.Type, e.Code, e.Param, len(e.Message))
	}
	if r.Model != "" {
		fmt.Fprintf(w, "  Model: %q\n", r.Model)
	}
	fmt.Fprintf(w, "  Output: len(%d)\n", len(r.Output))
	for _, item := range r.Output {
		fmt.Fprintf(w, "    %s\n", responsesOutputItemString(item))
	}
	if u := r.Usage; u != nil {
		fmt.Fprintf(w, "  Usage: %s\n", responsesUsageString(u))
	}
	return fmt.Sprintf("(ResponsesResponse) {\n%s}", w.String())
}

// responsesUsageString formats a ResponsesUsage safely for logging.
func responsesUsageString(u *ResponsesUsage) string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "input=%d, output=%d, total=%d", u.InputTokens, u.OutputTokens, u.TotalTokens)
	if d := u.InputTokensDetails; d != nil {
		if d.CachedTokens != nil && *d.CachedTokens > 0 {
			fmt.Fprintf(w, ", cached=%d", *d.CachedTokens)
		}
		if d.CacheWriteTokens != nil && *d.CacheWriteTokens > 0 {
			fmt.Fprintf(w, ", cache_write=%d", *d.CacheWriteTokens)
		}
		if c := d.CacheWriteTokensDetails; c != nil {
			if c.TTL30mTokens != nil && *c.TTL30mTokens > 0 {
				fmt.Fprintf(w, ", cache_write_30m=%d", *c.TTL30mTokens)
			}
			if c.TTL12hTokens != nil && *c.TTL12hTokens > 0 {
				fmt.Fprintf(w, ", cache_write_12h=%d", *c.TTL12hTokens)
			}
		}
	}
	if d := u.OutputTokensDetails; d != nil && d.ReasoningTokens != nil && *d.ReasoningTokens > 0 {
		fmt.Fprintf(w, ", reasoning=%d", *d.ReasoningTokens)
	}
	return w.String()
}

// responsesInputContentPartString formats one Responses input content part
// safely for logging.
func responsesInputContentPartString(p *ResponsesInputMessageContentPart) string {
	if p == nil {
		return "nil"
	}
	switch p.Type {
	case "input_text":
		return fmt.Sprintf("input_text(len=%d)", len(p.Text))
	case "input_image":
		if p.ImageURL == nil {
			return "input_image(nil)"
		}
		return fmt.Sprintf("input_image(len=%d)", len(p.ImageURL.GetImageUrl()))
	case "input_file":
		w := &strings.Builder{}
		w.WriteString("input_file(")
		if p.FileID != "" {
			fmt.Fprintf(w, "file_id=%s", p.FileID)
		} else {
			fmt.Fprintf(w, "file_url_len=%d", len(p.FileURL))
		}
		if p.Filename != "" {
			fmt.Fprintf(w, ", filename=%s", p.Filename)
		}
		w.WriteString(")")
		return w.String()
	default:
		return p.Type
	}
}

// responsesInputContentPartsString formats a slice of Responses input content
// parts safely for logging.
func responsesInputContentPartsString(parts []*ResponsesInputMessageContentPart) string {
	w := &strings.Builder{}
	w.WriteString("[")
	for _, p := range parts {
		if p == nil {
			continue
		}
		fmt.Fprintf(w, "%s, ", responsesInputContentPartString(p))
	}
	w.WriteString("]")
	return w.String()
}

// responsesInputItemString formats one Responses input item safely for logging.
// writeResponsesInput writes the "  Input: ..." lines shared by the Responses
// and Decisions request stringers.
func writeResponsesInput(w *strings.Builder, input ResponsesInputValue) {
	switch in := input.(type) {
	case ResponsesInputString:
		fmt.Fprintf(w, "  Input: string(len=%d)\n", len(in))
	case ResponsesInputItemArray:
		fmt.Fprintf(w, "  Input: len(%d)\n", len(in))
		for _, item := range in {
			if item == nil {
				continue
			}
			fmt.Fprintf(w, "    %s\n", responsesInputItemString(item))
		}
	}
}

func responsesInputItemString(item ResponsesInputItem) string {
	w := &strings.Builder{}
	switch v := item.(type) {
	case *ResponsesInputMessage:
		fmt.Fprintf(w, "{type=message, role=%s", v.Role)
		switch c := v.Content.(type) {
		case ResponsesInputMessageContentString:
			fmt.Fprintf(w, ", content=string(len=%d)", len(c))
		case ResponsesInputMessageContentArray:
			fmt.Fprintf(w, ", content=%s", responsesInputContentPartsString(c))
		}
		w.WriteString("}")
	case *ResponsesInputFunctionCall:
		fmt.Fprintf(w, "{type=function_call, call_id=%s, name=%s", v.CallID, v.Name)
		if v.Namespace != "" {
			fmt.Fprintf(w, ", namespace=%s", v.Namespace)
		}
		fmt.Fprintf(w, ", args_len=%d}", len(v.Arguments))
	case *ResponsesInputCustomToolCall:
		fmt.Fprintf(w, "{type=custom_tool_call, call_id=%s, name=%s, input_len=%d}", v.CallID, v.Name, len(v.Input))
	case *ResponsesInputCustomToolCallOutput:
		fmt.Fprintf(w, "{type=custom_tool_call_output, call_id=%s", v.CallID)
		switch o := v.Output.(type) {
		case ResponsesFunctionCallOutputString:
			fmt.Fprintf(w, ", output=string(len=%d)", len(o))
		case ResponsesFunctionCallOutputArray:
			fmt.Fprintf(w, ", output=%s", responsesInputContentPartsString(o))
		}
		w.WriteString("}")
	case *ResponsesInputToolSearchCall:
		fmt.Fprintf(w, "{type=tool_search_call, call_id=%s, args_len=%d, execution=%s}", v.CallID, len(v.Arguments), v.Execution)
	case *ResponsesInputToolSearchOutput:
		fmt.Fprintf(w, "{type=tool_search_output, call_id=%s, output_len=%d, tools=%d}", v.CallID, len(v.Output), len(v.Tools))
	case *ResponsesInputFunctionCallOutput:
		fmt.Fprintf(w, "{type=function_call_output, call_id=%s", v.CallID)
		switch o := v.Output.(type) {
		case ResponsesFunctionCallOutputString:
			fmt.Fprintf(w, ", output=string(len=%d)", len(o))
		case ResponsesFunctionCallOutputArray:
			fmt.Fprintf(w, ", output=%s", responsesInputContentPartsString(o))
		}
		w.WriteString("}")
	case *ResponsesInputReasoning:
		fmt.Fprintf(w, "{type=reasoning, id=%s", v.ID)
		if len(v.Content) > 0 {
			w.WriteString(", content=[")
			for _, part := range v.Content {
				if part != nil {
					fmt.Fprintf(w, "%s(len=%d), ", part.Type, len(part.Text))
				}
			}
			w.WriteString("]")
		}
		writeReasoningFields(w, v.Summary, v.EncryptedContent)
		w.WriteString("}")
	case *ResponsesInputRawItem:
		fmt.Fprintf(w, "{type=raw, len=%d}", len(v.Raw))
	default:
		fmt.Fprintf(w, "{type=unknown}")
	}
	return w.String()
}

// responsesToolChoiceString formats a Responses tool_choice safely for logging.
func responsesToolChoiceString(tc ResponsesToolChoiceValue) string {
	switch v := tc.(type) {
	case ResponsesToolChoiceString:
		return string(v)
	case ResponsesToolChoiceObject:
		if v.Namespace != "" && v.Name != "" {
			return fmt.Sprintf("%s(%s/%s)", v.Type, v.Namespace, v.Name)
		}
		if v.Name != "" {
			return fmt.Sprintf("%s(%s)", v.Type, v.Name)
		}
		return v.Type
	default:
		return "unknown"
	}
}

// String formats ResponsesRequest safely for logging (no sensitive data).
func (r ResponsesRequest) String() string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "  Model: %q\n", r.Model)
	if r.Stream != nil {
		fmt.Fprintf(w, "  Stream: %t\n", *r.Stream)
	}
	if r.Instructions != "" {
		fmt.Fprintf(w, "  Instructions: len(%d)\n", len(r.Instructions))
	}
	writeResponsesInput(w, r.Input)
	if len(r.Tools) > 0 {
		fmt.Fprintf(w, "  Tools: len(%d)\n", len(r.Tools))
		for _, t := range r.Tools {
			if t == nil {
				continue
			}
			fmt.Fprintf(w, "    Tool{type=%s, name=%s}\n", t.Type, t.Name)
		}
	}
	if r.ToolChoice != nil {
		fmt.Fprintf(w, "  ToolChoice: %s\n", responsesToolChoiceString(r.ToolChoice))
	}
	if r.MaxOutputTokens != nil {
		fmt.Fprintf(w, "  MaxOutputTokens: %d\n", *r.MaxOutputTokens)
	}
	if r.Temperature != nil {
		fmt.Fprintf(w, "  Temperature: %.6f\n", *r.Temperature)
	}
	if r.TopP != nil {
		fmt.Fprintf(w, "  TopP: %.6f\n", *r.TopP)
	}
	if r.Reasoning != nil {
		fmt.Fprintf(w, "  Reasoning: effort=%s\n", r.Reasoning.Effort)
	}
	if r.ParallelToolCalls != nil {
		fmt.Fprintf(w, "  ParallelToolCalls: %t\n", *r.ParallelToolCalls)
	}
	return fmt.Sprintf("(ResponsesRequest) {\n%s}", w.String())
}

// String formats the struct safely for logging (no sensitive data).
func (r DecisionsRequest) String() string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "  Model: %q\n", r.Model)
	writeResponsesInput(w, r.Input)
	fmt.Fprintf(w, "  Questions: len(%d)\n", len(r.Questions))
	for _, q := range r.Questions {
		fmt.Fprintf(w, "    %s\n", q.String())
	}
	return fmt.Sprintf("(DecisionsRequest) {\n%s}", w.String())
}

// String formats the struct safely for logging (no sensitive data).
func (q DecisionsQuestion) String() string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "{name=%q, type=%s, instructions=len(%d)", q.Name, q.Type, len(q.Instructions))
	if len(q.Choices) > 0 {
		w.WriteString(", choices=[")
		for i, c := range q.Choices {
			if i > 0 {
				w.WriteString(", ")
			}
			w.WriteString(rawScalarString(c.Value))
		}
		w.WriteString("]")
	}
	if len(q.Levels) > 0 {
		w.WriteString(", levels=[")
		for i, l := range q.Levels {
			if i > 0 {
				w.WriteString(", ")
			}
			fmt.Fprintf(w, "%q", l.Label)
		}
		w.WriteString("]")
	}
	w.WriteString("}")
	return w.String()
}

// String formats the struct safely for logging (no sensitive data).
func (r DecisionsResponse) String() string {
	w := &strings.Builder{}
	if r.ID != "" {
		fmt.Fprintf(w, "  ID: %q\n", r.ID)
	}
	fmt.Fprintf(w, "  Model: %q\n", r.Model)
	fmt.Fprintf(w, "  Answers: len(%d)\n", len(r.Answers))
	for _, a := range r.Answers {
		fmt.Fprintf(w, "    %s\n", a.String())
	}
	if u := r.Usage; u != nil {
		fmt.Fprintf(w, "  Usage: %s\n", responsesUsageString(u))
	}
	return fmt.Sprintf("(DecisionsResponse) {\n%s}", w.String())
}

// String formats the struct safely for logging (no sensitive data).
func (a DecisionsAnswer) String() string {
	w := &strings.Builder{}
	fmt.Fprintf(w, "{name=%q, type=%s", a.Name, a.Type)
	if a.Probability != nil {
		fmt.Fprintf(w, ", probability=%g", *a.Probability)
	}
	if len(a.Choice) > 0 {
		fmt.Fprintf(w, ", choice=%s", rawScalarString(a.Choice))
	}
	if a.Score != nil {
		fmt.Fprintf(w, ", score=%g", *a.Score)
	}
	if a.Confidence != nil {
		fmt.Fprintf(w, ", confidence=%g", *a.Confidence)
	}
	if len(a.Probabilities) > 0 {
		w.WriteString(", probabilities=[")
		for i, p := range a.Probabilities {
			if i > 0 {
				w.WriteString(", ")
			}
			w.WriteString(rawScalarString(p.Value))
			if p.Label != "" {
				fmt.Fprintf(w, "(%q)", p.Label)
			}
			fmt.Fprintf(w, ": %g", p.Probability)
		}
		w.WriteString("]")
	}
	w.WriteString("}")
	return w.String()
}

// rawString describes a raw JSON value by its kind and byte length, without
// exposing its content.
func rawString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "<nil>"
	}
	switch raw[0] {
	case '"':
		return fmt.Sprintf("string(len=%d)", len(raw))
	case '{':
		return fmt.Sprintf("object(len=%d)", len(raw))
	case '[':
		return fmt.Sprintf("array(len=%d)", len(raw))
	default:
		return fmt.Sprintf("other(len=%d)", len(raw))
	}
}

// rawScalarString prints identifier-like raw values (choice values, score
// levels) verbatim when they are strings, numbers or booleans, and falls back
// to rawString for anything else.
func rawScalarString(raw json.RawMessage) string {
	if len(raw) == 0 || raw[0] == '{' || raw[0] == '[' {
		return rawString(raw)
	}
	return string(raw)
}
