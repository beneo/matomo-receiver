package obs

import (
	"context"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
)

func TestMetricsHandler(t *testing.T) {
	InitMetrics()
	h := MetricsHandler()
	ctx := context.Background()
	c := app.NewContext(0)

	h(ctx, c)

	if c.Response.StatusCode() == 0 {
		t.Fatalf("expected status to be set")
	}
	if len(c.Response.Body()) == 0 {
		t.Fatalf("metrics body should not be empty")
	}
}

