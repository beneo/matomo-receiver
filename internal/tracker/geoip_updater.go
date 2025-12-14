package tracker

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/beneo/matomo-receiver/internal/obs"
	"github.com/cloudwego/hertz/pkg/common/hlog"
)

// GeoIPUpdaterConfig holds configuration for GeoIP auto-update
type GeoIPUpdaterConfig struct {
	// EnableAutoReload enables daily reload of the database
	EnableAutoReload bool
	// ReloadHour is the hour of day to reload (0-23, default 3 for 3 AM)
	ReloadHour int

	// EnableAutoUpdate enables monthly download from MaxMind
	EnableAutoUpdate bool
	// LicenseKey is the MaxMind license key (required for auto-update)
	LicenseKey string
	// UpdateDay is the day of month to update (1-28, default 1)
	UpdateDay int
	// UpdateHour is the hour of day to update (0-23, default 2 for 2 AM)
	UpdateHour int

	// DBPath is the path to the GeoIP database file
	DBPath string
}

// GeoIPUpdater handles automatic GeoIP database reload and download
type GeoIPUpdater struct {
	cfg    GeoIPUpdaterConfig
	geoIP  ReloadableGeoIPLookup
	stopCh chan struct{}
}

// NewGeoIPUpdater creates a new GeoIP updater
func NewGeoIPUpdater(cfg GeoIPUpdaterConfig, geoIP ReloadableGeoIPLookup) *GeoIPUpdater {
	return &GeoIPUpdater{
		cfg:    cfg,
		geoIP:  geoIP,
		stopCh: make(chan struct{}),
	}
}

// Start begins the auto-reload and auto-update goroutines
func (u *GeoIPUpdater) Start() {
	if u.cfg.EnableAutoReload {
		go u.runDailyReload()
		hlog.Infof("GeoIP auto-reload enabled (daily at %02d:00)", u.cfg.ReloadHour)
	}

	if u.cfg.EnableAutoUpdate && u.cfg.LicenseKey != "" {
		go u.runMonthlyUpdate()
		hlog.Infof("GeoIP auto-update enabled (monthly on day %d at %02d:00)", u.cfg.UpdateDay, u.cfg.UpdateHour)
	}

	// Start database age reporter
	go u.reportDatabaseAge()
}

// Stop stops all update goroutines
func (u *GeoIPUpdater) Stop() {
	close(u.stopCh)
}

// runDailyReload reloads the database every day at the configured hour
func (u *GeoIPUpdater) runDailyReload() {
	for {
		// Calculate time until next reload
		now := time.Now()
		next := time.Date(now.Year(), now.Month(), now.Day(), u.cfg.ReloadHour, 0, 0, 0, now.Location())
		if next.Before(now) {
			next = next.Add(24 * time.Hour)
		}
		sleepDuration := next.Sub(now)

		hlog.Debugf("GeoIP daily reload scheduled in %v", sleepDuration)

		select {
		case <-time.After(sleepDuration):
			u.doReload()
		case <-u.stopCh:
			return
		}
	}
}

// doReload performs the actual database reload
func (u *GeoIPUpdater) doReload() {
	hlog.Info("GeoIP daily reload starting...")
	if err := u.geoIP.Reload(u.cfg.DBPath); err != nil {
		hlog.Warnf("GeoIP daily reload failed: %v", err)
	} else {
		hlog.Info("GeoIP daily reload completed successfully")
	}
}

// runMonthlyUpdate downloads new database every month at the configured day and hour
func (u *GeoIPUpdater) runMonthlyUpdate() {
	for {
		// Calculate time until next update
		now := time.Now()
		next := time.Date(now.Year(), now.Month(), u.cfg.UpdateDay, u.cfg.UpdateHour, 0, 0, 0, now.Location())
		if next.Before(now) {
			// Move to next month
			next = next.AddDate(0, 1, 0)
		}
		sleepDuration := next.Sub(now)

		hlog.Debugf("GeoIP monthly update scheduled in %v", sleepDuration)

		select {
		case <-time.After(sleepDuration):
			u.doUpdate()
		case <-u.stopCh:
			return
		}
	}
}

// doUpdate downloads and installs the new database
func (u *GeoIPUpdater) doUpdate() {
	hlog.Info("GeoIP monthly update starting...")

	// Download from MaxMind
	url := fmt.Sprintf(
		"https://download.maxmind.com/app/geoip_download?edition_id=GeoLite2-City&license_key=%s&suffix=tar.gz",
		u.cfg.LicenseKey,
	)

	resp, err := http.Get(url)
	if err != nil {
		hlog.Warnf("GeoIP download failed (ignored): %v", err)
		obs.ObserveGeoIPUpdate(false)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		hlog.Warnf("GeoIP download failed with status %d (ignored)", resp.StatusCode)
		obs.ObserveGeoIPUpdate(false)
		return
	}

	// Extract and replace database
	if err := u.extractAndReplace(resp.Body); err != nil {
		hlog.Warnf("GeoIP extract failed (ignored): %v", err)
		obs.ObserveGeoIPUpdate(false)
		return
	}

	// Reload the database
	if err := u.geoIP.Reload(u.cfg.DBPath); err != nil {
		hlog.Warnf("GeoIP reload after update failed (ignored): %v", err)
		obs.ObserveGeoIPUpdate(false)
		return
	}

	obs.ObserveGeoIPUpdate(true)
	obs.SetGeoIPLastUpdateTime()
	hlog.Info("GeoIP monthly update completed successfully")
}

// extractAndReplace extracts the .mmdb file from tar.gz and replaces the existing database
func (u *GeoIPUpdater) extractAndReplace(r io.Reader) error {
	// Create gzip reader
	gzr, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("failed to create gzip reader: %w", err)
	}
	defer gzr.Close()

	// Create tar reader
	tr := tar.NewReader(gzr)

	// Find the .mmdb file in the archive
	var mmdbData []byte
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("failed to read tar: %w", err)
		}

		// Look for .mmdb file (e.g., GeoLite2-City_20231215/GeoLite2-City.mmdb)
		if strings.HasSuffix(header.Name, ".mmdb") {
			mmdbData, err = io.ReadAll(tr)
			if err != nil {
				return fmt.Errorf("failed to read mmdb file: %w", err)
			}
			break
		}
	}

	if mmdbData == nil {
		return fmt.Errorf("no .mmdb file found in archive")
	}

	// Write to temp file first, then rename (atomic)
	dir := filepath.Dir(u.cfg.DBPath)
	tmpFile, err := os.CreateTemp(dir, "geoip_*.mmdb.tmp")
	if err != nil {
		return fmt.Errorf("failed to create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()

	if _, err := tmpFile.Write(mmdbData); err != nil {
		tmpFile.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("failed to write temp file: %w", err)
	}
	tmpFile.Close()

	// Atomic rename
	if err := os.Rename(tmpPath, u.cfg.DBPath); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("failed to rename temp file: %w", err)
	}

	hlog.Infof("GeoIP database updated: %s (%d bytes)", u.cfg.DBPath, len(mmdbData))
	return nil
}

// reportDatabaseAge periodically reports the database file age
func (u *GeoIPUpdater) reportDatabaseAge() {
	ticker := time.NewTicker(1 * time.Hour)
	defer ticker.Stop()

	// Report immediately on start
	u.updateDatabaseAge()

	for {
		select {
		case <-ticker.C:
			u.updateDatabaseAge()
		case <-u.stopCh:
			return
		}
	}
}

// updateDatabaseAge calculates and reports the database file age
func (u *GeoIPUpdater) updateDatabaseAge() {
	info, err := os.Stat(u.cfg.DBPath)
	if err != nil {
		return
	}
	age := time.Since(info.ModTime()).Seconds()
	obs.SetGeoIPDatabaseAge(age)
}

// ForceReload triggers an immediate reload of the database
func (u *GeoIPUpdater) ForceReload() error {
	return u.geoIP.Reload(u.cfg.DBPath)
}

// ForceUpdate triggers an immediate download and update of the database
func (u *GeoIPUpdater) ForceUpdate() {
	if u.cfg.LicenseKey == "" {
		hlog.Warn("Cannot force update: no license key configured")
		return
	}
	u.doUpdate()
}
