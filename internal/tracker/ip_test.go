package tracker

import (
	"testing"
)

func TestAnonymizeIP_IPv4(t *testing.T) {
	tests := []struct {
		name     string
		ip       string
		maskIPv4 int
		want     string
	}{
		{
			name:     "mask 1 octet",
			ip:       "192.168.1.100",
			maskIPv4: 1,
			want:     "192.168.1.0",
		},
		{
			name:     "mask 2 octets",
			ip:       "192.168.1.100",
			maskIPv4: 2,
			want:     "192.168.0.0",
		},
		{
			name:     "mask 3 octets",
			ip:       "192.168.1.100",
			maskIPv4: 3,
			want:     "192.0.0.0",
		},
		{
			name:     "mask 0 clamps to 1",
			ip:       "192.168.1.100",
			maskIPv4: 0,
			want:     "192.168.1.0",
		},
		{
			name:     "mask 4 clamps to 3",
			ip:       "192.168.1.100",
			maskIPv4: 4,
			want:     "192.0.0.0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := AnonymizeIP(tt.ip, tt.maskIPv4, 3)
			if got != tt.want {
				t.Errorf("AnonymizeIP(%q, %d) = %q, want %q", tt.ip, tt.maskIPv4, got, tt.want)
			}
		})
	}
}

func TestAnonymizeIP_IPv6(t *testing.T) {
	tests := []struct {
		name     string
		ip       string
		maskIPv6 int
		want     string
	}{
		{
			name:     "mask 1 group",
			ip:       "2001:db8:85a3:8d3:1319:8a2e:370:7348",
			maskIPv6: 1,
			want:     "2001:db8:85a3:8d3:1319:8a2e:370:0", // Go format
		},
		{
			name:     "mask 3 groups",
			ip:       "2001:db8:85a3:8d3:1319:8a2e:370:7348",
			maskIPv6: 3,
			want:     "2001:db8:85a3:8d3:1319::", // Go collapses multiple zeros
		},
		{
			name:     "mask 7 groups",
			ip:       "2001:db8:85a3:8d3:1319:8a2e:370:7348",
			maskIPv6: 7,
			want:     "2001::",
		},
		{
			name:     "mask 0 clamps to 1",
			ip:       "2001:db8:85a3:8d3:1319:8a2e:370:7348",
			maskIPv6: 0,
			want:     "2001:db8:85a3:8d3:1319:8a2e:370:0",
		},
		{
			name:     "mask 8 clamps to 7",
			ip:       "2001:db8:85a3:8d3:1319:8a2e:370:7348",
			maskIPv6: 8,
			want:     "2001::",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := AnonymizeIP(tt.ip, 2, tt.maskIPv6)
			if got != tt.want {
				t.Errorf("AnonymizeIP(%q, %d) = %q, want %q", tt.ip, tt.maskIPv6, got, tt.want)
			}
		})
	}
}

func TestIPProcessor_IsTrustedProxy(t *testing.T) {
	cfg := &IPConfig{
		TrustedProxies: []string{
			"10.0.0.0/8",
			"172.16.0.0/12",
			"192.168.1.1",
		},
	}
	processor := NewIPProcessor(cfg)

	tests := []struct {
		ip   string
		want bool
	}{
		{"10.0.0.1", true},
		{"10.255.255.255", true},
		{"172.16.0.1", true},
		{"172.31.255.255", true},
		{"192.168.1.1", true},
		{"192.168.1.2", false},
		{"8.8.8.8", false},
		{"invalid", false},
	}

	for _, tt := range tests {
		t.Run(tt.ip, func(t *testing.T) {
			got := processor.IsTrustedProxy(tt.ip)
			if got != tt.want {
				t.Errorf("IsTrustedProxy(%q) = %v, want %v", tt.ip, got, tt.want)
			}
		})
	}
}

func TestIPProcessor_ProcessIP(t *testing.T) {
	cfg := &IPConfig{
		TrustedProxies:      []string{"10.0.0.0/8"},
		EnableAnonymization: false,
	}
	processor := NewIPProcessor(cfg)

	tests := []struct {
		name      string
		remoteIP  string
		headers   map[string]string
		wantIP    string
		wantProxy bool
	}{
		{
			name:      "direct connection - not trusted",
			remoteIP:  "8.8.8.8",
			headers:   nil,
			wantIP:    "8.8.8.8",
			wantProxy: false,
		},
		{
			name:     "from trusted proxy with XFF",
			remoteIP: "10.0.0.1",
			headers: map[string]string{
				"X-Forwarded-For": "203.0.113.50, 10.0.0.2",
			},
			wantIP:    "203.0.113.50",
			wantProxy: true,
		},
		{
			name:      "from trusted proxy without XFF",
			remoteIP:  "10.0.0.1",
			headers:   nil,
			wantIP:    "10.0.0.1",
			wantProxy: false,
		},
		{
			name:     "from trusted proxy with X-Real-IP",
			remoteIP: "10.0.0.1",
			headers: map[string]string{
				"X-Real-IP": "203.0.113.100",
			},
			wantIP:    "203.0.113.100",
			wantProxy: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotIP, gotProxy := processor.ProcessIP(tt.remoteIP, tt.headers)
			if gotIP != tt.wantIP {
				t.Errorf("ProcessIP() IP = %q, want %q", gotIP, tt.wantIP)
			}
			if gotProxy != tt.wantProxy {
				t.Errorf("ProcessIP() proxy = %v, want %v", gotProxy, tt.wantProxy)
			}
		})
	}
}

func TestIPProcessor_ProcessIP_WithAnonymization(t *testing.T) {
	cfg := &IPConfig{
		TrustedProxies:      []string{"10.0.0.0/8"},
		EnableAnonymization: true,
		AnonymizeMaskIPv4:   2,
		AnonymizeMaskIPv6:   3,
	}
	processor := NewIPProcessor(cfg)

	tests := []struct {
		name     string
		remoteIP string
		headers  map[string]string
		wantIP   string
	}{
		{
			name:     "anonymize direct connection",
			remoteIP: "203.0.113.50",
			headers:  nil,
			wantIP:   "203.0.0.0",
		},
		{
			name:     "anonymize from proxy",
			remoteIP: "10.0.0.1",
			headers: map[string]string{
				"X-Forwarded-For": "192.168.1.100",
			},
			wantIP: "192.168.0.0",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotIP, _ := processor.ProcessIP(tt.remoteIP, tt.headers)
			if gotIP != tt.wantIP {
				t.Errorf("ProcessIP() = %q, want %q", gotIP, tt.wantIP)
			}
		})
	}
}

func TestParseTrustedProxies(t *testing.T) {
	tests := []struct {
		input string
		want  int
	}{
		{"", 0},
		{"10.0.0.0/8", 1},
		{"10.0.0.0/8,172.16.0.0/12", 2},
		{"10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16", 3},
		{"  10.0.0.0/8  ,  172.16.0.0/12  ", 2},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := ParseTrustedProxies(tt.input)
			if len(got) != tt.want {
				t.Errorf("ParseTrustedProxies(%q) returned %d items, want %d", tt.input, len(got), tt.want)
			}
		})
	}
}
