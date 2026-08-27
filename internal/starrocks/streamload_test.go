package starrocks

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStreamLoadKeepsContractAcrossCrossHostRedirect(t *testing.T) {
	var gotAuth, gotLabel, gotStrict, gotFilterRatio string
	var gotBody []byte

	be := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		gotAuth = request.Header.Get("Authorization")
		gotLabel = request.Header.Get("label")
		gotStrict = request.Header.Get("strict_mode")
		gotFilterRatio = request.Header.Get("max_filter_ratio")
		gotBody, _ = io.ReadAll(request.Body)
		_, _ = io.WriteString(w, `{"Status":"Success","Label":"batch-1-link","NumberTotalRows":1,"NumberLoadedRows":1}`)
	}))
	t.Cleanup(be.Close)

	fe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		http.Redirect(w, request, be.URL+request.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(fe.Close)

	client := NewStreamLoadClient(StreamLoadConfig{
		FEAddr:         strings.Replace(strings.TrimPrefix(fe.URL, "http://"), "127.0.0.1", "localhost", 1),
		DB:             "matomo",
		User:           "receiver",
		Password:       "secret",
		StrictMode:     true,
		MaxFilterRatio: 0,
	})
	t.Cleanup(func() { _ = client.Close() })

	body := []byte(`[{"idlink_va":1}]`)
	if _, err := client.Load(context.Background(), "matomo_log_link_visit_action", body, WithLabel("batch-1-link")); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if gotAuth == "" {
		t.Fatal("Authorization was stripped by FE to BE redirect")
	}
	if gotLabel != "batch-1-link" {
		t.Fatalf("redirected label = %q, want stable label", gotLabel)
	}
	if string(gotBody) != string(body) {
		t.Fatalf("redirected body = %q, want %q", gotBody, body)
	}
	if gotStrict != "true" {
		t.Fatalf("strict_mode = %q, want true", gotStrict)
	}
	if gotFilterRatio != "0" {
		t.Fatalf("max_filter_ratio = %q, want explicit 0", gotFilterRatio)
	}
}

func TestStreamLoadRetriesRunningLabelWithFixedLabelAndBody(t *testing.T) {
	requests := 0
	var firstBody []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		requests++
		body, _ := io.ReadAll(request.Body)
		if request.Header.Get("label") != "batch-2-visit" {
			t.Errorf("attempt %d label = %q", requests, request.Header.Get("label"))
		}
		if requests == 1 {
			firstBody = append([]byte(nil), body...)
			_, _ = io.WriteString(w, `{"Status":"Label Already Exists","Label":"batch-2-visit","ExistingJobStatus":"RUNNING"}`)
			return
		}
		if !bytes.Equal(body, firstBody) {
			t.Errorf("attempt %d body changed: first=%q current=%q", requests, firstBody, body)
		}
		_, _ = io.WriteString(w, `{"Status":"Label Already Exists","Label":"batch-2-visit","ExistingJobStatus":"FINISHED"}`)
	}))
	t.Cleanup(server.Close)

	client := NewStreamLoadClient(StreamLoadConfig{
		FEAddr:         strings.TrimPrefix(server.URL, "http://"),
		DB:             "matomo",
		MaxRetries:     2,
		RetryBackoffMs: 1,
	})
	t.Cleanup(func() { _ = client.Close() })
	body := []byte(`[{"idvisit":2}]`)
	response, err := client.Load(context.Background(), "matomo_log_visit", body, WithLabel("batch-2-visit"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if requests != 2 {
		t.Fatalf("request count = %d, want RUNNING confirmation then FINISHED", requests)
	}
	if response.ExistingJobStatus != "FINISHED" {
		t.Fatalf("terminal existing status = %q, want FINISHED", response.ExistingJobStatus)
	}
}

func TestStreamLoadCanDisableInternalRetries(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		requests++
		_, _ = io.WriteString(w, `{"Status":"Label Already Exists","Label":"batch-outer-retry","ExistingJobStatus":"RUNNING"}`)
	}))
	t.Cleanup(server.Close)

	client := NewStreamLoadClient(StreamLoadConfig{
		FEAddr:                 strings.TrimPrefix(server.URL, "http://"),
		DB:                     "matomo",
		MaxRetries:             3,
		RetryBackoffMs:         1,
		DisableInternalRetries: true,
	})
	t.Cleanup(func() { _ = client.Close() })

	_, err := client.Load(
		context.Background(),
		"matomo_log_visit",
		[]byte(`[{"idvisit":2}]`),
		WithLabel("batch-outer-retry"),
	)
	if err == nil {
		t.Fatal("RUNNING label returned success, want outer fixed-batch retry")
	}
	if requests != 1 {
		t.Fatalf("HTTP request count = %d, want exactly one attempt per Load call", requests)
	}
}

func TestStreamLoadRejectsSuccessfulResponseWithFilteredRows(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"Status":"Success","Label":"batch-3-action","NumberTotalRows":2,"NumberLoadedRows":1,"NumberFilteredRows":1,"ErrorURL":"http://errors/1"}`)
	}))
	t.Cleanup(server.Close)

	client := NewStreamLoadClient(StreamLoadConfig{
		FEAddr:         strings.TrimPrefix(server.URL, "http://"),
		DB:             "matomo",
		MaxRetries:     1,
		RetryBackoffMs: 1,
	})
	t.Cleanup(func() { _ = client.Close() })
	response, err := client.Load(
		context.Background(),
		"matomo_log_action",
		[]byte(`[{"idaction":1},{"idaction":2}]`),
		WithLabel("batch-3-action"),
	)
	if err == nil {
		t.Fatal("filtered rows were accepted as a terminal success")
	}
	if response == nil || response.NumberFilteredRows != 1 {
		t.Fatalf("filtered response = %+v, want one filtered row", response)
	}
}
