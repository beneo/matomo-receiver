package domain

import "time"

// Goal ID constants matching Matomo.
const (
	GoalIDCart   = -1 // Ecommerce abandoned cart
	GoalIDOrder  = 0  // Ecommerce order
	GoalIDManual = 1  // First manual goal ID
)

// GoalMatchType constants.
const (
	GoalMatchTypeURL             = "url"
	GoalMatchTypeTitle           = "title"
	GoalMatchTypeEvent           = "event"
	GoalMatchTypeExternalWebsite = "external_website"
	GoalMatchTypeFile            = "file"
	GoalMatchTypeManual          = "manually"
)

// GoalPatternType constants.
const (
	GoalPatternContains = "contains"
	GoalPatternExact    = "exact"
	GoalPatternRegex    = "regex"
)

// Goal represents a conversion goal definition.
type Goal struct {
	IDGoal        int
	IDSite        int64
	Name          string
	Description   string
	MatchType     string // url, title, event, external_website, file, manually
	PatternType   string // contains, exact, regex
	Pattern       string
	CaseSensitive bool
	Revenue       float64
	AllowMultiple bool   // Allow multiple conversions per visit
	EventCategory string // For event goals
	EventAction   string // For event goals
	EventName     string // For event goals (optional)
	Deleted       bool
}

// IsEcommerceGoal returns true if this is an ecommerce goal (cart or order).
func (g *Goal) IsEcommerceGoal() bool {
	return g.IDGoal == GoalIDCart || g.IDGoal == GoalIDOrder
}

// IsManualGoal returns true if this goal is triggered manually via idgoal param.
func (g *Goal) IsManualGoal() bool {
	return g.MatchType == GoalMatchTypeManual
}

// Conversion represents a goal conversion.
type Conversion struct {
	// Core identifiers
	IDVisit    int64
	IDSite     int64
	IDGoal     int
	VisitorID  string
	ServerTime time.Time

	// Action context
	IDActionURL *int64
	IDLinkVA    *int64 // Link to log_link_visit_action
	URL         string
	PageviewID  string

	// Referer info
	RefererType    int
	RefererName    string
	RefererKeyword string
	RefererURL     string

	// Campaign
	UTMSource   string
	UTMMedium   string
	UTMCampaign string
	UTMContent  string
	UTMTerm     string

	// Revenue
	Revenue         *float64
	RevenueSubtotal *float64
	RevenueTax      *float64
	RevenueShipping *float64
	RevenueDiscount *float64

	// Ecommerce specific
	Items   int    // Number of items in order
	OrderID string // ec_id for orders

	// Custom dimensions
	CustomDimension1 string
	CustomDimension2 string
	CustomDimension3 string
	CustomDimension4 string
	CustomDimension5 string

	// Visitor context
	VisitorReturning   int
	VisitorCountVisits int

	// Device/Browser
	ConfigID string
	ClientIP string

	// Location
	LocationCountry string
	LocationRegion  string
	LocationCity    string
}

// ConversionItem represents an ecommerce order item.
type ConversionItem struct {
	IDVisit    int64
	IDSite     int64
	IDOrder    string // ec_id
	ServerTime time.Time
	VisitorID  string

	// Item details
	IDActionSKU       int64
	IDActionName      int64
	IDActionCategory  int64
	IDActionCategory2 int64
	IDActionCategory3 int64
	IDActionCategory4 int64
	IDActionCategory5 int64

	Price    float64
	Quantity int
	Deleted  bool

	// Raw values (before action ID resolution)
	SKU       string
	Name      string
	Category  string
	Category2 string
	Category3 string
	Category4 string
	Category5 string
}

// NewConversion creates a new conversion from event data.
func NewConversion(idVisit int64, siteID int64, goalID int, visitorID string, serverTime time.Time) *Conversion {
	return &Conversion{
		IDVisit:    idVisit,
		IDSite:     siteID,
		IDGoal:     goalID,
		VisitorID:  visitorID,
		ServerTime: serverTime,
	}
}

// SetRevenue sets all revenue fields from ecommerce data.
func (c *Conversion) SetRevenue(revenue, subtotal, tax, shipping, discount *float64) {
	c.Revenue = revenue
	c.RevenueSubtotal = subtotal
	c.RevenueTax = tax
	c.RevenueShipping = shipping
	c.RevenueDiscount = discount
}

// SetCampaign sets campaign/UTM fields.
func (c *Conversion) SetCampaign(source, medium, campaign, content, term string) {
	c.UTMSource = source
	c.UTMMedium = medium
	c.UTMCampaign = campaign
	c.UTMContent = content
	c.UTMTerm = term
}

// SetReferer sets referer fields.
func (c *Conversion) SetReferer(refType int, name, keyword, url string) {
	c.RefererType = refType
	c.RefererName = name
	c.RefererKeyword = keyword
	c.RefererURL = url
}

// IsOrder returns true if this is an ecommerce order conversion.
func (c *Conversion) IsOrder() bool {
	return c.IDGoal == GoalIDOrder
}

// IsCart returns true if this is an abandoned cart conversion.
func (c *Conversion) IsCart() bool {
	return c.IDGoal == GoalIDCart
}

// GoalConversionResult contains the result of goal matching.
type GoalConversionResult struct {
	Conversions []*Conversion
	Items       []*ConversionItem // For ecommerce orders
}

// HasConversions returns true if any goals were converted.
func (r *GoalConversionResult) HasConversions() bool {
	return len(r.Conversions) > 0
}

// HasItems returns true if there are ecommerce items.
func (r *GoalConversionResult) HasItems() bool {
	return len(r.Items) > 0
}

// GetTotalRevenue returns the sum of all conversion revenues.
func (r *GoalConversionResult) GetTotalRevenue() float64 {
	var total float64
	for _, c := range r.Conversions {
		if c.Revenue != nil {
			total += *c.Revenue
		}
	}
	return total
}
