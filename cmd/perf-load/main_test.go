package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestBuildSecondBodyHasExactContractMix(t *testing.T) {
	body, err := buildSecondBody(3)
	if err != nil {
		t.Fatalf("build body: %v", err)
	}

	var payload bulkPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if len(payload.Requests) != contractHitsPerSecond {
		t.Fatalf("requests = %d, want %d", len(payload.Requests), contractHitsPerSecond)
	}

	visitors := make(map[string]struct{}, contractHitsPerSecond)
	var pageviews, events, searches, carts, orders int
	for index, raw := range payload.Requests {
		values, err := url.ParseQuery(strings.TrimPrefix(raw, "?"))
		if err != nil {
			t.Fatalf("parse request %d: %v", index, err)
		}
		if values.Get("idsite") != "1" || values.Get("rec") != "1" {
			t.Fatalf("request %d has invalid required fields: %q", index, raw)
		}
		visitorID := values.Get("_id")
		if len(visitorID) != 16 {
			t.Fatalf("request %d visitor id = %q", index, visitorID)
		}
		visitors[visitorID] = struct{}{}

		switch {
		case values.Get("ec_id") != "":
			orders++
		case values.Get("idgoal") == "0":
			carts++
		case values.Get("e_a") != "":
			events++
		case values.Get("search") != "":
			searches++
		default:
			pageviews++
		}
	}

	if pageviews != 1100 || events != 200 || searches != 40 || carts != 7 || orders != 7 {
		t.Fatalf(
			"mix pageviews=%d events=%d searches=%d carts=%d orders=%d",
			pageviews,
			events,
			searches,
			carts,
			orders,
		)
	}
	if len(visitors) != 1347 {
		t.Fatalf("unique visitors = %d, want 1347", len(visitors))
	}
}

func TestValidateBulkResponseRequiresEveryHitTracked(t *testing.T) {
	if err := validateBulkResponse(200, []byte(`{"status":"success","tracked":1354,"invalid":0}`)); err != nil {
		t.Fatalf("valid response: %v", err)
	}
	if err := validateBulkResponse(200, []byte(`{"status":"success","tracked":1353,"invalid":1}`)); err == nil {
		t.Fatal("partial tracking response was accepted")
	}
	if err := validateBulkResponse(503, []byte(`{"status":"unavailable"}`)); err == nil {
		t.Fatal("HTTP 503 response was accepted")
	}
}
