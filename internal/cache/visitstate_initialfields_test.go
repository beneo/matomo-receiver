package cache

import (
	"encoding/json"
	"testing"
)

// TestSetInitialFieldsLatches 钉住归因字段的「首次触点」语义。
//
// 回归背景：曾用 `state.LocationCountry == ""` 之类的富化结果是否为空来判断是否需要
// 重跑 SetInitialFields。GeoIP 查不到时（内网 IP、库无该网段）该条件永远成立，
// 于是同一 visit 的每个 hit 都会重跑一次，把 UTM / referer / user_id 覆盖成最后一跳的值。
func TestSetInitialFieldsLatches(t *testing.T) {
	s := &VisitStateStore{}
	state := &VisitState{IDVisit: 1, SiteID: 1}

	// 第一跳：带完整归因，GeoIP 无结果（LocationCountry 为空）。
	s.SetInitialFields(state, "user-42",
		"google", "cpc", "spring-sale", "banner-a", "shoes",
		"https://google.com/search", "1920x1080", "10.0.0.7", "zh-CN,zh;q=0.9",
		&EnrichedFields{ConfigBrowserName: "CH", RefererType: 2, RefererName: "Google"},
	)

	if !state.InitialFieldsSet {
		t.Fatal("InitialFieldsSet 应在首次调用后锁存为 true")
	}
	if state.LocationCountry != "" {
		t.Fatalf("前置条件失效：本用例要求 GeoIP 无结果，got %q", state.LocationCountry)
	}

	// 第二跳：直访、未登录、无 UTM。调用方看到 InitialFieldsSet=true 就不会再富化；
	// 这里显式再调一次，验证即便被重复调用（例如旧 visit 的一次性补齐），
	// 空值也不得抹掉已经记录的归因。
	s.SetInitialFields(state, "",
		"", "", "", "", "",
		"", "", "10.0.0.7", "zh-CN",
		&EnrichedFields{ConfigBrowserName: "CH"},
	)

	for _, tc := range []struct{ name, got, want string }{
		{"UserID", state.UserID, "user-42"},
		{"UTMSource", state.UTMSource, "google"},
		{"UTMMedium", state.UTMMedium, "cpc"},
		{"UTMCampaign", state.UTMCampaign, "spring-sale"},
		{"UTMContent", state.UTMContent, "banner-a"},
		{"UTMTerm", state.UTMTerm, "shoes"},
		{"RefererURL", state.RefererURL, "https://google.com/search"},
		{"Resolution", state.Resolution, "1920x1080"},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q（首次触点归因被空值覆盖）", tc.name, tc.got, tc.want)
		}
	}
}

// TestInitialFieldsSetRoundTrip 确保锁存标志能穿过 Redis 的 JSON 序列化，
// 否则每次从 Redis 取回 state 都会被判定为「尚未富化」，锁存等于没做。
func TestInitialFieldsSetRoundTrip(t *testing.T) {
	b, err := json.Marshal(VisitState{IDVisit: 1, InitialFieldsSet: true})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out VisitState
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !out.InitialFieldsSet {
		t.Fatal("InitialFieldsSet 未能穿过 JSON 往返")
	}
}
