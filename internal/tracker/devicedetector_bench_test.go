package tracker

import (
	"testing"
)

func BenchmarkDeviceDetector_Parse(b *testing.B) {
	dd, err := NewDeviceDetector("")
	if err != nil {
		b.Fatalf("failed to create device detector: %v", err)
	}

	testCases := []struct {
		name string
		ua   string
	}{
		{
			name: "iPhone",
			ua:   "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15",
		},
		{
			name: "Samsung",
			ua:   "Mozilla/5.0 (Linux; Android 13; SM-S911B) AppleWebKit/537.36",
		},
		{
			name: "Chrome_Windows",
			ua:   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36",
		},
		{
			name: "Rare_Brand",
			ua:   "Mozilla/5.0 (Linux; Android 12; ZTE A2023P) AppleWebKit/537.36",
		},
	}

	for _, tc := range testCases {
		b.Run(tc.name, func(b *testing.B) {
			// Warm the detector cache shared from the parent benchmark, so the
			// loop measures the cached parse this benchmark is about. b.Loop()
			// runs this closure exactly once, where the old b.N form was called
			// again for the real run after a discarded N=1 pass that happened to
			// do the warming; without an explicit warm-up the library's one-off
			// regex setup lands inside the measured window instead.
			dd.Parse(tc.ua)

			b.ReportAllocs()
			for b.Loop() {
				_ = dd.Parse(tc.ua)
			}
		})
	}
}

func BenchmarkDeviceDetector_Parse_Cached(b *testing.B) {
	dd, err := NewDeviceDetector("")
	if err != nil {
		b.Fatalf("failed to create device detector: %v", err)
	}

	ua := "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15"

	// Warm up cache
	dd.Parse(ua)

	b.ReportAllocs()
	for b.Loop() {
		_ = dd.Parse(ua)
	}
}
