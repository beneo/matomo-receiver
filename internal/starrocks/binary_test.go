package starrocks

import (
	"bytes"
	"testing"
)

func TestHexToBinary(t *testing.T) {
	tests := []struct {
		name    string
		hex     string
		want    []byte
		wantErr bool
	}{
		{
			name: "valid visitor ID",
			hex:  "006497fb3925fb54",
			want: []byte{0x00, 0x64, 0x97, 0xfb, 0x39, 0x25, 0xfb, 0x54},
		},
		{
			name: "all zeros",
			hex:  "0000000000000000",
			want: []byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00},
		},
		{
			name: "all Fs",
			hex:  "ffffffffffffffff",
			want: []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
		},
		{
			name: "mixed case",
			hex:  "AbCd1234AbCd1234",
			want: []byte{0xab, 0xcd, 0x12, 0x34, 0xab, 0xcd, 0x12, 0x34},
		},
		{
			name:    "too short",
			hex:     "006497fb3925fb5",
			wantErr: true,
		},
		{
			name:    "too long",
			hex:     "006497fb3925fb540",
			wantErr: true,
		},
		{
			name:    "invalid hex chars",
			hex:     "gggggggggggggggg",
			wantErr: true,
		},
		{
			name: "empty string",
			hex:  "",
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := HexToBinary(tt.hex)
			if (err != nil) != tt.wantErr {
				t.Errorf("HexToBinary() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !bytes.Equal(got, tt.want) {
				t.Errorf("HexToBinary() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestHexToBinaryOrNil(t *testing.T) {
	// Valid input
	got := HexToBinaryOrNil("006497fb3925fb54")
	want := []byte{0x00, 0x64, 0x97, 0xfb, 0x39, 0x25, 0xfb, 0x54}
	if !bytes.Equal(got, want) {
		t.Errorf("HexToBinaryOrNil() = %v, want %v", got, want)
	}

	// Invalid input should return nil
	got = HexToBinaryOrNil("invalid")
	if got != nil {
		t.Errorf("HexToBinaryOrNil(invalid) = %v, want nil", got)
	}

	// Empty string should return nil
	got = HexToBinaryOrNil("")
	if got != nil {
		t.Errorf("HexToBinaryOrNil('') = %v, want nil", got)
	}
}

func TestBinaryToHex(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want string
	}{
		{
			name: "valid binary",
			data: []byte{0x00, 0x64, 0x97, 0xfb, 0x39, 0x25, 0xfb, 0x54},
			want: "006497fb3925fb54",
		},
		{
			name: "nil",
			data: nil,
			want: "",
		},
		{
			name: "empty",
			data: []byte{},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := BinaryToHex(tt.data); got != tt.want {
				t.Errorf("BinaryToHex() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIPToBinary(t *testing.T) {
	tests := []struct {
		name    string
		ip      string
		want    []byte
		wantErr bool
	}{
		{
			name: "IPv4 localhost",
			ip:   "127.0.0.1",
			want: []byte{127, 0, 0, 1},
		},
		{
			name: "IPv4 private",
			ip:   "192.168.1.1",
			want: []byte{192, 168, 1, 1},
		},
		{
			name: "IPv4 public",
			ip:   "8.8.8.8",
			want: []byte{8, 8, 8, 8},
		},
		{
			name: "IPv6 localhost",
			ip:   "::1",
			want: []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1},
		},
		{
			name: "IPv6 Google DNS",
			ip:   "2001:4860:4860::8888",
			want: []byte{0x20, 0x01, 0x48, 0x60, 0x48, 0x60, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x88, 0x88},
		},
		{
			name:    "invalid IP",
			ip:      "not.an.ip.address",
			wantErr: true,
		},
		{
			name: "empty string",
			ip:   "",
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := IPToBinary(tt.ip)
			if (err != nil) != tt.wantErr {
				t.Errorf("IPToBinary() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if !bytes.Equal(got, tt.want) {
				t.Errorf("IPToBinary() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestIPToBinaryOrNil(t *testing.T) {
	// Valid IPv4
	got := IPToBinaryOrNil("192.168.1.1")
	want := []byte{192, 168, 1, 1}
	if !bytes.Equal(got, want) {
		t.Errorf("IPToBinaryOrNil(192.168.1.1) = %v, want %v", got, want)
	}

	// Invalid IP should return nil
	got = IPToBinaryOrNil("invalid")
	if got != nil {
		t.Errorf("IPToBinaryOrNil(invalid) = %v, want nil", got)
	}

	// Empty string should return nil
	got = IPToBinaryOrNil("")
	if got != nil {
		t.Errorf("IPToBinaryOrNil('') = %v, want nil", got)
	}
}

func TestBinaryToIP(t *testing.T) {
	tests := []struct {
		name string
		data []byte
		want string
	}{
		{
			name: "IPv4",
			data: []byte{192, 168, 1, 1},
			want: "192.168.1.1",
		},
		{
			name: "IPv6 localhost",
			data: []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1},
			want: "::1",
		},
		{
			name: "nil",
			data: nil,
			want: "",
		},
		{
			name: "empty",
			data: []byte{},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := BinaryToIP(tt.data); got != tt.want {
				t.Errorf("BinaryToIP() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestRoundTrip verifies that conversion is reversible
func TestRoundTrip(t *testing.T) {
	// Hex round trip
	originalHex := "006497fb3925fb54"
	binary, err := HexToBinary(originalHex)
	if err != nil {
		t.Fatalf("HexToBinary failed: %v", err)
	}
	resultHex := BinaryToHex(binary)
	if resultHex != originalHex {
		t.Errorf("Hex round trip failed: %s -> %s", originalHex, resultHex)
	}

	// IP round trip - IPv4
	originalIP := "192.168.1.1"
	ipBinary, err := IPToBinary(originalIP)
	if err != nil {
		t.Fatalf("IPToBinary failed: %v", err)
	}
	resultIP := BinaryToIP(ipBinary)
	if resultIP != originalIP {
		t.Errorf("IP round trip failed: %s -> %s", originalIP, resultIP)
	}
}
