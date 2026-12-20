package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"ai-drama-studio-server/internal/generation"
	"github.com/gin-gonic/gin"
)

var errProtocolResponse = errors.New("invalid protocol response")

type protocolOutput struct {
	c                    *gin.Context
	protocol             generation.TextProtocol
	stream, includeUsage bool
	privateSkill         bool
	model, id            string
	created              int64
	err                  error
	jsonResult           map[string]json.RawMessage
	terminalResult       map[string]json.RawMessage
	finish, terminal     string
	usage                json.RawMessage
	text                 strings.Builder
	chatSeen             bool
}

func (o *protocolOutput) receive(frame []byte) (err error) {
	defer func() {
		if err != nil {
			o.err = err
		}
	}()
	if o.err != nil || o.terminal != "" || o.jsonResult != nil {
		return errProtocolResponse
	}
	trimmed := bytes.TrimSpace(frame)
	if len(trimmed) != 0 && trimmed[0] == '{' {
		if o.stream || o.chatSeen {
			return errProtocolResponse
		}
		obj, err := protocolObject(trimmed)
		if err != nil {
			return err
		}
		o.rewriteIdentity(obj)
		o.jsonResult = obj
		return nil
	}
	event, data := protocolEventData(frame)
	if len(data) == 0 {
		return nil // Never copy upstream SSE metadata or comments.
	}
	if o.protocol == generation.TextResponses {
		return o.responsesEvent(event, data)
	}
	if o.protocol == generation.TextAnthropic && event != "" {
		return o.anthropicEvent(event, data)
	}
	if bytes.Equal(data, []byte("[DONE]")) {
		if !o.chatSeen {
			return errProtocolResponse
		}
		o.terminal = "done"
		return nil
	}
	obj, err := protocolObject(data)
	if err != nil {
		return err
	}
	var object string
	if json.Unmarshal(obj["object"], &object) != nil || object != "chat.completion.chunk" {
		return errProtocolResponse
	}
	var choices []json.RawMessage
	if json.Unmarshal(obj["choices"], &choices) != nil || choices == nil {
		return errProtocolResponse
	}
	o.chatSeen = o.chatSeen || len(choices) > 0
	if usage := obj["usage"]; usage != nil && !bytes.Equal(usage, []byte("null")) {
		o.usage = usage
	}
	if o.protocol == generation.TextOpenAI && o.stream {
		if len(choices) == 0 && !o.includeUsage {
			return nil
		}
		o.rewriteIdentity(obj)
		if !o.includeUsage {
			delete(obj, "usage")
		}
		return protocolWriteEvent(o.c, "", obj)
	}
	for _, raw := range choices {
		var choice struct {
			Index *int `json:"index"`
			Delta struct {
				Role    string          `json:"role"`
				Content *string         `json:"content"`
				Tools   json.RawMessage `json:"tool_calls"`
				Func    json.RawMessage `json:"function_call"`
			} `json:"delta"`
			Finish string `json:"finish_reason"`
		}
		if json.Unmarshal(raw, &choice) != nil || choice.Index == nil || *choice.Index != 0 || choice.Delta.Role != "" && choice.Delta.Role != "assistant" ||
			choice.Delta.Tools != nil && !bytes.Equal(choice.Delta.Tools, []byte("null")) || choice.Delta.Func != nil && !bytes.Equal(choice.Delta.Func, []byte("null")) {
			return errProtocolResponse
		}
		if choice.Delta.Content != nil {
			if o.finish != "" || o.text.Len()+len(*choice.Delta.Content) > 8<<20 {
				return errProtocolResponse
			}
			o.text.WriteString(*choice.Delta.Content)
		}
		if choice.Finish != "" {
			if o.finish != "" || choice.Finish != "stop" && choice.Finish != "length" {
				return errProtocolResponse
			}
			o.finish = choice.Finish
		}
	}
	return nil
}

func (o *protocolOutput) rewriteIdentity(obj map[string]json.RawMessage) {
	obj["model"], _ = json.Marshal(o.model)
	obj["id"], _ = json.Marshal(o.id)
	if o.protocol == generation.TextOpenAI {
		if obj["created"] == nil {
			obj["created"], _ = json.Marshal(o.created)
		}
		delete(obj, "system_fingerprint")
	}
	if o.protocol == generation.TextResponses {
		// The gateway never exposes provider-owned persistent objects.
		delete(obj, "previous_response_id")
		delete(obj, "conversation")
	}
	if o.privateSkill {
		// Upstream response envelopes can echo the effective instructions.
		if o.protocol == generation.TextResponses && obj["instructions"] != nil {
			obj["instructions"] = json.RawMessage(`null`)
		} else {
			delete(obj, "instructions")
		}
		delete(obj, "system")
	}
}

func (o *protocolOutput) anthropicEvent(event string, data []byte) error {
	if !o.stream || o.chatSeen {
		return errProtocolResponse
	}
	obj, err := protocolObject(data)
	if err != nil {
		return err
	}
	var kind string
	if json.Unmarshal(obj["type"], &kind) != nil || kind != event {
		return errProtocolResponse
	}
	switch event {
	case "message_start":
		message, err := protocolObject(obj["message"])
		if err != nil {
			return err
		}
		o.rewriteIdentity(message)
		obj["message"], _ = json.Marshal(message)
	case "message_stop":
		o.terminal = "message_stop"
		return nil
	case "ping", "content_block_start", "content_block_delta", "content_block_stop", "message_delta":
	default:
		return errProtocolResponse
	}
	return protocolWriteEvent(o.c, event, obj)
}

func (o *protocolOutput) complete() error {
	if o.jsonResult != nil {
		if o.stream {
			return errProtocolResponse
		}
		o.c.JSON(http.StatusOK, o.jsonResult)
		return nil
	}
	if o.terminal == "message_stop" {
		return protocolWriteEvent(o.c, "message_stop", gin.H{"type": "message_stop"})
	}
	if o.protocol == generation.TextResponses && o.terminalResult != nil {
		return protocolWriteEvent(o.c, o.terminal, o.terminalResult)
	}
	if o.terminal != "done" {
		return errProtocolResponse
	}
	if o.protocol == generation.TextOpenAI && o.stream {
		return protocolWriteRaw(o.c, []byte("data: [DONE]\n\n"))
	}
	if o.finish == "" || o.usage == nil {
		return errProtocolResponse
	}
	if o.protocol == generation.TextOpenAI {
		o.c.JSON(http.StatusOK, gin.H{
			"object": "chat.completion", "id": o.id, "model": o.model, "created": o.created, "usage": o.usage,
			"choices": []gin.H{{"index": 0, "finish_reason": o.finish, "message": gin.H{"role": "assistant", "content": o.text.String()}}},
		})
		return nil
	}
	return o.completeAnthropic()
}

// Chat supplies input counters only at the terminal usage frame. Messages
// over Chat therefore supports synchronous output, not synthetic streaming.
func (o *protocolOutput) completeAnthropic() error {
	if o.stream {
		return errProtocolResponse
	}
	var u struct {
		Prompt *int64 `json:"prompt_tokens"`
		Output *int64 `json:"completion_tokens"`
		Detail struct {
			Read   *int64 `json:"cached_tokens"`
			Write  *int64 `json:"cache_write_tokens"`
			Create *int64 `json:"cached_creation_tokens"`
		} `json:"prompt_tokens_details"`
	}
	if json.Unmarshal(o.usage, &u) != nil || u.Prompt == nil || u.Output == nil || *u.Prompt < 0 || *u.Output < 0 {
		return errProtocolResponse
	}
	if u.Detail.Write != nil && u.Detail.Create != nil && *u.Detail.Write != *u.Detail.Create {
		return errProtocolResponse
	}
	if u.Detail.Write == nil {
		u.Detail.Write = u.Detail.Create
	}
	input := *u.Prompt
	usage := gin.H{"output_tokens": *u.Output}
	for kind, count := range map[string]*int64{"cache_read_input_tokens": u.Detail.Read, "cache_creation_input_tokens": u.Detail.Write} {
		if count != nil {
			if *count < 0 || *count > input {
				return errProtocolResponse
			}
			input -= *count
			usage[kind] = *count
		}
	}
	usage["input_tokens"] = input
	reason := "end_turn"
	if o.finish == "length" {
		reason = "max_tokens"
	}
	message := gin.H{"id": o.id, "type": "message", "role": "assistant", "model": o.model, "usage": usage, "stop_reason": reason, "stop_sequence": nil,
		"content": []gin.H{{"type": "text", "text": o.text.String()}}}
	o.c.JSON(http.StatusOK, message)
	return nil
}

func protocolEventData(frame []byte) (event string, data []byte) {
	var sawData bool
	for _, line := range bytes.Split(frame, []byte{'\n'}) {
		field, value, _ := bytes.Cut(bytes.TrimSuffix(line, []byte{'\r'}), []byte{':'})
		value = bytes.TrimPrefix(value, []byte{' '})
		switch string(field) {
		case "event":
			event = string(value)
		case "data":
			if sawData {
				data = append(data, '\n')
			}
			sawData = true
			data = append(data, value...)
		}
	}
	return event, data
}

func protocolWriteEvent(c *gin.Context, event string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if event == "" {
		return protocolWriteRaw(c, fmt.Appendf(nil, "data: %s\n\n", data))
	}
	return protocolWriteRaw(c, fmt.Appendf(nil, "event: %s\ndata: %s\n\n", event, data))
}

func protocolWriteRaw(c *gin.Context, data []byte) error {
	c.Header("Content-Type", "text/event-stream")
	c.Header("X-Accel-Buffering", "no")
	if _, err := c.Writer.Write(data); err != nil {
		return err
	}
	c.Writer.Flush()
	return nil
}
