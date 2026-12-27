package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

type protocolKeyAuthenticator interface {
	Authenticate(context.Context, string) (apikey.Key, error)
}

type protocolTextSubmitter interface {
	Submit(context.Context, generation.SubmitRequest, func([]byte) error) (generation.SubmitResult, error)
}

// RegisterTextProtocolRoutes installs the standalone Key-authenticated Chat
// Completions and Messages API. These routes never use a browser session.
func RegisterTextProtocolRoutes(router *gin.Engine, service protocolTextSubmitter, keys protocolKeyAuthenticator, catalog ...models.PublicStore) {
	if service == nil || keys == nil {
		return
	}
	group := router.Group("/v1")
	if len(catalog) != 0 {
		group.Use(withPublicModelNames(catalog[0]))
	}
	group.POST("/chat/completions", serveTextProtocol(service, keys, generation.TextOpenAI))
	group.POST("/messages", serveTextProtocol(service, keys, generation.TextAnthropic))
	group.POST("/responses", serveTextProtocol(service, keys, generation.TextResponses))
}

func serveTextProtocol(service protocolTextSubmitter, keys protocolKeyAuthenticator, protocol generation.TextProtocol) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		requestID := rand.Text()
		c.Header("Request-Id", "req_"+requestID)
		rejectInput := func(code, message string) {
			// These messages are fixed validator diagnostics, not request data.
			slog.InfoContext(c.Request.Context(), "text request validation rejected", "route", safeRoute(c),
				"request_id", "req_"+requestID, "status", http.StatusBadRequest, "code", code, "reason", message)
			writeProtocolError(c, protocol, http.StatusBadRequest, code, message)
		}
		secret, ok := protocolSecret(c, protocol)
		if !ok {
			writeProtocolError(c, protocol, http.StatusUnauthorized, "invalid_api_key", "Invalid platform API key.")
			return
		}
		actor, err := keys.Authenticate(c.Request.Context(), secret)
		if err != nil {
			if errors.Is(err, apikey.ErrNotFound) || errors.Is(err, apikey.ErrInactive) {
				writeProtocolError(c, protocol, http.StatusUnauthorized, "invalid_api_key", "Invalid platform API key.")
			} else {
				writeProtocolError(c, protocol, http.StatusServiceUnavailable, "service_unavailable", "Authentication is temporarily unavailable.")
			}
			return
		}
		var raw []byte
		defer func() { logRejectedGeneration(c, "req_"+requestID, string(protocol), raw, nil) }()
		if protocol == generation.TextAnthropic && (!protocolHeaderEquals(c.Request.Header, "Anthropic-Version", "2023-06-01") || len(c.Request.Header.Values("Anthropic-Beta")) != 0) {
			rejectInput("unsupported_version", "Use anthropic-version: 2023-06-01. Anthropic beta headers are not supported.")
			return
		}
		defer trackAIRequest(c, "text")()
		idempotencyKey := "protocol_" + requestID
		if header := c.Request.Header.Values("Idempotency-Key"); len(header) != 0 {
			if len(header) != 1 || header[0] == "" || len(header[0]) > 128 || strings.TrimSpace(header[0]) != header[0] || strings.ContainsAny(header[0], "\r\n\x00,") {
				rejectInput("invalid_idempotency_key", "Invalid Idempotency-Key header.")
				return
			}
			idempotencyKey = header[0]
		}
		raw, err = readGenerationBody(c)
		if err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				writeProtocolError(c, protocol, http.StatusRequestEntityTooLarge, "request_too_large", generationBodyTooLarge)
			} else {
				rejectInput("invalid_request", "The request could not be read.")
			}
			return
		}
		input, err := parseTextProtocolInput(raw, protocol)
		if err != nil {
			rejectInput("invalid_request", err.Error())
			return
		}
		model, err := resolveAcceptedPublicModel(c, input.model)
		if err != nil {
			status, code, message := protocolGenerationError(err)
			writeProtocolError(c, protocol, status, code, message)
			return
		}
		publicModel, err := displayAcceptedModelName(c, input.model, model)
		if err != nil {
			status, code, message := protocolGenerationError(err)
			writeProtocolError(c, protocol, status, code, message)
			return
		}
		c.Header("Idempotency-Key", idempotencyKey)
		id := "chatcmpl-" + requestID
		if protocol == generation.TextAnthropic {
			id = "msg_" + requestID
		} else if protocol == generation.TextResponses {
			id = "resp_" + requestID
		}
		out := &protocolOutput{c: c, protocol: protocol, stream: input.stream, includeUsage: input.includeUsage, privateSkill: input.skill != nil || input.creativeContext != nil, model: publicModel, id: id, created: time.Now().Unix()}
		result, err := service.Submit(c.Request.Context(), generation.SubmitRequest{
			UserID: actor.UserID, KeyID: actor.ID, ModelID: model.LegacyID, AcceptedModel: model, Capability: "text", IdempotencyKey: idempotencyKey,
			Body: input.body, TextProtocol: protocol, Skill: input.skill, CreativeContext: input.creativeContext,
			TextProtocolJob: func(jobID string) { c.Header("X-Generation-Job-Id", jobID) },
			TextSkillManifest: func(headers map[string]string) {
				for name, value := range headers {
					c.Header(name, value)
				}
			},
			TextOutputCapped:       func(limit uint64) { c.Header("X-Effective-Max-Output-Tokens", strconv.FormatUint(limit, 10)) },
			TextStreamBytesWritten: c.Writer.Size,
		}, out.receive)
		if result.JobID != "" && !c.Writer.Written() {
			c.Header("X-Generation-Job-Id", result.JobID)
		}
		switch {
		case result.Replayed:
			writeProtocolError(c, protocol, http.StatusConflict, "idempotency_replay", "This request was already submitted. Text output is not retained for replay.")
		case out.err != nil || errors.Is(err, generation.ErrTextProtocolOutput):
			writeProtocolError(c, protocol, http.StatusBadGateway, "invalid_upstream_response", "The upstream response could not be delivered in this protocol.")
		case result.TextProtocolComplete || err == nil && result.Status == string(generation.Succeeded):
			// Persisted completion and settlement are separate. Do not provoke
			// SDK retries just because reporting upstream usage is delayed.
			if err := out.complete(); err != nil && c.Request.Context().Err() == nil {
				writeProtocolError(c, protocol, http.StatusBadGateway, "invalid_upstream_response", "The upstream response could not be delivered in this protocol.")
			}
		case err != nil:
			if result.UpstreamHTTPStatus != 0 && len(result.UpstreamErrorBody) > 0 {
				status, code, message, param := publicUpstreamTextError(result.UpstreamHTTPStatus, result.UpstreamErrorBody)
				writeProtocolError(c, protocol, status, code, message, param)
				return
			}
			var invalid *generation.TextParameterError
			if protocol == generation.TextOpenAI && errors.As(err, &invalid) {
				slog.InfoContext(c.Request.Context(), "chat request rejected", "model", publicModel, "code", "invalid_request", "param", invalid.Param, "reason", invalid.Message)
				writeProtocolError(c, protocol, http.StatusBadRequest, "invalid_request", invalid.Message, invalid.Param)
				return
			}
			status, code, message := protocolGenerationError(err)
			if protocol == generation.TextOpenAI {
				slog.InfoContext(c.Request.Context(), "chat request rejected", "model", publicModel, "status", status, "code", code, "job_id", result.JobID, "cause_type", fmt.Sprintf("%T", err))
			}
			writeProtocolError(c, protocol, status, code, message)
		default:
			writeProtocolError(c, protocol, http.StatusBadGateway, "reconciliation_required", "The generation could not be confirmed. Check its status before retrying.")
		}
	}
}

func publicUpstreamTextError(status int, raw []byte) (int, string, string, string) {
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	var detail struct {
		Type    string `json:"type"`
		Code    string `json:"code"`
		Message string `json:"message"`
		Param   string `json:"param"`
		Field   string `json:"field"`
	}
	if json.Unmarshal(raw, &envelope) == nil && len(envelope.Error) > 0 && json.Unmarshal(envelope.Error, &detail) == nil {
	} else if json.Unmarshal(raw, &detail) != nil {
		detail = struct {
			Type    string `json:"type"`
			Code    string `json:"code"`
			Message string `json:"message"`
			Param   string `json:"param"`
			Field   string `json:"field"`
		}{}
	}
	code := publicErrorAtom(detail.Code, 64)
	if code == "" {
		code = "upstream_rejected_request"
	}
	message := publicErrorMessage(detail.Message)
	if message == "" {
		message = "The upstream rejected this request."
	}
	param := publicErrorAtom(detail.Param, 64)
	if param == "" {
		param = publicErrorAtom(detail.Field, 64)
	}
	if status < 400 || status > 499 || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests {
		return http.StatusBadGateway, "upstream_error", "The generation service rejected this request.", ""
	}
	return status, code, message, param
}

func publicErrorAtom(value string, maximum int) string {
	if len(value) == 0 || len(value) > maximum {
		return ""
	}
	for _, r := range value {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') {
			return ""
		}
	}
	return value
}

func publicErrorMessage(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 512 || strings.ContainsAny(value, "\r\n\x00") || strings.Contains(value, "Bearer ") || strings.Contains(value, "sk-") {
		return ""
	}
	return value
}

func protocolHeaderEquals(header http.Header, name, value string) bool {
	values := header.Values(name)
	return len(values) == 1 && values[0] == value
}

func protocolSecret(c *gin.Context, protocol generation.TextProtocol) (string, bool) {
	auth := c.Request.Header.Values("Authorization")
	key := c.Request.Header.Values("X-Api-Key")
	if protocol == generation.TextAnthropic && len(key) == 1 && len(auth) == 0 {
		return key[0], apikey.ValidSecret(key[0])
	}
	if len(auth) != 1 || len(key) != 0 {
		return "", false
	}
	scheme, secret, ok := strings.Cut(auth[0], " ")
	return secret, ok && strings.EqualFold(scheme, "Bearer") && apikey.ValidSecret(secret)
}

type protocolTextInput struct {
	model                string
	stream, includeUsage bool
	body                 json.RawMessage
	skill                *generation.SkillContext
	creativeContext      *generation.CreativeContext
}

func protocolObject(raw []byte) (map[string]json.RawMessage, error) {
	var invalid = errors.New("Expected a JSON object with unique property names.")
	if !utf8.Valid(raw) {
		return nil, invalid
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := decoder.Token(); err != nil || tok != json.Delim('{') {
		return nil, invalid
	}
	fields := make(map[string]json.RawMessage)
	for decoder.More() {
		tok, err := decoder.Token()
		key, ok := tok.(string)
		if err != nil || !ok || fields[key] != nil {
			return nil, invalid
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, invalid
		}
		fields[key] = value
	}
	if tok, err := decoder.Token(); err != nil || tok != json.Delim('}') {
		return nil, invalid
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, invalid
	}
	return fields, nil
}

func parseTextProtocolInput(raw []byte, protocol generation.TextProtocol) (protocolTextInput, error) {
	var input protocolTextInput
	body, err := protocolObject(raw)
	if err != nil {
		return input, err
	}
	if protocol == generation.TextOpenAI {
		input.skill, err = takeGatewaySkill(body)
		if err == nil {
			input.creativeContext, err = takeCreativeContext(body)
		}
	} else {
		err = rejectSkillOutsideChat(body)
	}
	if err != nil {
		return input, err
	}
	for key := range body {
		// Alternate casing must not bypass platform-owned fields or disagree
		// with upstream decoders which accept case-insensitive aliases.
		switch lower := strings.ToLower(key); lower {
		case "model", "stream", "stream_options", "messages", "max_tokens", "max_completion_tokens":
			if key != lower {
				return input, errors.New("Use standard lowercase request field names.")
			}
		}
	}
	if json.Unmarshal(body["model"], &input.model) != nil || input.model == "" || len(input.model) > 200 || strings.TrimSpace(input.model) != input.model || strings.ContainsRune(input.model, 0) {
		return input, errors.New("A valid public model ID is required.")
	}
	delete(body, "model")
	if stream := body["stream"]; stream != nil {
		if !bytes.Equal(stream, []byte("true")) && !bytes.Equal(stream, []byte("false")) {
			return input, errors.New("stream must be a boolean.")
		}
		input.stream = bytes.Equal(stream, []byte("true"))
	} else {
		body["stream"] = json.RawMessage(`false`)
	}
	if protocol == generation.TextResponses {
		if err := normalizeResponsesProtocolInput(body); err != nil {
			return input, err
		}
		input.body, err = json.Marshal(body)
		return input, err
	}
	var messages []json.RawMessage
	if json.Unmarshal(body["messages"], &messages) != nil || len(messages) == 0 {
		return input, errors.New("messages must be a non-empty array.")
	}
	for _, message := range messages {
		if _, err := protocolObject(message); err != nil {
			return input, errors.New("Each message must be an object with unique property names.")
		}
	}
	var limit int64
	if tokens := body["max_tokens"]; tokens != nil {
		if json.Unmarshal(tokens, &limit) != nil || limit <= 0 || body["max_completion_tokens"] != nil {
			return input, errors.New("Specify at most one positive output token limit.")
		}
	}
	if tokens := body["max_completion_tokens"]; tokens != nil {
		if protocol == generation.TextAnthropic || json.Unmarshal(tokens, &limit) != nil || limit <= 0 {
			return input, errors.New("Invalid max_completion_tokens.")
		}
	}
	if protocol == generation.TextAnthropic && body["max_tokens"] == nil {
		return input, errors.New("max_tokens is required.")
	}
	if options := body["stream_options"]; options != nil {
		if protocol != generation.TextOpenAI || !input.stream {
			return input, errors.New("stream_options is only valid for streaming Chat Completions.")
		}
		fields, err := protocolObject(options)
		if err != nil {
			return input, err
		}
		if usage := fields["include_usage"]; usage != nil {
			if !bytes.Equal(usage, []byte("true")) && !bytes.Equal(usage, []byte("false")) {
				return input, errors.New("include_usage must be a boolean.")
			}
			input.includeUsage = bytes.Equal(usage, []byte("true"))
		}
	}
	input.body, err = json.Marshal(body)
	return input, err
}

func protocolGenerationError(err error) (int, string, string) {
	status, code, _ := generationErrorDetails(err)
	switch {
	case errors.Is(err, generation.ErrProtocolStreaming):
		return http.StatusBadRequest, "streaming_unavailable", "Streaming Messages requires a model with native Anthropic transport. Set stream to false for this model."
	case errors.Is(err, generation.ErrModelStreamingUnavailable):
		return http.StatusBadRequest, "streaming_unavailable", "This model does not support streaming on this endpoint. Set stream to false or select a streaming-capable model."
	case errors.Is(err, generation.ErrXiaoxiaoBillingTermsUnavailable):
		return status, "model_billing_unavailable", "The model is temporarily unavailable. Contact the platform operator to verify its billing configuration."
	case errors.Is(err, generation.ErrAdmission), errors.Is(err, apikey.ErrModel), errors.Is(err, models.ErrPublicModelNotFound):
		return http.StatusNotFound, "model_not_found", "The model is unavailable for this API key and capability."
	case code == "SKILL_OPTION_UNAVAILABLE":
		return http.StatusBadRequest, "skill_option_unavailable", "The selected Skill is unavailable. Reload the Skill options."
	case status == http.StatusUnprocessableEntity:
		return http.StatusBadRequest, "invalid_request", "This model does not accept the supplied parameters or protocol features."
	case errors.Is(err, generation.ErrPriorUsagePending):
		return http.StatusConflict, "prior_usage_pending", "A previous request on this API key is still running or awaiting reconciliation. Check the task status before retrying. Your quota is not exhausted."
	case status == http.StatusConflict && errors.Is(err, apikey.ErrLimit):
		return http.StatusTooManyRequests, "insufficient_quota", "The API key does not have enough remaining budget for this request."
	case status == http.StatusPaymentRequired:
		return http.StatusTooManyRequests, "insufficient_quota", "The wallet does not have enough available credit for this request."
	case errors.Is(err, generation.ErrReconciliation):
		return http.StatusBadGateway, "reconciliation_required", "The generation could not be confirmed. Check its status before retrying."
	case status == http.StatusConflict:
		return status, "idempotency_conflict", "This idempotency key conflicts with an earlier request."
	case status >= 500:
		return status, strings.ToLower(code), "The generation service is temporarily unavailable."
	default:
		return status, strings.ToLower(code), "The request could not be completed."
	}
}

func writeProtocolError(c *gin.Context, protocol generation.TextProtocol, status int, code, message string, field ...string) {
	c.Set("generation_error_code", code)
	var value gin.H
	if protocol == generation.TextAnthropic {
		kind := "invalid_request_error"
		switch status {
		case http.StatusUnauthorized:
			kind = "authentication_error"
		case http.StatusNotFound:
			kind = "not_found_error"
		case http.StatusRequestEntityTooLarge:
			kind = "request_too_large"
		case http.StatusTooManyRequests:
			kind = "rate_limit_error"
		default:
			if status >= 500 {
				kind = "api_error"
			}
		}
		value = gin.H{"type": "error", "error": gin.H{"type": kind, "message": message}, "request_id": c.Writer.Header().Get("Request-Id")}
	} else {
		kind := "invalid_request_error"
		if status >= 500 {
			kind = "server_error"
		} else if status == http.StatusTooManyRequests {
			if code == "rate_limit_exceeded" {
				kind = "rate_limit_error"
			} else {
				kind = "insufficient_quota"
			}
		}
		var param any
		if len(field) != 0 && field[0] != "" {
			param = field[0]
		}
		value = gin.H{"error": gin.H{"type": kind, "code": code, "message": message, "param": param}}
	}
	if c.Writer.Written() {
		event := ""
		if protocol == generation.TextAnthropic {
			event = "error"
		}
		if protocol == generation.TextResponses {
			event = "error"
			value = gin.H{"type": "error", "code": code, "message": message, "param": nil}
		}
		_ = protocolWriteEvent(c, event, value)
		return
	}
	c.JSON(status, value)
}
