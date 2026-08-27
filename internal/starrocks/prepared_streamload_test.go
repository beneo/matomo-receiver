package starrocks

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/redis/go-redis/v9"

	"github.com/beneo/matomo-receiver/internal/cache"
	"github.com/beneo/matomo-receiver/internal/idgen"
	"github.com/beneo/matomo-receiver/internal/model"
	"github.com/beneo/matomo-receiver/internal/obs"
)

type recordedStreamRequest struct {
	label string
	body  []byte
}

func TestFreezeStreamLoadsPersistsExactRowEventAttribution(t *testing.T) {
	batch := &preparedMultiTableBatch{
		sink: &MultiTableSink{
			logActionTable: "matomo_log_action",
			logVisitTable:  "matomo_log_visit",
			logLinkTable:   "matomo_log_link_visit_action",
			streamClient:   &StreamLoadClient{},
			recoveryStore:  &BatchRecoveryStore{},
			conversionWriter: &ConversionWriter{
				logConversionTable:      "matomo_log_conversion",
				logConversionOrderTable: "matomo_log_conversion_unique",
				logConversionItemTable:  "matomo_log_conversion_item",
			},
		},
		actionRows:             []actionRow{{ID: 1, Name: "page", Type: cache.ActionTypeURL}},
		actionRowEventIDs:      [][]string{{"event-page"}},
		visitRows:              []visitRow{{VisitID: 2, SiteID: 1}},
		visitRowEventIDs:       [][]string{{"event-page", "event-order"}},
		linkRows:               []linkRow{{LinkID: 3, SiteID: 1, VisitID: 2}},
		linkRowEventIDs:        [][]string{{"event-page"}},
		conversionRows:         []ConversionRow{{IDSite: 1, IDVisit: 2, IDOrder: "ORDER-1"}},
		conversionRowEventIDs:  [][]string{{"event-order"}},
		conversionItemRows:     []ConversionItemRow{{IDSite: 1, IDVisit: 2, IDOrder: "ORDER-1", IDActionSKU: 4}},
		conversionItemEventIDs: [][]string{{"event-order"}},
		eventIDs:               []string{"event-page", "event-order"},
		hitCount:               2,
	}

	if err := batch.freezeStreamLoads(); err != nil {
		t.Fatalf("freezeStreamLoads: %v", err)
	}
	if batch.recoveryRecord == nil {
		t.Fatal("freeze did not create a recovery record")
	}
	want := map[string][][]string{
		"action":            {{"event-page"}},
		"visit":             {{"event-page", "event-order"}},
		"link":              {{"event-page"}},
		"conversion":        {{"event-order"}},
		"conversion_unique": {{"event-order"}},
		"conversion_item":   {{"event-order"}},
	}
	for _, write := range batch.recoveryRecord.Writes {
		got, err := json.Marshal(write.RowEventIDs)
		if err != nil {
			t.Fatalf("marshal %s row attribution: %v", write.WriteType, err)
		}
		encodedWant, _ := json.Marshal(want[write.WriteType])
		if !bytes.Equal(got, encodedWant) {
			t.Fatalf("%s row attribution = %s, want %s", write.WriteType, got, encodedWant)
		}
	}
}

func TestPreparedBatchUsesSixCompleteStreamLoadsWithoutSQLWrites(t *testing.T) {
	_ = idgen.Initialize(73)

	var requestMu sync.Mutex
	requests := make(map[string][]recordedStreamRequest)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		parts := strings.Split(strings.Trim(request.URL.Path, "/"), "/")
		if len(parts) != 4 {
			t.Errorf("unexpected stream load path %q", request.URL.Path)
			return
		}
		table := parts[2]
		requestMu.Lock()
		requests[table] = append(requests[table], recordedStreamRequest{
			label: request.Header.Get("label"),
			body:  append([]byte(nil), body...),
		})
		requestMu.Unlock()
		var rows []map[string]any
		_ = json.Unmarshal(body, &rows)
		_, _ = fmt.Fprintf(
			w,
			`{"Status":"Success","Label":%q,"NumberTotalRows":%d,"NumberLoadedRows":%d}`,
			request.Header.Get("label"),
			len(rows),
			len(rows),
		)
	}))
	t.Cleanup(server.Close)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, nil)
	actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
	sqlRecorder := &execRecorder{}
	db := sql.OpenDB(recConnector{rec: sqlRecorder})
	t.Cleanup(func() { _ = db.Close() })
	sink := NewMultiTableSinkWithConversions(
		&Client{db: db},
		"matomo_log_visit",
		"matomo_log_action",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
		visitStore,
		actionCache,
		nil,
	)
	streamClient := NewStreamLoadClient(StreamLoadConfig{
		FEAddr:         strings.TrimPrefix(server.URL, "http://"),
		DB:             "matomo",
		StrictMode:     true,
		MaxRetries:     1,
		RetryBackoffMs: 1,
	})
	t.Cleanup(func() { _ = streamClient.Close() })
	sink.SetStreamLoadClient(streamClient)

	goalID := 0
	orderTime := time.Date(2026, 8, 27, 8, 6, 0, 0, time.UTC)
	prepared, err := sink.Prepare(t.Context(), []model.Event{
		{
			EventID:    "page-before-six-stream-loads",
			SiteID:     1,
			VisitorID:  "1111111111111111",
			EventType:  "pageview",
			ActionName: "Page before order",
			URL:        "https://example.test/before-order",
			EventTime:  orderTime.Add(-time.Second),
		},
		{
			EventID:        "six-stream-loads",
			SiteID:         1,
			VisitorID:      "1111111111111111",
			EventType:      "pageview",
			ActionName:     "Order complete",
			URL:            "https://example.test/order-complete",
			GoalID:         &goalID,
			EcommerceID:    "ORDER-SIX",
			EcommerceItems: `[["SKU-SIX","Product six",["Category six"],12.5,2]]`,
			EventTime:      orderTime,
		},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if err := prepared.Write(t.Context()); err != nil {
		t.Fatalf("Write: %v", err)
	}

	wantTables := []string{
		"matomo_log_action",
		"matomo_log_visit",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
	}
	wantKeys := map[string][]string{
		"matomo_log_action": {
			"idaction", "name", "hash", "type", "url_prefix",
		},
		"matomo_log_visit": {
			"idvisit", "idsite", "idvisitor", "visit_last_action_time", "config_id", "location_ip",
			"profilable", "user_id", "visit_first_action_time", "visit_goal_buyer", "visit_goal_converted",
			"visitor_returning", "visitor_seconds_since_first", "visitor_seconds_since_order", "visitor_count_visits",
			"visit_entry_idaction_name", "visit_entry_idaction_url", "visit_exit_idaction_name", "visit_exit_idaction_url",
			"visit_total_actions", "visit_total_interactions", "visit_total_searches", "referer_keyword", "referer_name",
			"referer_type", "referer_url", "location_browser_lang", "config_browser_engine", "config_browser_name",
			"config_browser_version", "config_client_type", "config_device_brand", "config_device_model", "config_device_type",
			"config_os", "config_os_version", "visit_total_events", "visitor_localtime", "visitor_seconds_since_last",
			"config_resolution", "config_cookie", "config_flash", "config_java", "config_pdf", "config_quicktime",
			"config_realplayer", "config_silverlight", "config_windowsmedia", "visit_total_time", "location_city",
			"location_country", "location_latitude", "location_longitude", "location_region", "last_idlink_va",
			"ai_agent_name", "custom_dimension_1", "custom_dimension_2", "custom_dimension_3", "custom_dimension_4",
			"custom_dimension_5",
		},
		"matomo_log_link_visit_action": {
			"idlink_va", "idsite", "idvisitor", "idvisit", "idaction_url_ref", "idaction_name_ref", "custom_float",
			"pageview_position", "server_time", "idpageview", "idaction_name", "idaction_url", "search_cat", "search_count",
			"time_spent_ref_action", "idaction_product_cat", "idaction_product_cat2", "idaction_product_cat3",
			"idaction_product_cat4", "idaction_product_cat5", "idaction_product_name", "product_price",
			"idaction_product_sku", "idaction_event_action", "idaction_event_category", "idaction_content_interaction",
			"idaction_content_name", "idaction_content_piece", "idaction_content_target", "time_dom_completion",
			"time_dom_processing", "time_network", "time_on_load", "time_server", "time_transfer", "time_spent",
			"custom_dimension_1", "custom_dimension_2", "custom_dimension_3", "custom_dimension_4", "custom_dimension_5",
		},
		"matomo_log_conversion":        append([]string{"__op"}, conversionStreamKeys()...),
		"matomo_log_conversion_unique": conversionStreamKeys(),
		"matomo_log_conversion_item": {
			"__op", "idsite", "idvisitor", "server_time", "idvisit", "idorder", "idaction_sku", "idaction_name",
			"idaction_category", "idaction_category2", "idaction_category3", "idaction_category4", "idaction_category5",
			"price", "quantity", "deleted",
		},
	}
	requestMu.Lock()
	defer requestMu.Unlock()
	for _, table := range wantTables {
		got := requests[table]
		if len(got) != 1 {
			t.Fatalf("%s request count = %d, want 1", table, len(got))
		}
		if got[0].label == "" || len(got[0].body) == 0 {
			t.Fatalf("%s did not freeze label/body: %+v", table, got[0])
		}
		var rows []map[string]any
		if err := json.Unmarshal(got[0].body, &rows); err != nil || len(rows) == 0 {
			t.Fatalf("%s payload is not a non-empty JSON row array: err=%v body=%q", table, err, got[0].body)
		}
		assertJSONRowKeys(t, table, rows[0], wantKeys[table])
	}
	if len(sqlRecorder.recs) != 0 {
		t.Fatalf("Stream Load mode issued SQL writes: %+v", sqlRecorder.recs)
	}
}

func conversionStreamKeys() []string {
	return []string{
		"idvisit", "idgoal", "buster", "idsite", "idvisitor", "server_time", "idaction_url", "idlink_va",
		"idorder", "items", "url", "revenue", "revenue_shipping", "revenue_subtotal", "revenue_tax",
		"revenue_discount", "pageviews_before", "visitor_returning", "visitor_seconds_since_first",
		"visitor_seconds_since_order", "visitor_count_visits", "referer_keyword", "referer_name", "referer_type",
		"config_browser_name", "config_client_type", "config_device_brand", "config_device_model", "config_device_type",
		"location_city", "location_country", "location_latitude", "location_longitude", "location_region",
		"custom_dimension_1", "custom_dimension_2", "custom_dimension_3", "custom_dimension_4", "custom_dimension_5",
	}
}

func assertJSONRowKeys(t *testing.T, table string, row map[string]any, want []string) {
	t.Helper()
	got := make([]string, 0, len(row))
	for key := range row {
		got = append(got, key)
	}
	sort.Strings(got)
	want = append([]string(nil), want...)
	sort.Strings(want)
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("%s JSON keys mismatch\n got: %v\nwant: %v", table, got, want)
	}
}

func TestPreparedBatchRetriesOnlyFailedStreamLoadWithFixedLabelAndBody(t *testing.T) {
	var requestMu sync.Mutex
	requests := make(map[string][]recordedStreamRequest)
	failedOnce := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		parts := strings.Split(strings.Trim(request.URL.Path, "/"), "/")
		if len(parts) != 4 {
			t.Errorf("unexpected stream load path %q", request.URL.Path)
			return
		}
		table := parts[2]
		requestMu.Lock()
		requests[table] = append(requests[table], recordedStreamRequest{
			label: request.Header.Get("label"),
			body:  append([]byte(nil), body...),
		})
		shouldFail := table == "matomo_log_conversion" && !failedOnce
		if shouldFail {
			failedOnce = true
		}
		requestMu.Unlock()

		if shouldFail {
			_, _ = fmt.Fprintf(w, `{"Status":"Fail","Label":%q,"Message":"schema contract rejected"}`, request.Header.Get("label"))
			return
		}
		var rows []map[string]any
		_ = json.Unmarshal(body, &rows)
		_, _ = fmt.Fprintf(
			w,
			`{"Status":"Success","Label":%q,"NumberTotalRows":%d,"NumberLoadedRows":%d}`,
			request.Header.Get("label"),
			len(rows),
			len(rows),
		)
	}))
	t.Cleanup(server.Close)

	streamClient := NewStreamLoadClient(StreamLoadConfig{
		FEAddr:         strings.TrimPrefix(server.URL, "http://"),
		DB:             "matomo",
		StrictMode:     true,
		MaxRetries:     1,
		RetryBackoffMs: 1,
	})
	t.Cleanup(func() { _ = streamClient.Close() })

	tables := []string{
		"matomo_log_action",
		"matomo_log_visit",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
	}
	prepared := &preparedMultiTableBatch{
		sink:          &MultiTableSink{streamClient: streamClient},
		useStreamLoad: true,
	}
	for index, table := range tables {
		prepared.streamWrites = append(prepared.streamWrites, &fixedStreamWrite{
			writeType: fmt.Sprintf("write-%d", index),
			table:     table,
			label:     fmt.Sprintf("fixed-label-%d", index),
			body:      []byte(fmt.Sprintf(`[{"row":%d}]`, index)),
			rowCount:  1,
		})
	}

	if err := prepared.writeStreamLoads(t.Context()); err == nil {
		t.Fatal("first write succeeded, want conversion failure")
	}
	if err := prepared.writeStreamLoads(t.Context()); err != nil {
		t.Fatalf("second write: %v", err)
	}

	requestMu.Lock()
	defer requestMu.Unlock()
	for _, table := range tables {
		got := requests[table]
		wantCount := 1
		if table == "matomo_log_conversion" {
			wantCount = 2
		}
		if len(got) != wantCount {
			t.Fatalf("%s request count = %d, want %d", table, len(got), wantCount)
		}
		if wantCount == 2 && (got[0].label != got[1].label || !bytes.Equal(got[0].body, got[1].body)) {
			t.Fatalf("failed stream payload changed across retry: first=%+v second=%+v", got[0], got[1])
		}
	}
}

func TestPreparedStreamLoadObservesEveryRealHTTPAttempt(t *testing.T) {
	obs.InitMetrics()
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		requests++
		if requests == 1 {
			_, _ = io.WriteString(w, `{"Status":"Label Already Exists","Label":"fixed-observed-label","ExistingJobStatus":"RUNNING"}`)
			return
		}
		_, _ = io.WriteString(w, `{"Status":"Label Already Exists","Label":"fixed-observed-label","ExistingJobStatus":"FINISHED"}`)
	}))
	t.Cleanup(server.Close)

	client := NewStreamLoadClient(StreamLoadConfig{
		FEAddr:                 strings.TrimPrefix(server.URL, "http://"),
		DB:                     "matomo",
		DisableInternalRetries: true,
	})
	t.Cleanup(func() { _ = client.Close() })
	write := &fixedStreamWrite{
		writeType: "conversion_item",
		table:     "matomo_log_conversion_item",
		label:     "fixed-observed-label",
		body:      []byte(`[{"idvisit":1}]`),
		rowCount:  1,
	}
	prepared := &preparedMultiTableBatch{
		sink:          &MultiTableSink{streamClient: client},
		useStreamLoad: true,
		streamWrites:  []*fixedStreamWrite{write},
	}

	if err := prepared.writeStreamLoads(t.Context()); err == nil {
		t.Fatal("RUNNING label succeeded, want a fixed-batch retry")
	}
	if err := prepared.writeStreamLoads(t.Context()); err != nil {
		t.Fatalf("terminal fixed-label retry: %v", err)
	}
	if requests != 2 || write.attempts.Load() != 2 {
		t.Fatalf("HTTP/write attempts = %d/%d, want 2/2", requests, write.attempts.Load())
	}
	if got := gatheredCounterValue(t,
		"matomo_receiver_stream_load_attempts_total",
		map[string]string{"write_type": "conversion_item", "result": "label_running", "retry": "false"},
	); got < 1 {
		t.Fatalf("first RUNNING-label attempts metric = %v, want at least 1", got)
	}
	if got := gatheredCounterValue(t,
		"matomo_receiver_stream_load_attempts_total",
		map[string]string{"write_type": "conversion_item", "result": "label_finished", "retry": "true"},
	); got < 1 {
		t.Fatalf("terminal retry attempts metric = %v, want at least 1", got)
	}
}

func TestPreparedStreamLoadMapsRejectedRowBackToExactEvent(t *testing.T) {
	var errorLogRequests int
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodGet && request.URL.Path == "/errors/filtered-row" {
			errorLogRequests++
			_, _ = io.WriteString(w, "Error: invalid integer. Row: {\"idvisit\":2,\"value_int\":\"bad\"}\n")
			return
		}
		_, _ = fmt.Fprintf(
			w,
			`{"Status":"Fail","Label":"fixed-filtered-label","Message":"too many filtered rows","NumberTotalRows":2,"NumberLoadedRows":1,"NumberFilteredRows":1,"ErrorURL":%q}`,
			server.URL+"/errors/filtered-row",
		)
	}))
	t.Cleanup(server.Close)

	client := NewStreamLoadClient(StreamLoadConfig{
		FEAddr:                 strings.TrimPrefix(server.URL, "http://"),
		DB:                     "matomo",
		StrictMode:             true,
		DisableInternalRetries: true,
	})
	t.Cleanup(func() { _ = client.Close() })
	prepared := &preparedMultiTableBatch{
		sink:          &MultiTableSink{streamClient: client},
		useStreamLoad: true,
		batchID:       "batch-filtered",
		eventIDs:      []string{"event-good", "event-bad"},
		streamWrites: []*fixedStreamWrite{{
			writeType: "visit",
			table:     "matomo_log_visit",
			label:     "fixed-filtered-label",
			body:      []byte(`[{"idvisit":1,"value_int":10},{"idvisit":2,"value_int":"bad"}]`),
			rowCount:  2,
			rowEventIDs: [][]string{
				{"event-good"},
				{"event-bad"},
			},
		}},
	}

	err := prepared.writeStreamLoads(t.Context())
	if err == nil {
		t.Fatal("filtered Stream Load succeeded")
	}
	for _, fragment := range []string{
		`"batch_id":"batch-filtered"`,
		`"write_type":"visit"`,
		`"table":"matomo_log_visit"`,
		`"label":"fixed-filtered-label"`,
		`"attempt":1`,
		`"total_rows":2`,
		`"loaded_rows":1`,
		`"filtered_rows":1`,
		`"rejected_row_indexes_zero_based":[1]`,
		`"rejected_event_ids":["event-bad"]`,
		`"rejection_mapping":"exact"`,
	} {
		if !strings.Contains(err.Error(), fragment) {
			t.Fatalf("error %q does not contain %q", err, fragment)
		}
	}
	if strings.Contains(err.Error(), `value_int`) || strings.Contains(err.Error(), `\"bad\"`) {
		t.Fatalf("error leaked rejected row payload: %v", err)
	}
	if errorLogRequests != 1 {
		t.Fatalf("ErrorURL requests = %d, want 1", errorLogRequests)
	}
}

func TestPreparedStreamLoadMapsStarRocksTransformedRowByPrimaryKey(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodGet && request.URL.Path == "/errors/transformed-row" {
			_, _ = io.WriteString(w, "Error: NULL value in non-nullable column 'idvisitor'. Row: [1, 'ORDER-2', 2, 0, 123, NULL]\n")
			return
		}
		_, _ = fmt.Fprintf(
			w,
			`{"Status":"Fail","Label":"fixed-transformed-label","Message":"too many filtered rows","NumberTotalRows":2,"NumberLoadedRows":1,"NumberFilteredRows":1,"ErrorURL":%q}`,
			server.URL+"/errors/transformed-row",
		)
	}))
	t.Cleanup(server.Close)

	client := NewStreamLoadClient(StreamLoadConfig{
		FEAddr:                 strings.TrimPrefix(server.URL, "http://"),
		DB:                     "matomo",
		StrictMode:             true,
		DisableInternalRetries: true,
	})
	t.Cleanup(func() { _ = client.Close() })
	prepared := &preparedMultiTableBatch{
		sink:          &MultiTableSink{streamClient: client},
		useStreamLoad: true,
		batchID:       "batch-transformed",
		eventIDs:      []string{"event-good", "event-bad"},
		streamWrites: []*fixedStreamWrite{{
			writeType: "conversion_unique",
			table:     "matomo_log_conversion_unique",
			label:     "fixed-transformed-label",
			body:      []byte(`[{"idsite":1,"idorder":"ORDER-1","idvisit":1},{"idsite":1,"idorder":"ORDER-2","idvisit":2}]`),
			rowCount:  2,
			rowEventIDs: [][]string{
				{"event-good"},
				{"event-bad"},
			},
		}},
	}

	err := prepared.writeStreamLoads(t.Context())
	if err == nil {
		t.Fatal("filtered Stream Load succeeded")
	}
	for _, fragment := range []string{
		`"rejected_row_indexes_zero_based":[1]`,
		`"rejected_event_ids":["event-bad"]`,
		`"rejection_mapping":"exact_primary_key"`,
	} {
		if !strings.Contains(err.Error(), fragment) {
			t.Fatalf("error %q does not contain %q", err, fragment)
		}
	}
	if strings.Contains(err.Error(), "ORDER-2") || strings.Contains(err.Error(), "idvisitor") {
		t.Fatalf("error leaked transformed rejected row payload: %v", err)
	}
}

func TestStreamLoadErrorMetricSeparatesUnexpectedFiltering(t *testing.T) {
	if got := streamLoadErrorMetricResult(&StreamLoadResponse{NumberFilteredRows: 1}); got != "filtered" {
		t.Fatalf("filtered response metric result = %q, want filtered", got)
	}
	if got := streamLoadErrorMetricResult(&StreamLoadResponse{
		Status:            "Label Already Exists",
		ExistingJobStatus: "RUNNING",
	}); got != "label_running" {
		t.Fatalf("running-label metric result = %q, want label_running", got)
	}
}

func gatheredCounterValue(t *testing.T, name string, labels map[string]string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.Metric {
			matched := len(metric.Label) == len(labels)
			for _, pair := range metric.Label {
				if labels[pair.GetName()] != pair.GetValue() {
					matched = false
					break
				}
			}
			if matched && metric.Counter != nil {
				return metric.Counter.GetValue()
			}
		}
	}
	return 0
}

func TestPreparedBatchRecoversWithoutRetranslationAndPublishesState(t *testing.T) {
	_ = idgen.Initialize(74)

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })
	const recoveryKey = "test:matomo:batch-recovery"

	var requestMu sync.Mutex
	requests := make(map[string][]recordedStreamRequest)
	failedOnce := false
	recordMissingAtWrite := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		parts := strings.Split(strings.Trim(request.URL.Path, "/"), "/")
		if len(parts) != 4 {
			t.Errorf("unexpected stream load path %q", request.URL.Path)
			return
		}
		table := parts[2]
		exists, err := rdb.Exists(request.Context(), recoveryKey).Result()

		requestMu.Lock()
		if err != nil || exists != 1 {
			recordMissingAtWrite = true
		}
		requests[table] = append(requests[table], recordedStreamRequest{
			label: request.Header.Get("label"),
			body:  append([]byte(nil), body...),
		})
		shouldFail := table == "matomo_log_conversion" && !failedOnce
		if shouldFail {
			failedOnce = true
		}
		requestMu.Unlock()
		if shouldFail {
			_, _ = fmt.Fprintf(w, `{"Status":"Fail","Label":%q,"Message":"schema contract rejected"}`, request.Header.Get("label"))
			return
		}
		var rows []map[string]any
		_ = json.Unmarshal(body, &rows)
		_, _ = fmt.Fprintf(
			w,
			`{"Status":"Success","Label":%q,"NumberTotalRows":%d,"NumberLoadedRows":%d}`,
			request.Header.Get("label"),
			len(rows),
			len(rows),
		)
	}))
	t.Cleanup(server.Close)

	newStreamClient := func() *StreamLoadClient {
		client := NewStreamLoadClient(StreamLoadConfig{
			FEAddr:         strings.TrimPrefix(server.URL, "http://"),
			DB:             "matomo",
			StrictMode:     true,
			MaxRetries:     1,
			RetryBackoffMs: 1,
		})
		t.Cleanup(func() { _ = client.Close() })
		return client
	}
	newSink := func() (*MultiTableSink, *cache.VisitStateStore) {
		profileStore := cache.NewVisitorProfileStoreWithClient(rdb)
		visitStore := cache.NewVisitStateStoreWithClient(rdb, 30*time.Minute, profileStore)
		actionCache := cache.NewActionCacheWithClient(rdb, 24*time.Hour)
		db := sql.OpenDB(recConnector{rec: &execRecorder{}})
		t.Cleanup(func() { _ = db.Close() })
		sink := NewMultiTableSinkWithConversions(
			&Client{db: db},
			"matomo_log_visit",
			"matomo_log_action",
			"matomo_log_link_visit_action",
			"matomo_log_conversion",
			"matomo_log_conversion_unique",
			"matomo_log_conversion_item",
			visitStore,
			actionCache,
			profileStore,
		)
		sink.SetStreamLoadClient(newStreamClient())
		sink.SetBatchRecoveryStore(newTestBatchRecoveryStore(t, rdb, recoveryKey))
		return sink, visitStore
	}

	eventTime := time.Date(2026, 8, 27, 9, 6, 0, 0, time.UTC)
	goalID := 0
	event := model.Event{
		EventID:        "recover-six-stream-loads",
		SiteID:         1,
		VisitorID:      "2222222222222222",
		EventType:      "pageview",
		ActionName:     "Recovered order",
		URL:            "https://example.test/recovered-order",
		GoalID:         &goalID,
		EcommerceID:    "ORDER-RECOVER",
		EcommerceItems: `[["SKU-RECOVER","Recovered product",["Recovered category"],25,1]]`,
		EventTime:      eventTime,
	}

	firstSink, firstVisitStore := newSink()
	prepared, err := firstSink.Prepare(t.Context(), []model.Event{event})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if err := prepared.Write(t.Context()); err == nil {
		t.Fatal("first Write succeeded, want one failed Stream Load")
	}
	if recordMissingAtWrite {
		t.Fatal("a Stream Load started before the recovery record existed")
	}
	if _, err := firstVisitStore.Get(t.Context(), event.SiteID, event.VisitorID, eventTime); err != redis.Nil {
		t.Fatalf("visit state visible before all Stream Loads completed: %v", err)
	}
	profileKey := fmt.Sprintf("vp:%d:%s", event.SiteID, event.VisitorID)
	if _, err := rdb.HGet(t.Context(), profileKey, "lot").Result(); err != redis.Nil {
		t.Fatalf("last order time visible before all Stream Loads completed: %v", err)
	}
	for _, key := range mr.Keys() {
		if strings.HasPrefix(key, cache.ActionKeyPrefix+":") && key != cache.ActionIDCounterKey {
			t.Fatalf("action state visible before all Stream Loads completed: %s", key)
		}
	}

	restartedSink, restartedVisitStore := newSink()
	recovered, found, err := restartedSink.RecoverPreparedBatch(t.Context())
	if err != nil {
		t.Fatalf("RecoverPreparedBatch: %v", err)
	}
	if !found {
		t.Fatal("recovery record not found after partial Stream Load success")
	}
	if err := recovered.Write(t.Context()); err != nil {
		t.Fatalf("recovered Write: %v", err)
	}
	if _, err := restartedVisitStore.Get(t.Context(), event.SiteID, event.VisitorID, eventTime); err != nil {
		t.Fatalf("published visit state: %v", err)
	}
	if got, err := rdb.HGet(t.Context(), profileKey, "lot").Int64(); err != nil || got != eventTime.Unix() {
		t.Fatalf("published last order time = %d err=%v, want %d", got, err, eventTime.Unix())
	}
	if exists, err := rdb.Exists(t.Context(), recoveryKey).Result(); err != nil || exists != 0 {
		t.Fatalf("recovery record remains after atomic publication: exists=%d err=%v", exists, err)
	}

	requestMu.Lock()
	defer requestMu.Unlock()
	wantTables := []string{
		"matomo_log_action",
		"matomo_log_visit",
		"matomo_log_link_visit_action",
		"matomo_log_conversion",
		"matomo_log_conversion_unique",
		"matomo_log_conversion_item",
	}
	for _, table := range wantTables {
		got := requests[table]
		wantCount := 1
		if table == "matomo_log_link_visit_action" {
			wantCount = 0
		}
		if table == "matomo_log_conversion" {
			wantCount = 2
		}
		if len(got) != wantCount {
			t.Fatalf("%s request count across restart = %d, want %d", table, len(got), wantCount)
		}
		if wantCount == 2 && (got[0].label != got[1].label || !bytes.Equal(got[0].body, got[1].body)) {
			t.Fatalf("recovered payload changed: first=%+v second=%+v", got[0], got[1])
		}
	}
}
