package assets

import _ "embed"

// MatomoJS holds the matomo.js script content to avoid CDN dependency.
//
//go:embed ../.tmp/matomo/matomo.js
var MatomoJS []byte
