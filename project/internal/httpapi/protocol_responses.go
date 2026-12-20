package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
)

func normalizeResponsesProtocolInput(body map[string]json.RawMessage) error {
	for _, key := range []string{"previous_response_id", "conversation", "prompt"} {
		if body[key] != nil {
			return errors.New("Responses is stateless: send context in input, without previous_response_id, conversation, or a stored prompt.")
		}
	}
	for _, key := range []string{"store", "background"} {
		if value := body[key]; value != nil && !bytes.Equal(value, []byte("false")) {
			return errors.New("Responses requires store and background to be false or omitted.")
		}
	}
	delete(body, "background")
	body["store"] = json.RawMessage(`false`)
	return nil
}

func (o *protocolOutput) responsesEvent(event string, data []byte) error {
	if !o.stream {
		return errProtocolResponse
	}
	obj, err := protocolObject(data)
	if err != nil {
		return err
	}
	var kind string
	if json.Unmarshal(obj["type"], &kind) != nil || kind == "" || event != "" && kind != event {
		return errProtocolResponse
	}
	if o.privateSkill {
		delete(obj, "instructions")
		delete(obj, "system")
	}
	var response map[string]json.RawMessage
	if raw := obj["response"]; raw != nil {
		response, err = protocolObject(raw)
		if err != nil {
			return err
		}
		o.rewriteIdentity(response)
		obj["response"], _ = json.Marshal(response)
	}
	if obj["response_id"] != nil {
		obj["response_id"], _ = json.Marshal(o.id)
	}
	switch kind {
	case "response.done":
		var status string
		if json.Unmarshal(response["status"], &status) != nil || status != "completed" && status != "incomplete" {
			return errProtocolResponse
		}
		kind = "response." + status
		obj["type"], _ = json.Marshal(kind)
		fallthrough
	case "response.completed", "response.incomplete":
		if response == nil {
			return errProtocolResponse
		}
		o.terminal, o.terminalResult = kind, obj
		return nil
	default:
		return protocolWriteEvent(o.c, kind, obj)
	}
}
