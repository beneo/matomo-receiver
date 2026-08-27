package dto

import (
	"encoding/json"
	"testing"
)

func TestErrorJSONEscapesDynamicMessageAndRequestID(t *testing.T) {
	response := ErrorJSON(400, "order \"E2E-ORDER-1\" already exists\nretry", "request-\"quoted\"")
	if !json.Valid(response.Body) {
		t.Fatalf("error response is invalid JSON: %s", response.Body)
	}
	var body struct {
		Error     string `json:"error"`
		RequestID string `json:"request_id"`
	}
	if err := json.Unmarshal(response.Body, &body); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if body.Error != "order \"E2E-ORDER-1\" already exists\nretry" || body.RequestID != "request-\"quoted\"" {
		t.Fatalf("decoded error response = %+v", body)
	}
}
