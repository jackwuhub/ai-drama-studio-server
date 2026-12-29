package xiaoxiao

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"ai-drama-studio-server/internal/media"
	"ai-drama-studio-server/internal/requestlimit"
	"ai-drama-studio-server/internal/textstream"
	xiao "ai-drama-studio-server/internal/xiaoxiao/contract"
)

// Native relays the OpenAI Chat wire after validating platform controls.
func (c *Client) Native(ctx context.Context, body []byte, anthropic, stream bool, emit func([]byte) error) (textstream.Result, error) {
	var result textstream.Result
	if anthropic {
		return result, errors.Join(ErrUnsupported, textstream.ErrRequest)
	}
	var input map[string]json.RawMessage
	if ctx == nil || emit == nil || len(body) > requestlimit.GenerationBytes || !generationJSON(body) ||
		json.Unmarshal(body, &input) != nil || (!stream && !xiao.ValidChatRequest(input)) || (stream && !xiao.ValidStreamingChatRequest(input)) {
		return result, textstream.ErrRequest
	}
	if ctx.Err() != nil {
		return result, errors.Join(textstream.ErrNotSent, ctx.Err())
	}
	if !validNativeChatImages(input) {
		return result, textstream.ErrRequest
	}
	if stream {
		return c.readChatSSE(ctx, body, stringField(input["model"]), emit)
	}
	payload, id, err := c.request(ctx, http.MethodPost, "/v1/chat/completions", body)
	result.RequestID = id
	if err != nil {
		var status HTTPStatusError
		switch {
		case errors.As(err, &status):
			result.HTTPStatus = int(status)
			result.Diagnostic = "upstream_http_status"
			var response HTTPErrorResponse
			if errors.As(err, &response) {
				result.ErrorBody = append([]byte(nil), response.Body...)
			}
			return result, textstream.ErrStatus
		case errors.Is(err, ErrCredential):
			return result, textstream.ErrCredential
		case errors.Is(err, ErrResponse):
			result.Diagnostic = "invalid_response_json"
			return result, textstream.ErrResponse
		default:
			result.Diagnostic = "transport"
			return result, errors.Join(textstream.ErrTransport, err)
		}
	}
	var output struct {
		Object    string            `json:"object"`
		Model     *string           `json:"model"`
		RequestID string            `json:"request_id"`
		Choices   []json.RawMessage `json:"choices"`
		Usage     json.RawMessage   `json:"usage"`
		Error     json.RawMessage   `json:"error"`
	}
	if !generationJSON(payload) || json.Unmarshal(payload, &output) != nil {
		result.Diagnostic = "invalid_response_json"
		return result, textstream.ErrResponse
	}
	result.RequestID = responseID(ctx, id, output.RequestID)
	model := stringField(input["model"])
	if output.Object != "chat.completion" || len(output.Choices) == 0 ||
		(output.Model == nil && model != "glm-5.3-flash" || output.Model != nil && *output.Model != model) ||
		(len(output.Error) != 0 && string(output.Error) != "null") {
		result.Diagnostic = "invalid_completion_envelope"
		return result, textstream.ErrResponse
	}
	for _, choice := range output.Choices {
		var v struct {
			Message struct {
				Role         string
				Content      *string
				Tools        json.RawMessage `json:"tool_calls"`
				FunctionCall json.RawMessage `json:"function_call"`
			} `json:"message"`
			Finish *string `json:"finish_reason"`
		}
		if json.Unmarshal(choice, &v) != nil || v.Message.Role != "assistant" || v.Finish == nil {
			result.Diagnostic = "invalid_choice_message"
			return result, textstream.ErrResponse
		}
		calls, valid := chatResponseCalls(v.Message.Tools, v.Message.FunctionCall, false)
		if !valid || v.Message.Content == nil && calls == "" || !validChatFinish(*v.Finish, calls) {
			result.Diagnostic = "invalid_choice_finish"
			return result, textstream.ErrResponse
		}
	}
	// An otherwise valid completion can be delivered even without trusted usage.
	// The generation layer holds the charge when response-usage evidence is absent.
	result.Usage = chatUsage(output.Usage)
	if emit(payload) != nil {
		return result, textstream.ErrDelivery
	}
	result.Complete, result.Frames = true, 1
	return result, nil
}

// The transport repeats structural image validation because it is also used
// outside the HTTP generation admission path. URLs remain data-only; no fetch.
func validNativeChatImages(input map[string]json.RawMessage) bool {
	var messages []map[string]json.RawMessage
	if json.Unmarshal(input["messages"], &messages) != nil {
		return false
	}
	for _, message := range messages {
		var blocks []map[string]json.RawMessage
		if json.Unmarshal(message["content"], &blocks) != nil {
			continue
		}
		for _, block := range blocks {
			var kind string
			if json.Unmarshal(block["type"], &kind) != nil || kind != "image_url" {
				continue
			}
			var image struct {
				URL    string          `json:"url"`
				Detail json.RawMessage `json:"detail"`
			}
			if json.Unmarshal(block["image_url"], &image) != nil || len(image.Detail) != 0 && string(image.Detail) != "null" && image.Detail[0] != '"' {
				return false
			}
			var detail string
			if len(image.Detail) != 0 && string(image.Detail) != "null" && json.Unmarshal(image.Detail, &detail) != nil {
				return false
			}
			mime, encoded, ok := media.InlineImageDataURI(image.URL)
			if !ok || !media.ValidInlineImage(mime, encoded, media.MaxInlineTextImageBytes) {
				return false
			}
		}
	}
	return true
}

type chatFunctionCall struct {
	Name      *string `json:"name"`
	Arguments *string `json:"arguments"`
}

func (c *chatFunctionCall) valid(partial bool) bool {
	return c != nil && (partial || c.Name != nil && *c.Name != "" && c.Arguments != nil)
}

// Check the protocol envelope only. Function arguments are opaque strings,
// including fragments in SSE, and are never evaluated by the transport.
func chatResponseCalls(tools, function json.RawMessage, partial bool) (string, bool) {
	if hasError(tools) {
		var calls []struct {
			Index    *int              `json:"index"`
			ID       string            `json:"id"`
			Type     string            `json:"type"`
			Function *chatFunctionCall `json:"function"`
		}
		if json.Unmarshal(tools, &calls) != nil {
			return "", false
		}
		if len(calls) > 0 {
			if hasError(function) {
				return "", false
			}
			for _, c := range calls {
				if partial {
					if c.Index == nil || *c.Index < 0 {
						return "", false
					}
				} else if c.ID == "" || c.Type == "" || c.Type == "function" && !c.Function.valid(false) {
					return "", false
				}
			}
			return "tool_calls", true
		}
	}
	if hasError(function) {
		var call *chatFunctionCall
		return "function_call", json.Unmarshal(function, &call) == nil && call.valid(partial)
	}
	return "", true
}

func validChatFinish(finish, calls string) bool {
	return finish == "stop" || finish == "length" || calls != "" && finish == calls
}

func chatUsage(raw json.RawMessage) *textstream.Usage {
	return textstream.ChatUsage(raw)
}

func (c *Client) Stream(context.Context, []byte, func([]byte) error) (textstream.Result, error) {
	return textstream.Result{}, errors.Join(ErrUnsupported, textstream.ErrRequest)
}
func (c *Client) StreamMessages(context.Context, []byte, func([]byte) error) (textstream.Result, error) {
	return textstream.Result{}, errors.Join(ErrUnsupported, textstream.ErrRequest)
}
func (c *Client) Responses(context.Context, []byte, bool, func([]byte) error) (textstream.Result, error) {
	return textstream.Result{}, errors.Join(ErrUnsupported, textstream.ErrRequest)
}
func (c *Client) Gemini(context.Context, []byte, bool, func([]byte) error) (textstream.Result, error) {
	return textstream.Result{}, errors.Join(ErrUnsupported, textstream.ErrRequest)
}
