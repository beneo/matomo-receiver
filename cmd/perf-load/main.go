package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"time"
)

const (
	contractHitsPerSecond   = 1354
	pageviewsPerSecond      = 1100
	eventsPerSecond         = 200
	searchesPerSecond       = 40
	ecommercePairsPerSecond = 7
	visitorsPerSecond       = pageviewsPerSecond + eventsPerSecond + searchesPerSecond + ecommercePairsPerSecond
	loadUserAgent           = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/140.0.0.0 Safari/537.36"
	ecommerceItems          = `[["PERF-SKU-1","Performance Item One","Performance",10,1],["PERF-SKU-2","Performance Item Two","Performance",20,1]]`
)

type bulkPayload struct {
	Requests []string `json:"requests"`
}

type bulkResponse struct {
	Status  string `json:"status"`
	Tracked int    `json:"tracked"`
	Invalid int    `json:"invalid"`
}

type loadSummary struct {
	Seconds                int     `json:"seconds"`
	HTTPRequests           int     `json:"http_requests"`
	OfferedHits            int     `json:"offered_hits"`
	TrackedHits            int     `json:"tracked_hits"`
	InvalidHits            int     `json:"invalid_hits"`
	FailedHTTPRequests     int     `json:"failed_http_requests"`
	ScheduleMisses         int     `json:"schedule_misses"`
	RequestP50Milliseconds float64 `json:"request_p50_ms"`
	RequestP95Milliseconds float64 `json:"request_p95_ms"`
	RequestMaxMilliseconds float64 `json:"request_max_ms"`
	ObservedSpanSeconds    float64 `json:"observed_span_seconds"`
	AcceptedHitsPerSecond  float64 `json:"accepted_hits_per_second"`
}

func main() {
	endpoint := flag.String("url", "http://127.0.0.1:17378/matomo.php", "tracking endpoint")
	seconds := flag.Int("seconds", 60, "number of one-second contract slots")
	flag.Parse()

	if *seconds <= 0 || *seconds > 3600 {
		fmt.Fprintln(os.Stderr, "seconds must be between 1 and 3600")
		os.Exit(2)
	}
	parsedEndpoint, err := url.ParseRequestURI(*endpoint)
	if err != nil || parsedEndpoint.Scheme == "" || parsedEndpoint.Host == "" {
		fmt.Fprintln(os.Stderr, "url must be an absolute HTTP endpoint")
		os.Exit(2)
	}

	bodies := make([][]byte, *seconds)
	for second := range bodies {
		bodies[second], err = buildSecondBody(second)
		if err != nil {
			fmt.Fprintf(os.Stderr, "build second %d: %v\n", second, err)
			os.Exit(1)
		}
	}

	summary, runErr := runLoad(*endpoint, bodies)
	if err := json.NewEncoder(os.Stdout).Encode(summary); err != nil {
		fmt.Fprintf(os.Stderr, "encode summary: %v\n", err)
		os.Exit(1)
	}
	if runErr != nil {
		fmt.Fprintln(os.Stderr, runErr)
		os.Exit(1)
	}
}

func buildSecondBody(second int) ([]byte, error) {
	if second < 0 {
		return nil, errors.New("second must be non-negative")
	}
	requests := make([]string, 0, contractHitsPerSecond)
	visitorSequence := uint64(second*visitorsPerSecond + 1)

	nextBase := func() url.Values {
		values := url.Values{
			"idsite": {"1"},
			"rec":    {"1"},
			"_id":    {fmt.Sprintf("%016x", visitorSequence)},
		}
		visitorSequence++
		return values
	}
	appendRequest := func(values url.Values) {
		requests = append(requests, "?"+values.Encode())
	}

	for index := 0; index < pageviewsPerSecond; index++ {
		values := nextBase()
		sequence := second*contractHitsPerSecond + index
		values.Set("url", fmt.Sprintf("https://load.example/page/%d", sequence))
		values.Set("action_name", "Performance Page")
		appendRequest(values)
	}
	for index := 0; index < eventsPerSecond; index++ {
		values := nextBase()
		sequence := second*eventsPerSecond + index
		values.Set("url", fmt.Sprintf("https://load.example/event/%d", sequence))
		values.Set("e_c", "performance")
		values.Set("e_a", "purchase")
		values.Set("e_n", "contract event")
		values.Set("e_v", "1.25")
		appendRequest(values)
	}
	for index := 0; index < searchesPerSecond; index++ {
		values := nextBase()
		sequence := second*searchesPerSecond + index
		values.Set("url", fmt.Sprintf("https://load.example/search/%d", sequence))
		values.Set("search", fmt.Sprintf("keyword-%d", sequence))
		values.Set("search_cat", "performance")
		values.Set("search_count", "10")
		appendRequest(values)
	}
	for index := 0; index < ecommercePairsPerSecond; index++ {
		visitorID := fmt.Sprintf("%016x", visitorSequence)
		visitorSequence++
		base := func() url.Values {
			return url.Values{
				"idsite":   {"1"},
				"rec":      {"1"},
				"_id":      {visitorID},
				"idgoal":   {"0"},
				"revenue":  {"30"},
				"ec_st":    {"25"},
				"ec_tx":    {"2"},
				"ec_sh":    {"3"},
				"ec_items": {ecommerceItems},
			}
		}
		cart := base()
		cart.Set("url", fmt.Sprintf("https://load.example/cart/%d/%d", second, index))
		appendRequest(cart)

		order := base()
		orderID := fmt.Sprintf("PERF-%06d-%02d", second, index)
		order.Set("ec_id", orderID)
		order.Set("url", "https://load.example/order/"+orderID)
		appendRequest(order)
	}

	if len(requests) != contractHitsPerSecond {
		return nil, fmt.Errorf("generated %d requests, want %d", len(requests), contractHitsPerSecond)
	}
	return json.Marshal(bulkPayload{Requests: requests})
}

func validateBulkResponse(statusCode int, body []byte) error {
	if statusCode != http.StatusOK {
		return fmt.Errorf("HTTP status %d", statusCode)
	}
	var response bulkResponse
	if err := json.Unmarshal(body, &response); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	if response.Status != "success" || response.Tracked != contractHitsPerSecond || response.Invalid != 0 {
		return fmt.Errorf(
			"response status=%q tracked=%d invalid=%d",
			response.Status,
			response.Tracked,
			response.Invalid,
		)
	}
	return nil
}

func runLoad(endpoint string, bodies [][]byte) (loadSummary, error) {
	transport := &http.Transport{
		MaxIdleConns:        4,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     30 * time.Second,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}

	durations := make([]time.Duration, 0, len(bodies))
	start := time.Now().Add(250 * time.Millisecond)
	var tracked, invalid, failed, scheduleMisses int
	var lastCompletion time.Time

	for second, body := range bodies {
		deadline := start.Add(time.Duration(second) * time.Second)
		if wait := time.Until(deadline); wait > 0 {
			time.Sleep(wait)
		}
		requestStarted := time.Now()
		request, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			failed++
			continue
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("User-Agent", loadUserAgent)

		response, requestErr := client.Do(request)
		if requestErr != nil {
			failed++
		} else {
			responseBody, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
			_ = response.Body.Close()
			if readErr != nil || validateBulkResponse(response.StatusCode, responseBody) != nil {
				failed++
			} else {
				tracked += contractHitsPerSecond
			}
		}
		lastCompletion = time.Now()
		durations = append(durations, lastCompletion.Sub(requestStarted))
		if lastCompletion.After(deadline.Add(time.Second)) {
			scheduleMisses++
		}
		if (second+1)%10 == 0 || second+1 == len(bodies) {
			fmt.Fprintf(os.Stderr, "completed_slots=%d tracked_hits=%d failed_requests=%d\n", second+1, tracked, failed)
		}
	}

	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	offeredHits := len(bodies) * contractHitsPerSecond
	span := lastCompletion.Sub(start).Seconds()
	denominator := float64(len(bodies))
	if span > denominator {
		denominator = span
	}
	summary := loadSummary{
		Seconds:                len(bodies),
		HTTPRequests:           len(bodies),
		OfferedHits:            offeredHits,
		TrackedHits:            tracked,
		InvalidHits:            invalid,
		FailedHTTPRequests:     failed,
		ScheduleMisses:         scheduleMisses,
		RequestP50Milliseconds: durationPercentile(durations, 0.50),
		RequestP95Milliseconds: durationPercentile(durations, 0.95),
		RequestMaxMilliseconds: durationPercentile(durations, 1),
		ObservedSpanSeconds:    span,
		AcceptedHitsPerSecond:  float64(tracked) / denominator,
	}
	if failed != 0 || tracked != offeredHits || invalid != 0 || scheduleMisses != 0 {
		return summary, fmt.Errorf(
			"load contract failed: tracked=%d/%d invalid=%d failed_requests=%d schedule_misses=%d",
			tracked,
			offeredHits,
			invalid,
			failed,
			scheduleMisses,
		)
	}
	return summary, nil
}

func durationPercentile(values []time.Duration, percentile float64) float64 {
	if len(values) == 0 {
		return 0
	}
	index := int(float64(len(values)-1) * percentile)
	return float64(values[index]) / float64(time.Millisecond)
}
