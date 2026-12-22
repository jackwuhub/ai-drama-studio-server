package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strings"

	"ai-drama-studio-server/internal/generation"
	"ai-drama-studio-server/internal/models"
	"github.com/gin-gonic/gin"
)

type geminiModelLookup func(context.Context, string, string, string) (models.PublicModel, error)

// Gemini uses one resource path for text and images. Resolve the Key-allowed
// model's published capability, not its suffix or a guess based on payload.
func registerGeminiGateway(group *gin.RouterGroup, text protocolTextSubmitter, images RawMediaService, lookup geminiModelLookup, lookupByOffering ...geminiModelLookup) {
	group.POST("/models/:action", func(c *gin.Context) {
		model, action, ok := strings.Cut(c.Param("action"), ":")
		if !ok || model == "" || len(model) > 160 || strings.ContainsAny(model, "/?#\\") ||
			(action != "generateContent" && action != "streamGenerateContent") {
			geminiGatewayError(c, 404, "NOT_FOUND", "Model or method not found.")
			return
		}
		userID, keyID := generationActor(c)
		if keyID == "" || userID == "" {
			geminiGatewayError(c, 401, "UNAUTHENTICATED", "Invalid platform API key.")
			return
		}
		accepted, err := resolveAcceptedPublicModel(c, model)
		if errors.Is(err, models.ErrPublicModelNotFound) {
			geminiGatewayError(c, 404, "NOT_FOUND", "Model or method not found.")
			return
		}
		if err != nil {
			geminiGatewayError(c, 503, "UNAVAILABLE", "Model catalog unavailable.")
			return
		}
		selectedLookup, lookupID := lookup, accepted.LegacyID
		if accepted.OfferingID != "" && len(lookupByOffering) != 0 {
			selectedLookup, lookupID = lookupByOffering[0], accepted.OfferingID
		}
		item, err := selectedLookup(c.Request.Context(), userID, keyID, lookupID)
		if err != nil && !errors.Is(err, models.ErrPublicModelNotFound) {
			geminiGatewayError(c, 503, "UNAVAILABLE", "Model catalog unavailable.")
			return
		}
		streaming := action == "streamGenerateContent"
		for _, api := range item.API {
			if api.Protocol != "gemini_generate_content" || api.Streaming != streaming {
				continue
			}
			if item.Capability == "text" {
				submitGeminiText(c, text, accepted, streaming)
				return
			}
			if images != nil && !streaming && (item.Capability == "image_generation" || item.Capability == "image_edit") {
				rawMediaSubmitForModel(images, generation.RawGeminiImage, accepted)(c)
				return
			}
		}
		geminiGatewayError(c, 404, "NOT_FOUND", "Model or method not found.")
	})
}

func submitGeminiText(c *gin.Context, service protocolTextSubmitter, model models.AcceptedModel, streaming bool) {
	userID, keyID := generationActor(c)
	if keyID == "" || userID == "" {
		geminiGatewayError(c, 401, "UNAUTHENTICATED", "Invalid platform API key.")
		return
	}
	defer trackAIRequest(c, "text")()
	contentType, _, mimeErr := mime.ParseMediaType(c.GetHeader("Content-Type"))
	encoding := c.GetHeader("Content-Encoding")
	if mimeErr != nil || contentType != "application/json" || (encoding != "" && encoding != "identity") ||
		(streaming && c.Request.URL.RawQuery != "alt=sse") || (!streaming && c.Request.URL.RawQuery != "") {
		geminiGatewayError(c, 400, "INVALID_ARGUMENT", "Use JSON; for streaming specify ?alt=sse.")
		return
	}
	idem := "gemini_" + rand.Text()
	if values := c.Request.Header.Values("Idempotency-Key"); len(values) != 0 {
		if len(values) != 1 || values[0] == "" || len(values[0]) > 128 || strings.TrimSpace(values[0]) != values[0] || strings.ContainsAny(values[0], "\r\n\x00,") {
			geminiGatewayError(c, 400, "INVALID_ARGUMENT", "Invalid Idempotency-Key header.")
			return
		}
		idem = values[0]
	}
	raw, err := readGenerationBody(c)
	if err != nil {
		var limit *http.MaxBytesError
		if errors.As(err, &limit) {
			geminiGatewayError(c, http.StatusRequestEntityTooLarge, "RESOURCE_EXHAUSTED", generationBodyTooLarge)
		} else {
			geminiGatewayError(c, http.StatusBadRequest, "INVALID_ARGUMENT", "Request body could not be read.")
		}
		return
	}
	body, err := generation.DecodeRawMediaObject(raw)
	if err != nil || body["stream"] != nil || body["model"] != nil {
		geminiGatewayError(c, 400, "INVALID_ARGUMENT", "Send a Gemini request object without model or stream fields.")
		return
	}
	skill, err := takeGatewaySkill(body)
	if err != nil {
		geminiGatewayError(c, 400, "INVALID_ARGUMENT", err.Error())
		return
	}
	body["stream"], _ = json.Marshal(streaming)
	payload, _ := json.Marshal(body)
	c.Header("Idempotency-Key", idem)
	var reply []byte
	var outputErr error
	var frames int
	var terminalFrames [][]byte
	writeFrame := func(data []byte) error {
		c.Header("Content-Type", "text/event-stream")
		c.Header("X-Accel-Buffering", "no")
		_, err := fmt.Fprintf(c.Writer, "data: %s\n\n", data)
		c.Writer.Flush()
		return err
	}
	result, err := service.Submit(c.Request.Context(), generation.SubmitRequest{
		UserID: userID, KeyID: keyID, ModelID: model.LegacyID, AcceptedModel: model, Capability: "text", IdempotencyKey: idem,
		TextProtocol: generation.TextGemini, Body: payload, Skill: skill,
		TextProtocolJob:        func(id string) { c.Header("X-Generation-Job-Id", id) },
		TextStreamBytesWritten: c.Writer.Size,
	}, func(raw []byte) error {
		frame := bytes.TrimSpace(raw)
		data := frame
		if streaming {
			data = nil
			for _, line := range bytes.Split(frame, []byte("\n")) {
				if value, found := bytes.CutPrefix(bytes.TrimSuffix(line, []byte("\r")), []byte("data:")); found {
					data = append(data, bytes.TrimSpace(value)...)
					data = append(data, '\n')
				}
			}
			if len(data) == 0 {
				outputErr = generation.ErrReconciliation
				return outputErr
			}
		}
		var object map[string]json.RawMessage
		if json.Unmarshal(data, &object) != nil || object == nil || (!streaming && reply != nil) || object["error"] != nil {
			outputErr = generation.ErrReconciliation
			return outputErr
		}
		delete(object, "responseId")
		delete(object, "modelVersion")
		if skill != nil {
			delete(object, "systemInstruction")
			delete(object, "system_instruction")
		}
		reply, _ = json.Marshal(object)
		frames++
		if !streaming {
			return nil
		}
		var candidates []struct {
			Finish string `json:"finishReason"`
		}
		_ = json.Unmarshal(object["candidates"], &candidates)
		done := object["promptFeedback"] != nil
		for _, candidate := range candidates {
			done = done || candidate.Finish != "" && candidate.Finish != "FINISH_REASON_UNSPECIFIED"
		}
		if len(terminalFrames) > 0 || done {
			// These frames can terminate an SDK's stream; release only once the
			// upstream body ended cleanly and the result evidence was saved.
			terminalFrames = append(terminalFrames, reply)
			return nil
		}
		return writeFrame(reply)
	})
	if !c.Writer.Written() && result.JobID != "" {
		c.Header("X-Generation-Job-Id", result.JobID)
	}
	switch {
	case result.Replayed:
		geminiGatewayError(c, 409, "ALREADY_EXISTS", "This request was already submitted. Text output is not retained for replay.")
	case outputErr != nil:
		geminiGatewayError(c, 502, "UNAVAILABLE", "Upstream result could not be delivered.")
	case err != nil && !result.TextProtocolComplete:
		setTextQuotaRetry(c, err)
		status, _, message := protocolGenerationError(err)
		geminiGatewayError(c, status, geminiStatus(status), message)
	case frames == 0 || (result.Status != string(generation.Succeeded) && !result.TextProtocolComplete):
		geminiGatewayError(c, 502, "UNAVAILABLE", "Check job status before retrying.")
	case !streaming:
		c.Data(200, "application/json", reply)
	default:
		for _, frame := range terminalFrames {
			if writeFrame(frame) != nil {
				return
			}
		}
	}
}

func geminiStatus(status int) string {
	switch status {
	case 404:
		return "NOT_FOUND"
	case 409:
		return "ALREADY_EXISTS"
	case 429:
		return "RESOURCE_EXHAUSTED"
	case 401:
		return "UNAUTHENTICATED"
	case 403:
		return "PERMISSION_DENIED"
	}
	if status >= 500 {
		return "UNAVAILABLE"
	}
	return "INVALID_ARGUMENT"
}

func geminiGatewayError(c *gin.Context, status int, code, message string) {
	value := gin.H{"error": gin.H{"code": status, "status": code, "message": message}}
	if c.Writer.Written() {
		_ = protocolWriteEvent(c, "", value)
		return
	}
	c.JSON(status, value)
}
