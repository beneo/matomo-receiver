package domain

import "time"

// Visit represents a visit session state.
type Visit struct {
	// Core identifiers
	IDVisit   int64
	SiteID    int64
	VisitorID string
	UserID    string

	// Timestamps
	FirstActionTime time.Time
	LastActionTime  time.Time
	VisitDate       time.Time

	// Counters
	TotalActions     int
	TotalEvents      int
	TotalTime        int // seconds
	PageviewPosition int

	// Entry/Exit actions (for reports)
	EntryActionURL  *int64
	EntryActionName *int64
	ExitActionURL   *int64
	ExitActionName  *int64

	// Previous action refs (for time_spent_ref_action calculation)
	LastActionURLRef  *int64
	LastActionNameRef *int64

	// Referer info (captured on first action)
	RefererType    int
	RefererName    string
	RefererURL     string
	RefererKeyword string

	// Campaign (captured on first action)
	UTMSource   string
	UTMMedium   string
	UTMCampaign string
	UTMContent  string
	UTMTerm     string

	// Device info (captured on first action)
	Resolution  string
	ClientIP    string
	BrowserLang string
	UserAgent   string
	ConfigID    string // browser fingerprint

	// Visitor recognition
	VisitorReturning   int // 0=new, 1=returning
	VisitorCountVisits int

	// Conversion tracking
	GoalConverted bool
}

// IsNew returns true if this is a new visit (no actions yet).
func (v *Visit) IsNew() bool {
	return v.TotalActions == 0
}

// Duration returns the visit duration in seconds.
func (v *Visit) Duration() int {
	if v.FirstActionTime.IsZero() || v.LastActionTime.IsZero() {
		return 0
	}
	return int(v.LastActionTime.Sub(v.FirstActionTime).Seconds())
}

// IsTimedOut returns true if the visit has timed out based on the given timeout duration.
func (v *Visit) IsTimedOut(currentTime time.Time, timeout time.Duration) bool {
	if v.LastActionTime.IsZero() {
		return false
	}
	return currentTime.Sub(v.LastActionTime) > timeout
}

// ShouldIncrementAction returns true if this action should be counted.
// Ping requests (heartbeat) should not increment the action counter.
func (v *Visit) ShouldIncrementAction(isPing bool) bool {
	return !isPing
}

// RecordAction updates visit state for a new action.
func (v *Visit) RecordAction(actionTime time.Time, actionURLID, actionNameID *int64, isPing bool, isEvent bool) {
	// Calculate time spent on previous action
	if !v.LastActionTime.IsZero() && !isPing {
		timeSpent := int(actionTime.Sub(v.LastActionTime).Seconds())
		// Cap at 30 minutes (Matomo default)
		if timeSpent > 1800 {
			timeSpent = 1800
		}
		if timeSpent > 0 {
			v.TotalTime += timeSpent
		}
	}

	// Update last action refs (for next action's time_spent_ref_action)
	v.LastActionURLRef = actionURLID
	v.LastActionNameRef = actionNameID

	// Update exit action (always points to most recent)
	v.ExitActionURL = actionURLID
	v.ExitActionName = actionNameID

	// Set entry action on first action
	if v.TotalActions == 0 && !isPing {
		v.EntryActionURL = actionURLID
		v.EntryActionName = actionNameID
	}

	// Increment counters (skip for ping)
	if !isPing {
		v.TotalActions++
		v.PageviewPosition++

		if isEvent {
			v.TotalEvents++
		}
	}

	// Update timestamps
	if v.FirstActionTime.IsZero() {
		v.FirstActionTime = actionTime
		v.VisitDate = time.Date(
			actionTime.Year(), actionTime.Month(), actionTime.Day(),
			0, 0, 0, 0, actionTime.Location(),
		)
	}
	v.LastActionTime = actionTime
}

// SetInitialFields captures first-action-only fields.
func (v *Visit) SetInitialFields(
	refererType int, refererName, refererURL, refererKeyword string,
	utmSource, utmMedium, utmCampaign, utmContent, utmTerm string,
	resolution, clientIP, browserLang, userAgent, configID string,
) {
	// Only set on first action
	if v.TotalActions > 1 {
		return
	}

	v.RefererType = refererType
	v.RefererName = refererName
	v.RefererURL = refererURL
	v.RefererKeyword = refererKeyword

	v.UTMSource = utmSource
	v.UTMMedium = utmMedium
	v.UTMCampaign = utmCampaign
	v.UTMContent = utmContent
	v.UTMTerm = utmTerm

	v.Resolution = resolution
	v.ClientIP = clientIP
	v.BrowserLang = browserLang
	v.UserAgent = userAgent
	v.ConfigID = configID
}
