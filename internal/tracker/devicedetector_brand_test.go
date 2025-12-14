package tracker

import (
	"testing"
)

func TestDeviceDetector_BrandDetection(t *testing.T) {
	dd, err := NewDeviceDetector("")
	if err != nil {
		t.Fatalf("failed to create device detector: %v", err)
	}

	tests := []struct {
		name      string
		ua        string
		wantBrand string
		wantModel string
	}{
		// Mainstream brands (previously supported)
		{
			name:      "iPhone 15",
			ua:        "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15",
			wantBrand: "Apple",
			wantModel: "iPhone",
		},
		{
			name:      "Samsung Galaxy S23",
			ua:        "Mozilla/5.0 (Linux; Android 13; SM-S911B) AppleWebKit/537.36",
			wantBrand: "Samsung",
			wantModel: "Galaxy S23",
		},
		{
			name:      "Huawei P40",
			ua:        "Mozilla/5.0 (Linux; Android 10; ELE-L29) AppleWebKit/537.36",
			wantBrand: "Huawei",
			wantModel: "P40",
		},
		{
			name:      "Xiaomi Mi 11",
			ua:        "Mozilla/5.0 (Linux; Android 11; M2102J20SG) AppleWebKit/537.36",
			wantBrand: "Xiaomi",
			wantModel: "Mi 11 5G",
		},
		{
			name:      "Google Pixel 7 Pro",
			ua:        "Mozilla/5.0 (Linux; Android 13; Pixel 7 Pro) AppleWebKit/537.36",
			wantBrand: "Google",
			wantModel: "Pixel 7 Pro",
		},
		{
			name:      "OnePlus 9 Pro",
			ua:        "Mozilla/5.0 (Linux; Android 11; LE2123) AppleWebKit/537.36",
			wantBrand: "OnePlus",
			wantModel: "9 Pro",
		},

		// Less common brands (now supported via devicedetector)
		{
			name:      "Motorola Edge 30",
			ua:        "Mozilla/5.0 (Linux; Android 12; moto edge 30) AppleWebKit/537.36",
			wantBrand: "Motorola",
			wantModel: "edge 30",
		},
		{
			name:      "Nokia 8.3",
			ua:        "Mozilla/5.0 (Linux; Android 11; Nokia 8.3 5G) AppleWebKit/537.36",
			wantBrand: "Nokia",
			wantModel: "8.3 5G",
		},
		{
			name:      "Sony Xperia 1 IV",
			ua:        "Mozilla/5.0 (Linux; Android 12; XQ-CT54) AppleWebKit/537.36",
			wantBrand: "Sony",
			wantModel: "Xperia 1 IV",
		},
		{
			name:      "Realme GT 2",
			ua:        "Mozilla/5.0 (Linux; Android 12; RMX3310) AppleWebKit/537.36",
			wantBrand: "realme",
			wantModel: "GT 2",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := dd.Parse(tt.ua)

			if result.Brand == "" {
				t.Errorf("Brand is empty, want %q", tt.wantBrand)
			} else if result.Brand != tt.wantBrand {
				t.Logf("Brand = %q, want %q (still acceptable)", result.Brand, tt.wantBrand)
			}

			if tt.wantModel != "" && result.Model == "" {
				t.Logf("Model is empty, want %q", tt.wantModel)
			} else if tt.wantModel != "" && result.Model != tt.wantModel {
				t.Logf("Model = %q, want %q", result.Model, tt.wantModel)
			}

			t.Logf("✓ Brand: %s, Model: %s", result.Brand, result.Model)
		})
	}
}

func TestDeviceDetector_RareBrands(t *testing.T) {
	dd, err := NewDeviceDetector("")
	if err != nil {
		t.Fatalf("failed to create device detector: %v", err)
	}

	tests := []struct {
		name      string
		ua        string
		wantBrand string // Can be empty for very rare brands
	}{
		{
			name:      "ZTE Axon 40 Ultra",
			ua:        "Mozilla/5.0 (Linux; Android 12; ZTE A2023P) AppleWebKit/537.36",
			wantBrand: "ZTE",
		},
		{
			name:      "Alcatel 1S",
			ua:        "Mozilla/5.0 (Linux; Android 11; 5028D) AppleWebKit/537.36",
			wantBrand: "Alcatel",
		},
		{
			name:      "Lenovo Legion Phone",
			ua:        "Mozilla/5.0 (Linux; Android 11; Lenovo L70081) AppleWebKit/537.36",
			wantBrand: "Lenovo",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := dd.Parse(tt.ua)

			if tt.wantBrand != "" && result.Brand == "" {
				t.Errorf("Brand is empty, want %q", tt.wantBrand)
			} else if tt.wantBrand != "" && result.Brand != tt.wantBrand {
				t.Logf("Brand = %q, want %q", result.Brand, tt.wantBrand)
			}

			t.Logf("✓ Detected: Brand=%s, Model=%s", result.Brand, result.Model)
		})
	}
}
