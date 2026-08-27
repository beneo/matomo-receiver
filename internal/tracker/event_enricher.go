package tracker

import (
	"context"

	"github.com/cloudwego/hertz/pkg/common/hlog"

	"github.com/beneo/matomo-receiver/internal/model"
)

// EventEnricher performs device, GeoIP, and referrer enrichment in the single
// asynchronous Batcher worker.
type EventEnricher struct {
	deviceDetector DeviceDetectorInterface
	geoIPLookup    GeoIPLookup
	referrerParser ReferrerParser
}

// NewEventEnricher creates an asynchronous event enricher.
func NewEventEnricher(
	deviceDetector DeviceDetectorInterface,
	geoIPLookup GeoIPLookup,
	referrerParser ReferrerParser,
) *EventEnricher {
	return &EventEnricher{
		deviceDetector: deviceDetector,
		geoIPLookup:    geoIPLookup,
		referrerParser: referrerParser,
	}
}

// Enrich mutates only Worker-owned dequeued events.
func (e *EventEnricher) Enrich(_ context.Context, events []model.Event) {
	for i := range events {
		e.enrichEvent(&events[i])
	}
}

func (e *EventEnricher) enrichEvent(event *model.Event) {
	if event.UserAgent != "" {
		result := e.deviceDetector.Parse(event.UserAgent)
		if result != nil {
			event.ConfigBrowserName = result.BrowserShortName
			event.ConfigBrowserVersion = result.BrowserVersion
			event.ConfigOS = result.OSShortName
			event.ConfigOSVersion = result.OSVersion
			event.ConfigDeviceType = result.DeviceType
			event.ConfigDeviceBrand = result.Brand
			event.ConfigBrowserEngine = result.BrowserEngine
			event.ConfigClientType = result.ClientTypeInt
			if result.Model != "" {
				event.ConfigDeviceModel = result.Model
			} else if result.DeviceName != "" && result.DeviceName != "unknown" {
				event.ConfigDeviceModel = "generic " + result.DeviceName
			}
		}
	}

	if event.ClientIP != "" {
		result, err := e.geoIPLookup.Lookup(event.ClientIP)
		if err == nil && result != nil {
			event.LocationCountry = result.CountryCode
			event.LocationRegion = result.RegionCode
			event.LocationCity = result.CityName
			event.LocationLatitude = result.Latitude
			event.LocationLongitude = result.Longitude
		} else if err != nil {
			hlog.Debugf("geoip lookup failed: %v", err)
		}
	}

	referrerURL := event.RefererURL
	if referrerURL == "" {
		referrerURL = event.Referer
	}
	result := e.referrerParser.Parse(referrerURL, event.URL, event.UTMSource)
	if result != nil {
		event.RefererType = result.Type
		if event.RefererName == "" && result.Name != "" {
			event.RefererName = result.Name
		}
		if event.RefererKeyword == "" && result.Keyword != "" {
			event.RefererKeyword = result.Keyword
		}
	}
}
