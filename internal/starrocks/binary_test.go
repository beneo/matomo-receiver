package starrocks

import "testing"

// idvisitor / config_id 是 VARCHAR(16)，只接受 16 位 hex；非法输入必须落成 NULL 而不是空串，
// 否则空串会混进 JOIN 键里。这几个用例钉住该契约。

func TestVisitorIDToHex(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"小写转大写", "006497fb3925fb54", "006497FB3925FB54"},
		{"已是大写则原样", "006497FB3925FB54", "006497FB3925FB54"},
		{"空串", "", ""},
		{"非 hex 字符", "006497fb3925fbZZ", ""},
		{"太短", "006497fb", ""},
		{"太长", "006497fb3925fb5400", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := VisitorIDToHex(tt.in); got != tt.want {
				t.Errorf("VisitorIDToHex(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestConfigIDToHexMatchesVisitorID(t *testing.T) {
	// 两列同为 VARCHAR(16) hex，校验规则必须一致，否则同一次富化写出的
	// visitor_id 与 config_id 会有一个变 NULL。
	for _, in := range []string{"006497fb3925fb54", "", "zzzz", "006497fb"} {
		if got, want := ConfigIDToHex(in), VisitorIDToHex(in); got != want {
			t.Errorf("ConfigIDToHex(%q) = %q, 与 VisitorIDToHex 的 %q 不一致", in, got, want)
		}
	}
}

func TestIPToString(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"IPv4", "192.168.1.1", "192.168.1.1"},
		{"IPv6 规范化", "2001:0DB8:0000:0000:0000:0000:0000:0001", "2001:db8::1"},
		{"空串", "", ""},
		{"非法", "not-an-ip", ""},
		{"越界八位组", "256.1.1.1", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IPToString(tt.in); got != tt.want {
				t.Errorf("IPToString(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestOrNilBindsNullNotEmptyString(t *testing.T) {
	tests := []struct {
		name string
		got  any
		want any
	}{
		{"合法 visitor_id", VisitorIDOrNil("006497fb3925fb54"), "006497FB3925FB54"},
		{"非法 visitor_id", VisitorIDOrNil("nope"), nil},
		{"空 visitor_id", VisitorIDOrNil(""), nil},
		{"合法 config_id", ConfigIDOrNil("006497fb3925fb54"), "006497FB3925FB54"},
		{"非法 config_id", ConfigIDOrNil("nope"), nil},
		{"合法 IP", IPToStringOrNil("192.168.1.1"), "192.168.1.1"},
		{"非法 IP", IPToStringOrNil("nope"), nil},
		{"空 IP", IPToStringOrNil(""), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got %#v, want %#v", tt.got, tt.want)
			}
		})
	}
}
