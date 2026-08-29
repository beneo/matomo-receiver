package main

import (
	"testing"
)

// parseTrustedCIDRs accepts a comma-separated list, tolerating surrounding
// whitespace and empty entries, and skips entries that do not parse.
func TestParseTrustedCIDRs(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []string
	}{
		{name: "empty input", input: "", want: nil},
		{
			name:  "single CIDR",
			input: "10.0.0.0/8",
			want:  []string{"10.0.0.0/8"},
		},
		{
			name:  "multiple CIDRs",
			input: "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16",
			want:  []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"},
		},
		{
			name:  "surrounding whitespace is trimmed",
			input: " 10.0.0.0/8 , 192.168.0.0/16 ",
			want:  []string{"10.0.0.0/8", "192.168.0.0/16"},
		},
		{
			name:  "empty entries are skipped",
			input: "10.0.0.0/8,,192.168.0.0/16,",
			want:  []string{"10.0.0.0/8", "192.168.0.0/16"},
		},
		{
			name:  "unparseable entries are skipped",
			input: "10.0.0.0/8,not-a-cidr,192.168.0.0/16",
			want:  []string{"10.0.0.0/8", "192.168.0.0/16"},
		},
		{
			name:  "IPv6 CIDR",
			input: "2001:db8::/32",
			want:  []string{"2001:db8::/32"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseTrustedCIDRs(tt.input)
			if len(got) != len(tt.want) {
				t.Fatalf("parseTrustedCIDRs(%q) returned %d CIDRs, want %d", tt.input, len(got), len(tt.want))
			}
			for i, ipNet := range got {
				if ipNet.String() != tt.want[i] {
					t.Errorf("CIDR %d = %q, want %q", i, ipNet.String(), tt.want[i])
				}
			}
		})
	}
}
