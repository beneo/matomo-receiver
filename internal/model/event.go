package model

import (
	"encoding/json"
	"time"
)

// Event represents a normalized tracking hit ready for persistence.
type Event struct {
	EventID       string
	SiteID        int64
	EventType     string // pageview, event, outlink, download, search
	EventCategory string
	EventAction   string
	EventName     string
	EventValue    *float64
	ActionName    string
	URL           string
	Referer       string
	RefererURL    string // _ref attribution override retained for Worker enrichment
	VisitorID     string
	UserID        string
	UserAgent     string
	AcceptLang    string
	ScreenRes     string
	ClientIP      string
	Rand          string
	CustomVars    map[int][2]string // index -> [name, value]
	UTMSource     string
	UTMMedium     string
	UTMCampaign   string
	UTMContent    string
	UTMTerm       string
	EventTime     time.Time
	EventDate     time.Time
	ReceivedAt    time.Time

	// Outlink / Download
	LinkURL     string // link parameter - outlink URL
	DownloadURL string // download parameter - download URL

	// Site search
	SearchKeyword  string // search parameter
	SearchCategory string // search_cat parameter
	SearchCount    *int   // search_count parameter

	// Product view (non-ecommerce)
	ProductCategory string   // _pkc - product category
	ProductSKU      string   // _pks - product SKU
	ProductName     string   // _pkn - product name
	ProductPrice    *float64 // _pkp - product price

	// Ecommerce
	EcommerceID       string   // ec_id - order ID
	EcommerceItems    string   // ec_items - JSON array of items
	EcommerceSubtotal *float64 // ec_st - subtotal
	EcommerceTax      *float64 // ec_tx - tax
	EcommerceShipping *float64 // ec_sh - shipping
	EcommerceDiscount *float64 // ec_dt - discount

	// Goal tracking
	GoalID  *int     // idgoal parameter
	Revenue *float64 // revenue parameter

	// Visit control
	NewVisit   bool   // new_visit=1 forces a new visit
	IsPing     bool   // ping=1 heartbeat; updates only an existing visit's total time
	IDVisit    int64  // Visit ID from tracker (populated by tracker, consumed by sink to avoid second GetOrCreate)
	PageviewID string // pv_id parameter - Pageview ID (first 6 chars)

	// Action IDs (resolved by ActionManager)
	ActionURLID  *int64 // idaction_url - URL action ID
	ActionNameID *int64 // idaction_name - Page title action ID

	// Device detection (enriched)
	ConfigBrowserName    string // Browser short name (e.g., "CH", "FF")
	ConfigBrowserVersion string // Browser version
	ConfigOS             string // OS short name (e.g., "WIN", "MAC")
	ConfigOSVersion      string // OS version
	ConfigDeviceType     int    // Device type (0=desktop, 1=smartphone, 2=tablet)
	ConfigDeviceBrand    string // Device brand (e.g., "Apple", "Samsung")
	ConfigDeviceModel    string // Device model (e.g., "iPhone", "Galaxy S21")
	ConfigBrowserEngine  string // Browser engine (e.g., "Blink", "Gecko", "WebKit")
	ConfigClientType     int    // Client type (0=browser, 1=bot, 2=mobile app)

	// Plugin detection (from request params)
	ConfigCookie       *int // cookie param - Cookie support
	ConfigFlash        *int // fla param - Flash support
	ConfigJava         *int // java param - Java support
	ConfigPDF          *int // pdf param - PDF support
	ConfigQuickTime    *int // qt param - QuickTime support
	ConfigRealPlayer   *int // realp param - RealPlayer support
	ConfigSilverlight  *int // ag param - Silverlight support
	ConfigWindowsMedia *int // wma param - Windows Media support

	// Performance timing (from pf_* params)
	TimeNetwork       *int // pf_net - Network time (ms)
	TimeServer        *int // pf_srv - Server response time (ms)
	TimeTransfer      *int // pf_tfr - Transfer time (ms)
	TimeDOMProcessing *int // pf_dm1 - DOM processing time (ms)
	TimeDOMCompletion *int // pf_dm2 - DOM completion time (ms)
	TimeOnLoad        *int // pf_onl - onLoad time (ms)

	// Content tracking (from c_* params)
	ContentName        string // c_n - Content name
	ContentPiece       string // c_p - Content piece
	ContentTarget      string // c_t - Content target URL
	ContentInteraction string // c_i - Content interaction type

	// Custom dimensions (from dimension1-5 params)
	CustomDimensions map[int]string // dimension1-5 values

	// Visitor local time (from h/m/s params)
	VisitorLocaltime string // HH:MM:SS format

	// GeoIP (enriched)
	LocationCountry   string  // ISO 3166-1 alpha-2 country code
	LocationRegion    string  // Region/State code
	LocationCity      string  // City name
	LocationLatitude  float64 // Latitude
	LocationLongitude float64 // Longitude

	// Referrer classification (enriched)
	RefererType    int    // 1=direct, 2=search, 3=website, 6=campaign, 7=social
	RefererName    string // Source name (e.g., "Google", "Facebook")
	RefererKeyword string // Search keyword if search engine
}

// EnsureTimestamps fills derived timestamps.
func (e *Event) EnsureTimestamps(now time.Time) {
	if e.EventTime.IsZero() {
		e.EventTime = now
	}
	if e.EventDate.IsZero() {
		e.EventDate = time.Date(e.EventTime.Year(), e.EventTime.Month(), e.EventTime.Day(), 0, 0, 0, 0, e.EventTime.Location())
	}
	if e.ReceivedAt.IsZero() {
		e.ReceivedAt = now
	}
}

// HasEcommerceOrder follows PHP empty() semantics for the query-string order
// ID: both an absent value and the literal string "0" mean a cart update.
func (e Event) HasEcommerceOrder() bool {
	return e.EcommerceID != "" && e.EcommerceID != "0"
}

// Columns returns the column order used by the StarRocks client.
func (e Event) Columns() []string {
	return []string{
		"event_id", "site_id", "event_type", "event_category", "event_action", "event_name", "event_value",
		"action_name", "url", "referer", "visitor_id", "user_id", "user_agent", "accept_lang", "screen_res",
		"client_ip", "rand_token", "custom_vars", "utm_source", "utm_medium", "utm_campaign", "utm_content",
		"utm_term", "event_time", "event_date", "received_at",
	}
}

// Values returns the values aligned with Columns().
func (e Event) Values() []any {
	var custom any
	if len(e.CustomVars) > 0 {
		if b, err := json.Marshal(e.CustomVars); err == nil {
			custom = string(b)
		}
	}
	return []any{
		e.EventID,
		e.SiteID,
		e.EventType,
		e.EventCategory,
		e.EventAction,
		e.EventName,
		e.EventValue,
		e.ActionName,
		e.URL,
		e.Referer,
		e.VisitorID,
		e.UserID,
		e.UserAgent,
		e.AcceptLang,
		e.ScreenRes,
		e.ClientIP,
		e.Rand,
		custom,
		e.UTMSource,
		e.UTMMedium,
		e.UTMCampaign,
		e.UTMContent,
		e.UTMTerm,
		e.EventTime,
		e.EventDate,
		e.ReceivedAt,
	}
}
