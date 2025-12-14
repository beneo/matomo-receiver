package tracker

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// requestParser implements RequestParser interface.
type requestParser struct {
	backtrackWindow time.Duration // max allowed backtrack time (default 4 hours)
}

// NewRequestParser creates a new request parser.
func NewRequestParser(backtrackWindow time.Duration) RequestParser {
	if backtrackWindow == 0 {
		backtrackWindow = 4 * time.Hour // PHP default
	}
	return &requestParser{
		backtrackWindow: backtrackWindow,
	}
}

// visitorIDRegex validates 16 hex character visitor ID (PHP: binary(8) = 16 hex chars)
var visitorIDRegex = regexp.MustCompile(`^[0-9a-fA-F]{16}$`)

// getUserIdHashed converts user_id (uid) to visitor_id using SHA1 hash.
// Matches PHP implementation: MatomoTracker::getUserIdHashed()
// PHP: return substr(sha1($userId), 0, 16);
func getUserIdHashed(userId string) string {
	h := sha1.Sum([]byte(userId))
	return strings.ToUpper(hex.EncodeToString(h[:])[:16])
}

// Parse converts RequestMeta to ParsedRequest with full validation.
func (p *requestParser) Parse(ctx context.Context, meta *RequestMeta) (*ParsedRequest, error) {
	values := meta.QueryParams
	if values == nil {
		values = url.Values{}
	}

	req := &ParsedRequest{
		ReceivedAt: meta.ReceivedAt,
	}

	// Extract headers with fallback
	req.UserAgent = getHeader(meta.Headers, "User-Agent")
	req.AcceptLang = parseAcceptLanguage(getHeader(meta.Headers, "Accept-Language"))
	req.ClientIP = meta.RemoteIP

	// ============ Core Parameters ============

	// idsite (required, must be positive integer)
	//
	// 架构决策：仅验证格式，不检查 idsite 是否存在于数据库中
	//
	// 理由：
	// 1. Go Tracker 是独立服务，不应该依赖 StarRocks 的站点配置表
	// 2. PHP Matomo 是一体化系统，可以直接查询 MySQL；Go 版本需要额外的数据库连接
	// 3. 无效 idsite 的数据可以在 StarRocks 中通过 SQL 后置过滤：
	//    SELECT * FROM log_visit WHERE idsite IN (SELECT idsite FROM matomo_site)
	// 4. 如果需要检查，可以启用 EnableExclusions + 配置 SiteCache
	//
	// PHP Matomo 行为参考：
	// - core/Tracker/Request.php:getIdSite() 会检查站点是否存在
	// - 不存在时抛出 UnexpectedWebsiteFoundException，返回 HTTP 400
	siteIDStr := values.Get("idsite")
	if siteIDStr == "" {
		return nil, fmt.Errorf("idsite is required")
	}
	siteID, err := strconv.ParseInt(siteIDStr, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("invalid idsite: %w", err)
	}
	if siteID <= 0 {
		return nil, fmt.Errorf("idsite must be a positive integer")
	}
	req.SiteID = siteID

	// rec=1 is required to record (PHP: VisitExcluded.php:78-89)
	rec := values.Get("rec")
	if rec != "" && rec != "1" {
		return nil, fmt.Errorf("rec must be 1")
	}
	if rec == "" {
		// PHP excludes requests without rec=1
		return nil, fmt.Errorf("rec=1 is required")
	}

	// ============ Visitor Identity ============

	// _id or cid (visitor ID, should be 16 hex chars)
	visitorID := firstNonEmpty(values.Get("_id"), values.Get("cid"))
	if visitorID != "" {
		if !visitorIDRegex.MatchString(visitorID) {
			return nil, fmt.Errorf("visitor ID must be 16 hexadecimal characters")
		}
		req.VisitorID = visitorID
	}
	// Note: If visitorID is empty, leave it empty here.
	// VisitManager will try heuristic attribution first (config_id + IP matching),
	// then generate a random ID if no match is found.

	req.UserID = values.Get("uid")

	// When uid is provided, use SHA1(uid)[:16] as visitor_id
	// This matches PHP behavior: enable_userid_overwrites_visitorid (default: true)
	// PHP: core/Tracker/Visit.php:594-602
	if req.UserID != "" {
		req.VisitorID = getUserIdHashed(req.UserID)
	}

	// ============ URL/Action Parameters ============

	req.ActionName = values.Get("action_name")
	req.URL = values.Get("url")
	req.Referer = values.Get("urlref")
	req.ScreenRes = values.Get("res")
	req.Rand = firstNonEmpty(values.Get("rand"), values.Get("r"))

	// ============ Pageview ID (pv_id) ============
	req.PageviewID = values.Get("pv_id")

	// ============ Ping/Heartbeat ============
	if values.Get("ping") == "1" {
		req.IsPing = true
	}

	// ============ Event Type Classification ============
	// Priority: link > download > search > event > pageview
	if link := values.Get("link"); link != "" {
		req.EventType = "outlink"
		req.LinkURL = link
	} else if dl := values.Get("download"); dl != "" {
		req.EventType = "download"
		req.DownloadURL = dl
	} else if search := values.Get("search"); search != "" {
		req.EventType = "search"
		req.SearchKeyword = search
		req.SearchCategory = values.Get("search_cat")
		if sc := values.Get("search_count"); sc != "" {
			if n, err := strconv.Atoi(sc); err == nil {
				req.SearchCount = &n
			}
		}
	} else if hasEventParams(values) {
		req.EventType = "event"
		req.EventCategory = values.Get("e_c")
		req.EventAction = values.Get("e_a")
		req.EventName = values.Get("e_n")
		if ev := values.Get("e_v"); ev != "" {
			if f, err := strconv.ParseFloat(ev, 64); err == nil {
				req.EventValue = &f
			}
		}
	} else {
		req.EventType = "pageview"
	}

	// ============ Content Tracking (c_* params) ============
	req.ContentName = values.Get("c_n")
	req.ContentPiece = values.Get("c_p")
	req.ContentTarget = values.Get("c_t")
	req.ContentInteraction = values.Get("c_i")

	// ============ Performance Timing (pf_* params) ============
	req.NetworkTime = parseOptionalInt(values.Get("pf_net"))
	req.ServerTime = parseOptionalInt(values.Get("pf_srv"))
	req.TransferTime = parseOptionalInt(values.Get("pf_tfr"))
	req.DOMProcessing = parseOptionalInt(values.Get("pf_dm1"))
	req.DOMComplete = parseOptionalInt(values.Get("pf_dm2"))
	req.OnLoadTime = parseOptionalInt(values.Get("pf_onl"))

	// ============ Product View Parameters (_pk*) ============
	// Non-ecommerce product tracking (for browsing/viewing products)
	req.ProductCategory = values.Get("_pkc")
	req.ProductSKU = values.Get("_pks")
	req.ProductName = values.Get("_pkn")
	req.ProductPrice = parseOptionalFloat(values.Get("_pkp"))

	// ============ Ecommerce Parameters ============
	req.EcommerceID = values.Get("ec_id")
	req.EcommerceItems = values.Get("ec_items")
	req.EcommerceSubtotal = parseOptionalFloat(values.Get("ec_st"))
	req.EcommerceTax = parseOptionalFloat(values.Get("ec_tx"))
	req.EcommerceShipping = parseOptionalFloat(values.Get("ec_sh"))
	req.EcommerceDiscount = parseOptionalFloat(values.Get("ec_dt"))

	// ============ Goal Parameters ============
	if idgoal := values.Get("idgoal"); idgoal != "" {
		n, err := strconv.Atoi(idgoal)
		if err != nil {
			return nil, fmt.Errorf("invalid idgoal: must be an integer")
		}
		req.GoalID = &n
	}
	req.Revenue = parseOptionalFloat(values.Get("revenue"))

	// ============ Campaign/UTM Parameters ============
	req.UTMSource = values.Get("utm_source")
	req.UTMMedium = values.Get("utm_medium")
	req.UTMCampaign = values.Get("utm_campaign")
	req.UTMContent = values.Get("utm_content")
	req.UTMTerm = values.Get("utm_term")

	// ============ Referer Source Parameters (_ref, _rcn, _rck, _refts) ============
	req.RefererURL = values.Get("_ref")
	req.RefererName = values.Get("_rcn")
	req.RefererKeyword = values.Get("_rck")
	if refts := values.Get("_refts"); refts != "" {
		if ts, err := strconv.ParseInt(refts, 10, 64); err == nil {
			req.RefererTimestamp = &ts
		}
	}

	// ============ Custom Variables ============
	req.CustomVars = parseCustomVars(values)

	// ============ Custom Dimensions ============
	req.CustomDimensions = parseCustomDimensions(values)

	// ============ Plugin Detection (browser capabilities) ============
	req.ConfigCookie = parseBoolInt(values.Get("cookie"))
	req.ConfigFlash = parseBoolInt(values.Get("fla"))
	req.ConfigJava = parseBoolInt(values.Get("java"))
	req.ConfigPDF = parseBoolInt(values.Get("pdf"))
	req.ConfigQuickTime = parseBoolInt(values.Get("qt"))
	req.ConfigRealPlayer = parseBoolInt(values.Get("realp"))
	req.ConfigSilverlight = parseBoolInt(values.Get("ag"))
	req.ConfigWindowsMedia = parseBoolInt(values.Get("wma"))

	// ============ Visitor Local Time (h/m/s params) ============
	if h := values.Get("h"); h != "" {
		m := values.Get("m")
		s := values.Get("s")
		if m == "" {
			m = "0"
		}
		if s == "" {
			s = "0"
		}
		req.VisitorLocaltime = fmt.Sprintf("%02s:%02s:%02s", padLeft(h, 2), padLeft(m, 2), padLeft(s, 2))
	}

	// ============ Override Parameters (require auth in future) ============
	// ua - User Agent override
	if ua := values.Get("ua"); ua != "" {
		req.UserAgent = ua
	}
	// lang - Accept-Language override
	if lang := values.Get("lang"); lang != "" {
		req.AcceptLang = lang
	}
	// cip - Client IP override (should require token_auth)
	if cip := values.Get("cip"); cip != "" {
		req.ClientIP = cip
		req.HasClientIPOverride = true // Mark as override for security validation
	}

	// ============ Visit Control ============
	if values.Get("new_visit") == "1" {
		req.ForceNewVisit = true
	}

	// ============ Token Auth ============
	req.TokenAuth = values.Get("token_auth")
	if req.TokenAuth != "" {
		req.IsAuthenticated = true // Will be validated in auth phase
	}

	// ============ Clock Delta Offset (cdo) ============
	if cdo := values.Get("cdo"); cdo != "" {
		if offset, err := strconv.ParseInt(cdo, 10, 64); err == nil {
			req.ClockDeltaOffset = &offset
		}
	}

	// ============ Timestamp Parsing ============
	now := meta.ReceivedAt
	if now.IsZero() {
		now = time.Now()
	}

	eventTime, hasCustomTime := p.parseEventTime(values, now, req.ClockDeltaOffset)
	req.EventTime = eventTime
	req.HasCustomTime = hasCustomTime

	// Store custom time for auth validation
	if hasCustomTime {
		req.CustomTime = &eventTime
	}

	return req, nil
}

// parseEventTime parses event timestamp from various parameters.
// Returns the parsed time and whether a custom time (cdt) was provided.
// PHP: core/Tracker/Request.php::getCustomTimestamp()
func (p *requestParser) parseEventTime(values url.Values, now time.Time, cdo *int64) (time.Time, bool) {
	var eventTime time.Time
	hasCustomTime := false

	// cdt - Custom datetime (YYYY-MM-DD HH:MM:SS or Unix timestamp)
	if cdt := values.Get("cdt"); cdt != "" {
		// Try standard format first
		if ts, err := time.ParseInLocation("2006-01-02 15:04:05", cdt, time.Local); err == nil {
			eventTime = ts
			hasCustomTime = true
		} else if unix, err := strconv.ParseInt(cdt, 10, 64); err == nil {
			// Try Unix timestamp
			eventTime = time.Unix(unix, 0)
			hasCustomTime = true
		}
	}

	// If no cdt, try h/m/s - Time of day components
	if !hasCustomTime {
		h := values.Get("h")
		m := values.Get("m")
		s := values.Get("s")
		if h != "" || m != "" || s != "" {
			hh, _ := strconv.Atoi(h)
			mm, _ := strconv.Atoi(m)
			ss, _ := strconv.Atoi(s)
			eventTime = time.Date(now.Year(), now.Month(), now.Day(), hh, mm, ss, 0, now.Location())
		} else {
			eventTime = now
		}
	}

	// Apply clock delta offset (cdo) if provided
	// PHP: cdo is the difference between client and server time in seconds
	if cdo != nil && *cdo != 0 {
		eventTime = eventTime.Add(time.Duration(*cdo) * time.Second)
	}

	return eventTime, hasCustomTime
}

// hasEventParams checks if any event parameter is present.
func hasEventParams(values url.Values) bool {
	return values.Get("e_c") != "" || values.Get("e_a") != "" ||
		values.Get("e_n") != "" || values.Get("e_v") != ""
}

// parseOptionalInt parses an optional integer parameter.
func parseOptionalInt(s string) *int {
	if s == "" {
		return nil
	}
	if n, err := strconv.Atoi(s); err == nil {
		return &n
	}
	return nil
}

// parseOptionalFloat parses an optional float parameter.
func parseOptionalFloat(s string) *float64 {
	if s == "" {
		return nil
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return &f
	}
	return nil
}

// parseCustomVars parses _cvar or cvar JSON parameter.
// PHP format: {"1":["name","value"],"2":["name2","value2"]}
// Returns map[int][2]string where index is 1-5 and value is [name, value]
func parseCustomVars(values url.Values) map[int][2]string {
	for _, key := range []string{"_cvar", "cvar"} {
		if raw := values.Get(key); raw != "" {
			// Try new PHP format: {"1":["name","value"]}
			var newFormat map[string][]string
			if err := json.Unmarshal([]byte(raw), &newFormat); err == nil && len(newFormat) > 0 {
				result := make(map[int][2]string, len(newFormat))
				for k, v := range newFormat {
					if idx, err := strconv.Atoi(k); err == nil && idx >= 1 && idx <= 200 {
						if len(v) >= 2 {
							result[idx] = [2]string{v[0], v[1]}
						} else if len(v) == 1 {
							result[idx] = [2]string{v[0], ""}
						}
					}
				}
				if len(result) > 0 {
					return result
				}
			}

			// Try legacy flat format for backward compatibility: {"key":"value"}
			var flatFormat map[string]any
			if err := json.Unmarshal([]byte(raw), &flatFormat); err == nil {
				result := make(map[int][2]string, len(flatFormat))
				idx := 1
				for k, v := range flatFormat {
					if idx > 200 {
						break // Limit to reasonable number
					}
					result[idx] = [2]string{k, toString(v)}
					idx++
				}
				if len(result) > 0 {
					return result
				}
			}
		}
	}
	return nil
}

// parseCustomDimensions parses dimension1, dimension2, ... parameters.
func parseCustomDimensions(values url.Values) map[int]string {
	dims := make(map[int]string)
	for key, vals := range values {
		if strings.HasPrefix(key, "dimension") && len(vals) > 0 {
			numStr := strings.TrimPrefix(key, "dimension")
			if num, err := strconv.Atoi(numStr); err == nil && num > 0 {
				dims[num] = vals[0]
			}
		}
	}
	if len(dims) == 0 {
		return nil
	}
	return dims
}

// getHeader gets a header value case-insensitively.
func getHeader(headers map[string]string, key string) string {
	if headers == nil {
		return ""
	}
	// Try exact match first
	if v, ok := headers[key]; ok {
		return v
	}
	// Try case-insensitive
	lowerKey := strings.ToLower(key)
	for k, v := range headers {
		if strings.ToLower(k) == lowerKey {
			return v
		}
	}
	return ""
}

// toString converts any value to string.
func toString(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	default:
		b, _ := json.Marshal(val)
		return string(b)
	}
}

// firstNonEmpty returns the first non-empty string from the given values.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// parseBoolInt parses a boolean parameter as 0/1 integer.
// Returns nil if empty, pointer to 1 if "1", pointer to 0 otherwise.
func parseBoolInt(s string) *int {
	if s == "" {
		return nil
	}
	if s == "1" {
		v := 1
		return &v
	}
	v := 0
	return &v
}

// padLeft pads a string with zeros on the left to reach the specified length.
func padLeft(s string, length int) string {
	for len(s) < length {
		s = "0" + s
	}
	return s
}

// parseAcceptLanguage extracts the primary language code from an Accept-Language header.
// Examples:
//   - "en-US,en;q=0.9,zh-CN;q=0.8" -> "en-US"
//   - "fr-FR;q=0.9,fr;q=0.8" -> "fr-FR"
//   - "zh-CN" -> "zh-CN"
//
// This matches PHP Matomo's behavior which only stores the first preferred language,
// not the entire Accept-Language header.
func parseAcceptLanguage(raw string) string {
	if raw == "" {
		return ""
	}

	// 1. Split by comma to get language preferences (only take first)
	// "en-US,en;q=0.9,zh-CN;q=0.8" -> "en-US"
	parts := strings.Split(raw, ",")
	if len(parts) == 0 {
		return ""
	}
	first := parts[0]

	// 2. Split by semicolon to remove q-factor weight
	// "en-US;q=0.8" -> "en-US"
	langParts := strings.Split(first, ";")
	lang := strings.TrimSpace(langParts[0])

	// 3. Truncate to fit database schema (VARCHAR(20))
	// Though typically language codes are 2-5 chars (e.g., "en", "en-US", "zh-CN")
	if len(lang) > 20 {
		lang = lang[:20]
	}

	return lang
}
