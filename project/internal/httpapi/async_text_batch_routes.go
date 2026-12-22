package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"ai-drama-studio-server/internal/apikey"
	"ai-drama-studio-server/internal/auth"
	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/jobs"
	"github.com/gin-gonic/gin"
)

const (
	asyncTextMaxItems       = 256
	asyncTextMaxBatchBytes  = 8 << 20
	asyncTextMaxItemBytes   = 64 << 10
	asyncTextMaxStatusBytes = 24 << 10
	asyncTextMaxResultBytes = 4 << 20
)

// AsyncTextBatchService is separate from the synchronous submission API. The
// service owns atomic capacity, scoped idempotency, and authorization checks.
type AsyncTextBatchService interface {
	AdmitAsyncText(context.Context, generation.SubmitRequest) (generation.AsyncTextAdmission, error)
	AsyncTextTaskStatuses(ctx context.Context, userID, keyID string, ids []string) ([]generation.AsyncTextTaskStatus, error)
	AsyncTextTaskResult(ctx context.Context, userID, keyID, id string) (generation.AsyncTextTaskResult, error)
}

// RegisterAsyncTextBatchRoutes installs no intake route on a read-only instance.
// The service independently checks its intake flag before any queue writes.
func RegisterAsyncTextBatchRoutes(router *gin.Engine, accept, read bool, service AsyncTextBatchService, keys protocolKeyAuthenticator) {
	if (!accept && !read) || service == nil || keys == nil {
		return
	}
	group := router.Group("/v1/text/batches", asyncTextAuthenticate(keys))
	if accept {
		group.POST("", serveAsyncTextBatch(service))
	}
	if read {
		registerAsyncTextReads(group, service, asyncTextKeyScope)
	}
}

// RegisterAsyncTextOwnerRoutes permits the active user session to read its own
// tasks regardless of which of its keys originally admitted them. It does not
// grant a session access to batch submission.
func RegisterAsyncTextOwnerRoutes(router *gin.Engine, enabled bool, service AsyncTextBatchService, authentication *auth.Service) {
	if !enabled || service == nil || authentication == nil {
		return
	}
	group := router.Group("/api/v1/text/batches", func(c *gin.Context) { c.Header("Cache-Control", "no-store") }, RequireUser(authentication))
	registerAsyncTextReads(group, service, asyncTextOwnerScope)
}

type asyncTextReadScope func(*gin.Context) (userID, keyID string)

func asyncTextKeyScope(c *gin.Context) (string, string) {
	actor := c.MustGet(generationKeyContext).(apikey.Key)
	return actor.UserID, actor.ID
}

func asyncTextOwnerScope(c *gin.Context) (string, string) { return UserID(c), "" }

func registerAsyncTextReads(group *gin.RouterGroup, service AsyncTextBatchService, scope asyncTextReadScope) {
	group.POST("/status", serveAsyncTextStatuses(service, scope))
	group.GET("/tasks/:id/result", serveAsyncTextResult(service, scope))
}

type asyncTextError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type asyncTextItemResponse struct {
	Index    int             `json:"index"`
	TaskID   string          `json:"task_id,omitempty"`
	Replayed bool            `json:"replayed,omitempty"`
	Error    *asyncTextError `json:"error,omitempty"`
}

func asyncTextAuthenticate(keys protocolKeyAuthenticator) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		secret, ok := protocolSecret(c, generation.TextOpenAI)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": asyncTextError{"invalid_api_key", "Invalid platform API key."}})
			return
		}
		actor, err := keys.Authenticate(c.Request.Context(), secret)
		if errors.Is(err, apikey.ErrInactive) || errors.Is(err, apikey.ErrNotFound) {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": asyncTextError{"invalid_api_key", "Invalid platform API key."}})
			return
		}
		if err != nil || actor.ID == "" || actor.UserID == "" {
			c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": asyncTextError{"service_unavailable", "Authentication is temporarily unavailable."}})
			return
		}
		c.Set(generationKeyContext, actor)
		c.Next()
	}
}

func readAsyncTextEnvelope(c *gin.Context, maxBytes int64, key string) (json.RawMessage, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes))
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			writeAsyncTextError(c, http.StatusRequestEntityTooLarge, "request_too_large", "The request is too large.")
		} else {
			writeAsyncTextError(c, http.StatusBadRequest, "invalid_request", "The request could not be read.")
		}
		return nil, false
	}
	fields, err := protocolObject(raw)
	if err != nil || len(fields) != 1 || fields[key] == nil {
		writeAsyncTextError(c, http.StatusBadRequest, "invalid_request", "Invalid batch request envelope.")
		return nil, false
	}
	return fields[key], true
}

func serveAsyncTextBatch(service AsyncTextBatchService) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw, ok := readAsyncTextEnvelope(c, asyncTextMaxBatchBytes, "items")
		if !ok {
			return
		}
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil || len(items) == 0 || len(items) > asyncTextMaxItems {
			writeAsyncTextError(c, http.StatusBadRequest, "invalid_batch_size", "Provide 1 to 256 batch items.")
			return
		}
		actor := c.MustGet(generationKeyContext).(apikey.Key)
		results := make([]asyncTextItemResponse, len(items))
		for i, rawItem := range items {
			item := &results[i]
			item.Index = i
			req, invalid := parseAsyncTextItem(rawItem)
			if invalid != nil {
				item.Error = invalid
				continue
			}
			req.UserID, req.KeyID = actor.UserID, actor.ID
			accepted, err := service.AdmitAsyncText(c.Request.Context(), req)
			if err != nil {
				_, code, msg := asyncTextServiceError(err)
				item.Error = &asyncTextError{code, msg}
			} else if !modelUUID.MatchString(accepted.TaskID) {
				item.Error = &asyncTextError{"service_unavailable", "The accepted task could not be confirmed. Retry the same item key."}
			} else {
				item.TaskID = accepted.TaskID
				item.Replayed = accepted.Replayed
			}
		}
		// A well-formed envelope always returns one result per item. Clients may
		// safely retry even accepted items using their original idempotency keys.
		c.JSON(http.StatusOK, gin.H{"items": results})
	}
}

func parseAsyncTextItem(raw json.RawMessage) (generation.SubmitRequest, *asyncTextError) {
	var req generation.SubmitRequest
	if len(raw) > asyncTextMaxItemBytes {
		return req, &asyncTextError{"item_too_large", "The batch item is too large."}
	}
	fields, err := protocolObject(raw)
	if err != nil || len(fields) != 3 || fields["body"] == nil {
		return req, &asyncTextError{"invalid_item", "Provide idempotency_key, protocol and body for each item."}
	}
	var key, protocol string
	if json.Unmarshal(fields["idempotency_key"], &key) != nil || key == "" || len(key) > 128 || strings.TrimSpace(key) != key || strings.ContainsAny(key, "\r\n\x00,") {
		return req, &asyncTextError{"invalid_idempotency_key", "Invalid item idempotency key."}
	}
	if json.Unmarshal(fields["protocol"], &protocol) != nil || protocol != "chat_completions" {
		return req, &asyncTextError{"unsupported_protocol", "Only the chat_completions protocol is supported for async batches."}
	}
	input, err := parseTextProtocolInput(fields["body"], generation.TextOpenAI)
	if err != nil {
		return req, &asyncTextError{"invalid_request", "Invalid Chat Completions request body."}
	}
	if input.stream {
		return req, &asyncTextError{"unsupported_streaming", "Async batches support non-streaming requests only."}
	}
	if input.skill != nil || !asyncTextPlainBody(input.body) {
		return req, &asyncTextError{"unsupported_features", "Async batches support only plain-text, single-output Chat Completions without tools, attachments or Skills."}
	}
	// The service resolves the accepted public model lazily after checking for
	// replay by original call name. A rename or catalog error must not lose an
	// already accepted receipt for the authenticated owner and Key.
	return generation.SubmitRequest{ModelID: input.model, Capability: "text", IdempotencyKey: key, Body: input.body, TextProtocol: generation.TextOpenAI}, nil
}

func asyncTextPlainBody(raw json.RawMessage) bool {
	fields, err := protocolObject(raw)
	if err != nil {
		return false
	}
	for field := range fields {
		switch field {
		case "stream", "messages", "max_tokens", "max_completion_tokens", "temperature", "top_p", "presence_penalty", "frequency_penalty", "stop", "seed", "reasoning_effort":
		case "n":
			var count int
			if json.Unmarshal(fields[field], &count) != nil || count != 1 {
				return false
			}
		default:
			return false
		}
	}
	var messages []json.RawMessage
	if json.Unmarshal(fields["messages"], &messages) != nil || len(messages) == 0 {
		return false
	}
	for _, rawMessage := range messages {
		message, err := protocolObject(rawMessage)
		if err != nil || len(message) != 2 {
			return false
		}
		var role string
		var content *string
		if json.Unmarshal(message["role"], &role) != nil || json.Unmarshal(message["content"], &content) != nil || content == nil {
			return false
		}
		switch role {
		case "system", "developer", "user", "assistant":
		default:
			return false
		}
	}
	return true
}

func serveAsyncTextStatuses(service AsyncTextBatchService, scope asyncTextReadScope) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, keyID := scope(c)
		if userID == "" {
			writeAsyncTextError(c, http.StatusUnauthorized, "invalid_identity", "A valid authenticated identity is required.")
			return
		}
		raw, ok := readAsyncTextEnvelope(c, asyncTextMaxStatusBytes, "task_ids")
		if !ok {
			return
		}
		var ids []string
		if json.Unmarshal(raw, &ids) != nil || len(ids) == 0 || len(ids) > asyncTextMaxItems {
			writeAsyncTextError(c, http.StatusBadRequest, "invalid_task_ids", "Provide 1 to 256 task IDs.")
			return
		}
		seen := make(map[string]struct{}, len(ids))
		for i, id := range ids {
			if !modelUUID.MatchString(id) {
				writeAsyncTextError(c, http.StatusBadRequest, "invalid_task_ids", "Task IDs must be valid UUIDs.")
				return
			}
			ids[i] = strings.ToLower(id)
			if _, duplicate := seen[ids[i]]; duplicate {
				writeAsyncTextError(c, http.StatusBadRequest, "invalid_task_ids", "Task IDs must not be repeated.")
				return
			}
			seen[ids[i]] = struct{}{}
		}
		items, err := service.AsyncTextTaskStatuses(c.Request.Context(), userID, keyID, ids)
		if err != nil {
			status, code, msg := asyncTextServiceError(err)
			writeAsyncTextError(c, status, code, msg)
			return
		}
		filtered := make([]generation.AsyncTextTaskStatus, 0, len(ids))
		for _, item := range items {
			id := strings.ToLower(item.TaskID)
			if _, requested := seen[id]; requested {
				filtered = append(filtered, item)
				delete(seen, id)
			}
		}
		c.JSON(http.StatusOK, gin.H{"items": filtered})
	}
}

func serveAsyncTextResult(service AsyncTextBatchService, scope asyncTextReadScope) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, keyID := scope(c)
		if userID == "" {
			writeAsyncTextError(c, http.StatusUnauthorized, "invalid_identity", "A valid authenticated identity is required.")
			return
		}
		id := strings.ToLower(c.Param("id"))
		if !modelUUID.MatchString(id) {
			writeAsyncTextError(c, http.StatusNotFound, "task_not_found", "The task was not found.")
			return
		}
		result, err := service.AsyncTextTaskResult(c.Request.Context(), userID, keyID, id)
		if err != nil {
			status, code, msg := asyncTextServiceError(err)
			writeAsyncTextError(c, status, code, msg)
			return
		}
		if !strings.EqualFold(result.TaskID, id) || !utf8.ValidString(result.Text) || len(result.Text) > asyncTextMaxResultBytes {
			writeAsyncTextError(c, http.StatusServiceUnavailable, "service_unavailable", "The task result could not be confirmed.")
			return
		}
		c.JSON(http.StatusOK, result)
	}
}

func asyncTextServiceError(err error) (int, string, string) {
	switch {
	case errors.Is(err, jobs.ErrNotFound):
		return http.StatusNotFound, "task_not_found", "The task was not found."
	case errors.Is(err, apikey.ErrNotFound), errors.Is(err, apikey.ErrInactive):
		return http.StatusUnauthorized, "invalid_api_key", "Invalid platform API key."
	case errors.Is(err, generation.ErrAsyncResultExpired):
		return http.StatusGone, "result_expired", "The saved result has expired."
	case errors.Is(err, generation.ErrAsyncResultPending):
		return http.StatusConflict, "result_unavailable", "The task does not currently have a readable result. Check its status."
	case errors.Is(err, generation.ErrAsyncQueueFull):
		return http.StatusTooManyRequests, "queue_full", "The queue is full. Retry this item using the same idempotency key."
	case errors.Is(err, generation.ErrAsyncQueueConflict):
		return http.StatusConflict, "idempotency_conflict", "This idempotency key conflicts with an earlier request."
	case errors.Is(err, generation.ErrAsyncQueueInput):
		return http.StatusBadRequest, "invalid_request", "The request could not be accepted."
	default:
		return protocolGenerationError(err)
	}
}

func writeAsyncTextError(c *gin.Context, status int, code, message string) {
	c.JSON(status, gin.H{"error": asyncTextError{code, message}})
}
