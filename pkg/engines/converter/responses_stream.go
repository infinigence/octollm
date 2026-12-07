package converter

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"

	"github.com/tidwall/gjson"

	"github.com/infinigence/octollm/pkg/engines/client"
	"github.com/infinigence/octollm/pkg/octollm"
	"github.com/infinigence/octollm/pkg/types/openai"
)

func (e *ChatCompletionToResponses) convertStreamResponse(req *octollm.Request, src *octollm.StreamChan) (*octollm.StreamChan, error) {
	if src == nil {
		return nil, errors.New("missing Chat Completions stream")
	}
	req = req.ReleaseBody()
	ctx, cancel := context.WithCancel(req.Context())
	out := make(chan *octollm.StreamChunk)
	octollm.SafeGo(req, func() {
		defer close(out)
		defer src.Close()
		defer cancel()

		stream := responsesStream{
			ctx:           ctx,
			out:           out,
			reasoningKind: e.reasoningTextKind(),
			response: openai.ResponsesResponse{
				Object: "response", Output: []*openai.ResponsesOutputItem{},
			},
		}
		for stream.sendErr == nil {
			select {
			case <-ctx.Done():
				return
			case chunk, ok := <-src.Chan():
				if !ok {
					var failure *openai.ResponsesError
					if err, readFailed := client.GetClientProcessStreamError(req); readFailed && err != nil {
						failure = responsesUpstreamError("upstream Chat Completions stream read failed")
					}
					stream.finish(failure)
					return
				}
				if stream.consume(chunk) {
					return
				}
			}
		}
	})
	return octollm.NewStreamChan(out, cancel), nil
}

type responsesStream struct {
	ctx     context.Context
	out     chan<- *octollm.StreamChunk
	sendErr error

	response      openai.ResponsesResponse
	started       bool
	sequence      int
	finishReason  string
	reasoningKind responsesTextKind
	current       *responsesStreamText
	tools         responsesToolCalls
}

type responsesStreamText struct {
	kind  responsesTextKind
	id    string
	index int
	text  strings.Builder
}

// consume returns true once a terminal event has been handled.
func (s *responsesStream) consume(chunk *octollm.StreamChunk) bool {
	if chunk == nil || chunk.Body == nil {
		s.finish(responsesUpstreamError("upstream Chat Completions stream sent a missing chunk"))
		return true
	}
	parsed, err := chunk.Body.Parsed()
	if errors.Is(err, octollm.ErrStreamDone) {
		s.finish(nil)
		return true
	}
	chat, ok := parsed.(*openai.ChatCompletionStreamChunk)
	if err != nil || !ok || chat == nil {
		s.finish(responsesUpstreamError("upstream Chat Completions stream sent an invalid chunk"))
		return true
	}
	if !s.started && chat.ID != "" {
		s.response.Id = chat.ID
	}
	if s.response.Model == "" {
		s.response.Model = chat.Model
	}
	if s.response.Created == 0 {
		s.response.Created = chat.Created
	}
	if chat.Usage != nil {
		s.response.Usage = convertResponsesUsage(chat.Usage)
	}
	if len(chat.Error) > 0 && string(chat.Error) != "null" {
		s.finish(responsesChatStreamError(chat.Error))
		return true
	}
	if chunk.Metadata["event"] == "error" {
		data, _ := chunk.Body.Bytes()
		s.finish(responsesChatStreamError(data))
		return true
	}
	if s.response.Id != "" {
		s.start()
	}

	for _, choice := range chat.Choices {
		if choice == nil || choice.Index != 0 {
			continue
		}
		if delta := choice.Delta; delta != nil {
			if delta.ReasoningContent != nil {
				s.addText(s.reasoningKind, delta.ReasoningContent.ExtractText())
			}
			if delta.Content != nil {
				s.addText(responsesOutputText, delta.Content.ExtractText())
			}
			for _, toolCall := range delta.ToolCalls {
				if err := s.tools.add(toolCall); err != nil {
					s.finish(responsesUpstreamError(err.Error()))
					return true
				}
			}
		}
		if choice.FinishReason != "" {
			s.finishReason = choice.FinishReason
		}
		break
	}
	return false
}

func (s *responsesStream) start() {
	if s.started {
		return
	}
	s.started = true
	s.response.Id = responsesResponseID(s.response.Id)
	snapshot := s.response
	snapshot.Status = "in_progress"
	snapshot.Usage = nil
	s.emit(&openai.ResponseStreamChunk{Type: "response.created", Response: &snapshot})
	s.emit(&openai.ResponseStreamChunk{Type: "response.in_progress", Response: &snapshot})
}

func (s *responsesStream) addText(kind responsesTextKind, text string) {
	if text == "" {
		return
	}
	s.start()
	if s.current == nil || s.current.kind != kind {
		// Codex tracks one active item. A transition closes the previous run
		// before announcing the next one, even when both deltas share a chunk.
		s.closeText("completed", true)
		index := len(s.response.Output)
		item := kind.item(s.response.Id, index, "in_progress", "")
		s.current = &responsesStreamText{kind: kind, id: item.ID, index: index}
		s.emit(&openai.ResponseStreamChunk{Type: "response.output_item.added", OutputIdx: &index, Item: item})
		s.emit(s.current.event("added", kind.part("")))
	}
	s.current.text.WriteString(text)
	delta := s.current.event("delta", nil)
	delta.Delta = text
	s.emit(delta)
}

func (s *responsesStream) closeText(status string, commentary bool) {
	current := s.current
	if current == nil {
		return
	}
	s.current = nil
	text := current.text.String()
	item := current.kind.item(s.response.Id, current.index, status, text)
	if current.kind == responsesOutputText && commentary {
		item.Phase = "commentary"
	}
	done := current.event("done", nil)
	done.Text = text
	s.emit(done)
	s.emit(current.event("done", current.kind.part(text)))
	s.emit(&openai.ResponseStreamChunk{Type: "response.output_item.done", OutputIdx: &current.index, Item: item})
	s.response.Output = append(s.response.Output, item)
}

func (item *responsesStreamText) event(action string, part *openai.ResponsesOutputContentItem) *openai.ResponseStreamChunk {
	index := 0
	event := &openai.ResponseStreamChunk{ItemID: item.id, OutputIdx: &item.index, Part: part}
	prefix := string(item.kind)
	if item.kind == responsesSummaryText {
		event.SummaryIdx = &index
		prefix = "reasoning_summary_text"
		if part != nil {
			prefix = "reasoning_summary_part"
		}
	} else {
		event.ContentIdx = &index
		if part != nil {
			prefix = "content_part"
		}
	}
	event.Type = "response." + prefix + "." + action
	return event
}

func (s *responsesStream) finish(failure *openai.ResponsesError) {
	if s.ctx.Err() != nil || s.sendErr != nil {
		return
	}
	if failure == nil && s.finishReason == "" {
		failure = responsesUpstreamError("upstream Chat Completions stream ended without a finish reason")
	}
	var tools []*openai.ResponsesOutputItem
	if failure == nil {
		s.start()
		s.response.IncompleteDetails = responsesIncompleteDetails(s.finishReason)
		if s.response.IncompleteDetails == nil {
			var err error
			tools, err = s.tools.items(s.response.Id)
			if err != nil {
				failure = responsesUpstreamError(err.Error())
			} else if s.finishReason == "tool_calls" && len(tools) == 0 {
				failure = responsesUpstreamError(responsesMissingToolCallMessage)
			}
		}
	}

	s.response.Status = "completed"
	itemStatus := "completed"
	if failure != nil {
		s.response.Id = responsesResponseID(s.response.Id)
		s.response.Status = "failed"
		s.response.Error = failure
		itemStatus = "incomplete"
	} else if s.response.IncompleteDetails != nil {
		s.response.Status = "incomplete"
		itemStatus = "incomplete"
	}
	s.closeText(itemStatus, len(tools) > 0)
	for _, tool := range tools {
		s.emitTool(tool)
	}
	s.emit(&openai.ResponseStreamChunk{Type: "response." + s.response.Status, Response: &s.response})
}

func (s *responsesStream) emitTool(item *openai.ResponsesOutputItem) {
	index := len(s.response.Output)
	item.ID = responsesItemID("fc", s.response.Id, index)
	start := *item
	start.Status, start.Arguments = "in_progress", ""
	s.emit(&openai.ResponseStreamChunk{Type: "response.output_item.added", OutputIdx: &index, Item: &start})
	s.emit(&openai.ResponseStreamChunk{
		Type: "response.function_call_arguments.delta", ItemID: item.ID, OutputIdx: &index, Delta: item.Arguments,
	})
	s.emit(&openai.ResponseStreamChunk{
		Type: "response.function_call_arguments.done", ItemID: item.ID, OutputIdx: &index, Name: item.Name, Arguments: item.Arguments,
	})
	s.emit(&openai.ResponseStreamChunk{Type: "response.output_item.done", OutputIdx: &index, Item: item})
	s.response.Output = append(s.response.Output, item)
}

func (s *responsesStream) emit(event *openai.ResponseStreamChunk) {
	if s.sendErr != nil {
		return
	}
	sequence := s.sequence
	event.SequenceNumber = &sequence
	data, err := json.Marshal(event)
	if err != nil {
		s.sendErr = err
		slog.ErrorContext(s.ctx, "failed to marshal Responses stream event", "error", err)
		return
	}
	body := octollm.NewBodyFromBytes(data, &octollm.JSONParser[openai.ResponseStreamChunk]{})
	select {
	case s.out <- &octollm.StreamChunk{Body: body, Metadata: map[string]string{"event": event.Type}}:
		s.sequence++
	case <-s.ctx.Done():
		s.sendErr = s.ctx.Err()
	}
}

func responsesChatStreamError(data []byte) *openai.ResponsesError {
	upstream := gjson.ParseBytes(data)
	message := upstream.Get("message").String()
	if message == "" && upstream.Type == gjson.String {
		message = upstream.String()
	}
	if message == "" {
		message = "upstream Chat Completions reported a streaming error"
	}
	failure := responsesUpstreamError(message)
	if kind := upstream.Get("type").String(); kind != "" && kind != "error" {
		failure.Type = kind
	}
	if code := upstream.Get("code").String(); code != "" {
		failure.Code = code
	}
	failure.Param = upstream.Get("param").String()
	return failure
}
