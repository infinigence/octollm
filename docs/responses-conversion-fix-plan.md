# Responses <-> Chat Completions Conversion Fix Plan

Status: implemented in the working tree.

## 1. Background

`converter.ChatCompletionToResponses` lets a Chat Completions backend serve
`POST /v1/responses`. The Codex CLI is the main client of that route, so the
converted wire format must be decodable by Codex, not merely resemble the
Responses API.

The previous implementation had three classes of defects:

1. `response.output_item.added` items were missing fields that Codex requires.
2. Reasoning was emitted as summary text only, without the indexes and part
   events the Responses stream format defines.
3. Reasoning replayed by Codex in `input` was discarded, so multi-turn reasoning
   and thinking-model tool loops lost context.

## 2. Symptoms and root causes

| Symptom | Root cause |
| --- | --- |
| Reasoning and text intermittently disappear in Codex | `omitempty` dropped `summary: []` from reasoning items, `content: []` from message items and `arguments: ""` from `function_call` items. Codex fails to deserialize those items, keeps no active item and ignores the following deltas. |
| `reasoning_summary_text.delta` without a usable wrapper | The reasoning item did not carry a required `summary` array; deltas had no `summary_index`; `reasoning_summary_part.added/done` were not emitted. |
| `output_text` sometimes not wrapped by `output_item.added` | Same missing `content: []` on the message item, plus no stable `item_id` on text events. |
| `reasoning.effort` appears unconverted | `reasoning.effort` was already mapped verbatim to `reasoning_effort`. Provider-specific value clamping is a backend concern; the field mapping itself was correct. |
| Multi-turn reasoning is lost | `ResponsesInputReasoning` only parsed `summary`; the converter dropped every reasoning item. DeepSeek/GLM style `content: [{type: reasoning_text}]` was not parsed at all. |
| Tool calls get duplicated output items | Resuming a Chat tool index after another item closed reopened it under a new Responses index and ID. |

## 3. Codex client protocol facts

Verified against the Codex client source (`openai/codex`, `codex-api/src/sse/responses.rs`,
`protocol/src/models.rs`, `core/src/session/turn.rs`):

- `ResponseItem::Message.content` is a required `Vec` (no serde default).
- `ResponseItem::Reasoning.summary` is a required `Vec`; `content` is optional.
- `ReasoningItemReasoningSummary` accepts only `summary_text`.
- `ReasoningItemContent` accepts `reasoning_text` and `text`.
- `response.reasoning_summary_text.delta` requires `summary_index`.
- `response.reasoning_text.delta` requires `content_index`.
- `response.output_item.added` must deserialize as a `ResponseItem`; otherwise
  the item is not tracked and its deltas are dropped.
- Codex records `output_item.done` items in history and replays them in the next
  request's `input`.

This is why the two wire families are not interchangeable:

| Family | Item shape | Stream events | Used by |
| --- | --- | --- | --- |
| Summary | `summary: [{type: summary_text}]` | `reasoning_summary_part.added`, `reasoning_summary_text.delta/done`, `reasoning_summary_part.done` | OpenAI, Kimi, Codex default display |
| Raw | `summary: []`, `content: [{type: reasoning_text}]` | `content_part.added`, `reasoning_text.delta/done`, `content_part.done` | DeepSeek, GLM |

Codex renders summary deltas as reasoning by default. Raw reasoning is only
displayed when `show_raw_agent_reasoning = true`, but it is still stored in
history and replayed.

## 4. Design decisions

- Default output is `summary`. It matches OpenAI and Kimi, is what Codex displays
  by default, and is what proven proxies such as cc-switch emit. `raw` remains a
  per-backend option for DeepSeek/GLM wire parity.
- Default replay is `preserve`. Codex sends reasoning items on every turn; a
  thinking backend that returns `reasoning_content` expects it on assistant
  history. Strict OpenAI-compatible backends that reject the field can set
  `off`, and backends that require a non-empty field on tool-call turns can set
  `required_for_tools`.
- Both settings are inherited from a global backend and overridable per model,
  matching the existing `convert_to_responses` handling.
- The existing constructor keeps working. The options-based constructor is
  additive.

## 5. Wire format changes

### 5.1 Item serialization

`ResponsesOutputItem.MarshalJSON` now emits type-specific required fields:

| Item type | Always emitted |
| --- | --- |
| `message` | `content` (at least `[]`) |
| `reasoning` | `summary` (at least `[]`); `content` only in raw mode |
| `function_call` | `arguments` (at least `""`) |

`ResponsesOutputContentItem` always emits `text` for text-bearing parts
(`output_text`, `reasoning_text`, `summary_text`, `text`). Text items carry
`annotations: []`.

### 5.2 Stream lifecycle

Every stream starts with `response.created` and `response.in_progress`, both
with `output: []`, then serializes one active item at a time because Codex
tracks exactly one:

| Item | Events between `output_item.added` and `output_item.done` |
| --- | --- |
| Assistant text | `content_part.added`, `output_text.delta`, `output_text.done`, `content_part.done` |
| Summary reasoning | `reasoning_summary_part.added`, `reasoning_summary_text.delta`, `reasoning_summary_text.done`, `reasoning_summary_part.done` |
| Raw reasoning | `content_part.added`, `reasoning_text.delta`, `reasoning_text.done`, `content_part.done` |
| Function call | `function_call_arguments.delta`, `function_call_arguments.done` |

Rules:

- Each item gets a stable ID and a zero-based `output_index`; single-part items
  use part index 0.
- `item_id`, `output_index` and the relevant part index are present on every
  delta and done event.
- `sequence_number` is monotonic from 0.
- Text and reasoning deltas stream live. Tool-call fragments are accumulated by
  Chat index, validated, and emitted once at the end so a resumed index cannot
  reopen an item and parallel calls stay ordered.
- A text item followed by tool calls is marked `phase: commentary`; the final
  answer item has no phase. The replay side uses this to merge commentary and
  tool calls into one Chat assistant message.

### 5.3 Terminal handling

- The stream finalizes exactly once on `[DONE]` or on a clean EOF with a known
  `finish_reason`.
- `length` maps to `response.incomplete` with `max_output_tokens`;
  `content_filter` maps to `response.incomplete` with `content_filter`.
- Upstream error chunks and a stream error recorded by the HTTP client map to
  `response.failed` with a `response.error` object.
- EOF without a finish reason or `[DONE]` alone is a failure, not a silent empty
  success.
- Usage is captured after the finish frame; no event is emitted for the Chat
  terminator.

## 6. Request replay

`ResponsesToChatMessages` is the single implementation of the flattening. The
rule engine calls the same function so message hashes and converted requests
agree.

Algorithm:

1. `instructions` become a leading system message.
2. Reasoning items are buffered (`content` first, `summary` as fallback).
3. The buffer attaches forward to the next assistant message or function-call
   batch. Adjacent commentary and tool calls merge into one assistant message.
4. At a turn boundary (`user`, `developer`, `system`, tool result, end of
   input), leftover reasoning attaches backward to the assistant turn being
   closed, then is cleared.
5. In `off` mode reasoning items are skipped, but the message grouping is
   unchanged.
6. In `required_for_tools` mode, every assistant message with tool calls gets
   `reasoning_content: "tool call"` if reasoning is still missing after the
   backward attachment pass.

A reasoning item that cannot be attributed to an assistant turn is dropped;
opaque-only items (`encrypted_content` without plaintext) are not replayed.

## 7. Non-stream responses

Non-stream responses are built from the same item builders as the stream's
`output_item.done` items, so a snapshot and the corresponding streamed items are
byte-equivalent. Tool arguments are validated; a `tool_calls` finish with no
usable call is a failure. Truncated responses report `incomplete`.

## 8. Stream merger

`pkg/streammerge` now keeps raw reasoning (`content_index`) and summary
reasoning (`summary_index`) in separate part maps and rebuilds them in order.
Previously both delta families collapsed into one summary string.

## 9. Configuration

| Setting | Values | Default |
| --- | --- | --- |
| `responses_reasoning_output` | `summary`, `raw` | `summary` |
| `responses_reasoning_replay` | `off`, `preserve`, `required_for_tools` | `preserve` |

Both can be set on a backend and overridden per model. Invalid values fail
engine construction.

## 10. Tests

Added or updated coverage for:

- Both reasoning output modes, including exact SSE frames.
- Item serialization required fields and non-stream/stream parity.
- Replay of summary and raw input reasoning, commentary plus parallel tool
  calls, trailing reasoning, turn boundaries, `off` and `required_for_tools`.
- Tool-index resumption (`0 -> 1 -> 0`), identity changes, empty fragments,
  malformed arguments.
- Terminal handling: clean EOF, duplicate `[DONE]`, `length`, `content_filter`,
  upstream error after finish, missing finish reason.
- Live interleaved text/reasoning deltas.
- Stream merger part reconstruction and rule-engine hash grouping.
- Backend stream read errors and config inheritance.

Verification:

```bash
gofmt -w <changed files>
go vet ./...
go test ./...
```

## 11. Compatibility and follow-ups

- Consumers that construct the converter with `NewChatCompletionToResponses`
  keep the previous behavior except for the fixes: summary output and preserved
  reasoning replay.
- MaaS Gateway needs to pass `responses_reasoning_output` and
  `responses_reasoning_replay` through `NewChatCompletionToResponsesWithOptions`
  and add them to its endpoint config schema.
- Routes whose upstream rejects unknown assistant fields (for example Mistral)
  must set `responses_reasoning_replay: off`.
- Backends that stream usage only when asked should set
  `stream_options.include_usage` through `post_request_rewrites`.
