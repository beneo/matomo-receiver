package domain

// ActionType constants matching Matomo's log_action.type values.
const (
	ActionTypeURL                = 1
	ActionTypeOutlink            = 2
	ActionTypeDownload           = 3
	ActionTypePageTitle          = 4
	ActionTypeEcommerceSKU       = 5
	ActionTypeEcommerceName      = 6
	ActionTypeEcommerceCategory  = 7
	ActionTypeSiteSearch         = 8
	ActionTypeEventCategory      = 10
	ActionTypeEventAction        = 11
	ActionTypeEventName          = 12
	ActionTypeContentName        = 13
	ActionTypeContentPiece       = 14
	ActionTypeContentTarget      = 15
	ActionTypeContentInteraction = 16
	ActionTypeProductSKU         = 17
	ActionTypeProductName        = 18
	ActionTypeProductCategory    = 19
)

// ActionEntry represents an entry in the log_action dictionary table.
type ActionEntry struct {
	ID        int64
	Name      string
	Hash      int64
	Type      int
	URLPrefix *int
	IsNew     bool // true if this action needs to be inserted
}

// NewActionEntry creates a new action entry that needs to be inserted.
func NewActionEntry(id int64, name string, hash int64, actionType int) *ActionEntry {
	return &ActionEntry{
		ID:    id,
		Name:  name,
		Hash:  hash,
		Type:  actionType,
		IsNew: true,
	}
}

// ExistingActionEntry creates an action entry from cache (no insert needed).
func ExistingActionEntry(id int64, name string, hash int64, actionType int) *ActionEntry {
	return &ActionEntry{
		ID:    id,
		Name:  name,
		Hash:  hash,
		Type:  actionType,
		IsNew: false,
	}
}

// ActionTypeName returns the string name of an action type.
func ActionTypeName(t int) string {
	switch t {
	case ActionTypeURL:
		return "url"
	case ActionTypeOutlink:
		return "outlink"
	case ActionTypeDownload:
		return "download"
	case ActionTypePageTitle:
		return "page_title"
	case ActionTypeEcommerceSKU:
		return "ecommerce_sku"
	case ActionTypeEcommerceName:
		return "ecommerce_name"
	case ActionTypeEcommerceCategory:
		return "ecommerce_category"
	case ActionTypeSiteSearch:
		return "site_search"
	case ActionTypeEventCategory:
		return "event_category"
	case ActionTypeEventAction:
		return "event_action"
	case ActionTypeEventName:
		return "event_name"
	case ActionTypeContentName:
		return "content_name"
	case ActionTypeContentPiece:
		return "content_piece"
	case ActionTypeContentTarget:
		return "content_target"
	case ActionTypeContentInteraction:
		return "content_interaction"
	case ActionTypeProductSKU:
		return "product_sku"
	case ActionTypeProductName:
		return "product_name"
	case ActionTypeProductCategory:
		return "product_category"
	default:
		return "unknown"
	}
}

// ExtractURLPrefix extracts the URL prefix (scheme + domain index).
// This is used for optimizing URL storage in log_action.
// Returns nil if no prefix can be extracted.
func ExtractURLPrefix(url string) *int {
	// Simple implementation - full impl would match Matomo's prefix constants
	// 0 = http://
	// 1 = http://www.
	// 2 = https://
	// 3 = https://www.
	if len(url) < 7 {
		return nil
	}

	switch {
	case len(url) >= 12 && url[:12] == "https://www.":
		prefix := 3
		return &prefix
	case len(url) >= 8 && url[:8] == "https://":
		prefix := 2
		return &prefix
	case len(url) >= 11 && url[:11] == "http://www.":
		prefix := 1
		return &prefix
	case len(url) >= 7 && url[:7] == "http://":
		prefix := 0
		return &prefix
	}

	return nil
}
