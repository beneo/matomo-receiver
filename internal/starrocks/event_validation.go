package starrocks

import (
	"fmt"
	"math"
	"strings"

	"github.com/beneo/matomo-receiver/internal/model"
)

const actionNameMaxBytes = 4096

func validateEventAgainstSupportedSchema(event model.Event) error {
	if event.SiteID <= 0 {
		return fmt.Errorf("idsite must be positive")
	}
	if VisitorIDToHex(event.VisitorID) == "" {
		return fmt.Errorf("idvisitor must be 16 hexadecimal characters")
	}
	if event.EventTime.IsZero() {
		return fmt.Errorf("server_time must be set")
	}
	switch event.EventType {
	case "pageview", "event", "outlink", "download", "search":
	default:
		return fmt.Errorf("unsupported event type %q", event.EventType)
	}

	for field, value := range map[string]string{
		"action_name":         event.ActionName,
		"event_category":      event.EventCategory,
		"event_action":        event.EventAction,
		"event_name":          event.EventName,
		"search_keyword":      event.SearchKeyword,
		"product_sku":         event.ProductSKU,
		"product_name":        event.ProductName,
		"content_name":        event.ContentName,
		"content_piece":       event.ContentPiece,
		"content_target":      event.ContentTarget,
		"content_interaction": event.ContentInteraction,
	} {
		if err := validateMaxBytes(field, value, actionNameMaxBytes); err != nil {
			return err
		}
	}
	for field, value := range map[string]string{
		"url":          event.URL,
		"outlink_url":  event.LinkURL,
		"download_url": event.DownloadURL,
	} {
		if err := validateMaxBytes(field, actionStoredName(value), actionNameMaxBytes); err != nil {
			return err
		}
	}
	if event.ProductCategory != "" {
		for _, category := range strings.Split(event.ProductCategory, ",") {
			if err := validateMaxBytes("product_category", strings.TrimSpace(category), actionNameMaxBytes); err != nil {
				return err
			}
		}
	}

	for field, constraint := range map[string]struct {
		value string
		max   int
	}{
		"user_id":                {event.UserID, 200},
		"referer_url":            {event.Referer, 1500},
		"referer_name":           {event.RefererName, 255},
		"referer_keyword":        {event.RefererKeyword, 255},
		"search_cat":             {event.SearchCategory, 200},
		"idorder":                {event.EcommerceID, 100},
		"config_resolution":      {event.ScreenRes, 18},
		"config_browser_engine":  {event.ConfigBrowserEngine, 10},
		"config_browser_name":    {event.ConfigBrowserName, 40},
		"config_browser_version": {event.ConfigBrowserVersion, 20},
		"config_device_brand":    {event.ConfigDeviceBrand, 100},
		"config_device_model":    {event.ConfigDeviceModel, 100},
		"config_os":              {event.ConfigOS, 3},
		"config_os_version":      {event.ConfigOSVersion, 100},
		"visitor_localtime":      {event.VisitorLocaltime, 8},
		"location_city":          {event.LocationCity, 255},
		"location_country":       {event.LocationCountry, 3},
		"location_region":        {event.LocationRegion, 3},
	} {
		if err := validateMaxBytes(field, constraint.value, constraint.max); err != nil {
			return err
		}
	}
	for index, value := range event.CustomDimensions {
		if index < 1 || index > 5 {
			return fmt.Errorf("custom dimension index %d is outside supported range 1..5", index)
		}
		if err := validateMaxBytes(fmt.Sprintf("custom_dimension_%d", index), value, 255); err != nil {
			return err
		}
	}
	items, err := parseEcommerceItems(event.EcommerceItems)
	if err != nil {
		return err
	}
	for index, item := range items {
		for field, value := range map[string]string{
			"sku":  item.SKU,
			"name": item.Name,
		} {
			if err := validateMaxBytes(fmt.Sprintf("ec_items[%d].%s", index, field), value, actionNameMaxBytes); err != nil {
				return err
			}
		}
		for categoryIndex, category := range item.Categories {
			if err := validateMaxBytes(
				fmt.Sprintf("ec_items[%d].category[%d]", index, categoryIndex),
				category,
				actionNameMaxBytes,
			); err != nil {
				return err
			}
		}
		if math.IsNaN(item.Price) || math.IsInf(item.Price, 0) {
			return fmt.Errorf("ec_items[%d].price must be finite", index)
		}
		const (
			starRocksIntMin = -1 << 31
			starRocksIntMax = 1<<31 - 1
		)
		if item.Quantity < starRocksIntMin || item.Quantity > starRocksIntMax {
			return fmt.Errorf("ec_items[%d].quantity is outside StarRocks INT range", index)
		}
	}

	for field, value := range map[string]*float64{
		"event_value":        event.EventValue,
		"product_price":      event.ProductPrice,
		"ecommerce_subtotal": event.EcommerceSubtotal,
		"ecommerce_tax":      event.EcommerceTax,
		"ecommerce_shipping": event.EcommerceShipping,
		"ecommerce_discount": event.EcommerceDiscount,
		"revenue":            event.Revenue,
	} {
		if value != nil && (math.IsNaN(*value) || math.IsInf(*value, 0)) {
			return fmt.Errorf("%s must be finite", field)
		}
	}
	if event.Revenue != nil {
		if err := validateStarRocksFloat("revenue", *event.Revenue); err != nil {
			return err
		}
	} else if event.EcommerceSubtotal != nil {
		total := *event.EcommerceSubtotal
		if event.EcommerceTax != nil {
			total += *event.EcommerceTax
		}
		if event.EcommerceShipping != nil {
			total += *event.EcommerceShipping
		}
		if event.EcommerceDiscount != nil {
			total -= *event.EcommerceDiscount
		}
		if err := validateStarRocksFloat("derived ecommerce revenue", total); err != nil {
			return err
		}
	}
	if math.IsNaN(event.LocationLatitude) || math.IsInf(event.LocationLatitude, 0) ||
		event.LocationLatitude < -90 || event.LocationLatitude > 90 {
		return fmt.Errorf("location_latitude is outside [-90,90]")
	}
	if math.IsNaN(event.LocationLongitude) || math.IsInf(event.LocationLongitude, 0) ||
		event.LocationLongitude < -180 || event.LocationLongitude > 180 {
		return fmt.Errorf("location_longitude is outside [-180,180]")
	}
	return nil
}

func validateStarRocksFloat(field string, value float64) error {
	if math.IsNaN(value) || math.IsInf(value, 0) || math.Abs(value) > float64(math.MaxFloat32) {
		return fmt.Errorf("%s is outside StarRocks FLOAT range", field)
	}
	return nil
}

func validateMaxBytes(field, value string, maxBytes int) error {
	if len(value) > maxBytes {
		return fmt.Errorf("%s exceeds VARCHAR(%d): %d bytes", field, maxBytes, len(value))
	}
	return nil
}

func actionStoredName(value string) string {
	lower := strings.ToLower(value)
	for _, prefix := range []string{"http://www.", "https://www.", "http://", "https://"} {
		if strings.HasPrefix(lower, prefix) {
			return value[len(prefix):]
		}
	}
	return value
}
