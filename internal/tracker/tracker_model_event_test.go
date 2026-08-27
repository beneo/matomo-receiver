package tracker

import "testing"

func TestParsedRequestToModelEventPreservesPing(t *testing.T) {
	event := parsedRequestToModelEvent(&ParsedRequest{IsPing: true})
	if !event.IsPing {
		t.Fatal("parsed ping flag was lost before the asynchronous queue")
	}
}
