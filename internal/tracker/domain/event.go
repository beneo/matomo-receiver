// Package domain contains domain models for the tracker.
package domain

import (
	"encoding/json"
	"time"
)

// Event represents a normalized tracking event ready for persistence.
// This extends the original model.Event with fields required for full Matomo compatibility.
type Event struct {
	// Core identifiers
	EventID   string
	SiteID    int64
	VisitorID string
	UserID    string
	IDVisit   int64

	// Action info
	Type       string // Alias for EventType (used by VisitManager)
	EventType  string // pageview, event, outlink, download, search
	ActionName string
	URL        string
	Referer    string
	PageviewID string    // pv_id parameter
	Timestamp  time.Time // Alias for EventTime (used by VisitManager)

	// Action IDs (resolved by ActionManager)
	ActionURLID  int64
	ActionNameID int64

	// Event tracking
	EventCategory string
	EventAction   string
	EventName     string
	EventValue    *float64

	// Outlink/Download
	LinkURL     string
	DownloadURL string

	// Site search
	SearchKeyword  string
	SearchCategory string
	SearchCount    *int

	// Content tracking (c_* params)
	ContentName        string
	ContentPiece       string
	ContentTarget      string
	ContentInteraction string

	// Performance timing (pf_* params)
	NetworkTime   *int // pf_net
	ServerTime    *int // pf_srv
	TransferTime  *int // pf_tfr
	DOMProcessing *int // pf_dm1
	DOMComplete   *int // pf_dm2
	OnLoadTime    *int // pf_onl

	// Ecommerce
	EcommerceID       string   // ec_id
	EcommerceItems    string   // ec_items JSON
	EcommerceSubtotal *float64 // ec_st
	EcommerceTax      *float64 // ec_tx
	EcommerceShipping *float64 // ec_sh
	EcommerceDiscount *float64 // ec_dt

	// Product tracking (for product view pages, _pk* params)
	ProductSKU        string   // _pks param
	ProductName       string   // _pkn param
	ProductCategory   string   // _pkc param (first category)
	ProductCategories []string // _pkc param (all categories, max 5)
	ProductPrice      *float64 // _pkp param

	// Goals
	GoalID  *int
	Revenue *float64

	// Campaign/UTM
	UTMSource   string
	UTMMedium   string
	UTMCampaign string
	UTMContent  string
	UTMTerm     string

	// Referer source (computed)
	RefererType    int    // 0=direct, 1=search, 2=website, 6=campaign
	RefererName    string // _rcn
	RefererKeyword string // _rck
	RefererURL     string

	// Device/Browser
	UserAgent  string
	AcceptLang string
	ScreenRes  string
	ClientIP   string
	Rand       string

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

	// Visitor local time (from h/m/s params)
	VisitorLocaltime string // HH:MM:SS format

	// Performance timing aliases (for sink_adapter compatibility)
	TimeNetwork       *int // pf_net - alias for NetworkTime
	TimeServer        *int // pf_srv - alias for ServerTime
	TimeTransfer      *int // pf_tfr - alias for TransferTime
	TimeDOMProcessing *int // pf_dm1 - alias for DOMProcessing
	TimeDOMCompletion *int // pf_dm2 - alias for DOMComplete
	TimeOnLoad        *int // pf_onl - alias for OnLoadTime

	// GeoIP (enriched)
	LocationCountry   string  // ISO 3166-1 alpha-2 country code
	LocationRegion    string  // Region/State code
	LocationCity      string  // City name
	LocationLatitude  float64 // Latitude
	LocationLongitude float64 // Longitude

	// Custom
	CustomVars       map[string]string
	CustomDimensions map[int]string

	// Timestamps
	EventTime  time.Time
	EventDate  time.Time
	ReceivedAt time.Time

	// Visit context (populated by visit manager)
	TimeSpentRefAction int
	PageviewPosition   int
	IsNewVisit         bool

	// Action references for previous action (for time_spent_ref_action calculation)
	ActionURLRefID  *int64
	ActionNameRefID *int64

	// Control flags
	IsPing        bool
	ForceNewVisit bool

	// Visitor recognition
	VisitorReturning   int    // 0=new, 1=returning
	VisitorCountVisits int    // number of visits
	ConfigID           string // browser fingerprint hash
}

// EnsureTimestamps fills derived timestamps.
func (e *Event) EnsureTimestamps(now time.Time) {
	if e.EventTime.IsZero() {
		e.EventTime = now
	}
	if e.EventDate.IsZero() {
		e.EventDate = time.Date(
			e.EventTime.Year(), e.EventTime.Month(), e.EventTime.Day(),
			0, 0, 0, 0, e.EventTime.Location(),
		)
	}
	if e.ReceivedAt.IsZero() {
		e.ReceivedAt = now
	}
}

// Columns returns column names for wide-table StarRocks insert.
func (e *Event) Columns() []string {
	return []string{
		"event_id", "site_id", "event_type", "event_category", "event_action", "event_name", "event_value",
		"action_name", "url", "referer", "visitor_id", "user_id", "user_agent", "accept_lang", "screen_res",
		"client_ip", "rand_token", "custom_vars", "utm_source", "utm_medium", "utm_campaign", "utm_content",
		"utm_term", "event_time", "event_date", "received_at",
	}
}

// Values returns values aligned with Columns().
func (e *Event) Values() []interface{} {
	var custom interface{}
	if len(e.CustomVars) > 0 {
		if b, err := json.Marshal(e.CustomVars); err == nil {
			custom = string(b)
		}
	}
	return []interface{}{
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

// IsPageview returns true if this is a pageview event.
func (e *Event) IsPageview() bool {
	return e.EventType == "pageview"
}

// IsEvent returns true if this is a custom event.
func (e *Event) IsEvent() bool {
	return e.EventType == "event"
}

// IsOutlink returns true if this is an outlink event.
func (e *Event) IsOutlink() bool {
	return e.EventType == "outlink"
}

// IsDownload returns true if this is a download event.
func (e *Event) IsDownload() bool {
	return e.EventType == "download"
}

// IsSearch returns true if this is a site search event.
func (e *Event) IsSearch() bool {
	return e.EventType == "search"
}

// HasEcommerce returns true if this event has ecommerce data.
func (e *Event) HasEcommerce() bool {
	return e.EcommerceID != ""
}

// HasGoal returns true if this event has a goal conversion.
func (e *Event) HasGoal() bool {
	return e.GoalID != nil && *e.GoalID > 0
}

// HasContent returns true if this event has content tracking data.
func (e *Event) HasContent() bool {
	return e.ContentName != "" || e.ContentPiece != ""
}

// HasPerformance returns true if this event has performance timing data.
func (e *Event) HasPerformance() bool {
	return e.NetworkTime != nil || e.ServerTime != nil ||
		e.TransferTime != nil || e.DOMProcessing != nil ||
		e.DOMComplete != nil || e.OnLoadTime != nil
}
