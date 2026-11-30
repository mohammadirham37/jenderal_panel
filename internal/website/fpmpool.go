package website

import (
	"bufio"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

// FPMPoolSettings are the per-site PHP-FPM process manager settings.
type FPMPoolSettings struct {
	PM                 string `json:"pm"`
	MaxChildren        int    `json:"max_children"`
	StartServers       int    `json:"start_servers"`
	MinSpareServers    int    `json:"min_spare_servers"`
	MaxSpareServers    int    `json:"max_spare_servers"`
	MaxRequests        int    `json:"max_requests"`
	ProcessIdleTimeout int    `json:"process_idle_timeout"`
}

// FPMPoolView is what the PHP Settings tab shows: the stored settings plus
// the server memory used to size them.
type FPMPoolView struct {
	FPMPoolSettings
	Defaults      FPMPoolSettings `json:"defaults"`
	PHPVersion    string          `json:"php_version"`
	MemoryTotalMB int             `json:"memory_total_mb"`
}

// Upper bounds keep a typo from asking FPM for thousands of workers.
const (
	maxFPMChildren       = 1000
	maxFPMRequests       = 100000
	maxFPMIdleTimeoutSec = 3600
)

var phpVersionPattern = regexp.MustCompile(`^\d+\.\d+$`)

// DefaultFPMPoolSettings are the values every pool used before the settings
// became editable.
func DefaultFPMPoolSettings() FPMPoolSettings {
	return FPMPoolSettings{PM: "dynamic", MaxChildren: 5, StartServers: 2, MinSpareServers: 1, MaxSpareServers: 3, ProcessIdleTimeout: 10}
}

// Validate applies the rules php-fpm enforces at startup, so a saved pool
// never stops the whole FPM service from loading.
func (p FPMPoolSettings) Validate() error {
	switch p.PM {
	case "dynamic", "ondemand", "static":
	default:
		return model.NewValidationError("pm must be dynamic, ondemand or static")
	}
	if p.MaxChildren < 1 || p.MaxChildren > maxFPMChildren {
		return model.NewValidationError(fmt.Sprintf("pm.max_children must be between 1 and %d", maxFPMChildren))
	}
	if p.MaxRequests < 0 || p.MaxRequests > maxFPMRequests {
		return model.NewValidationError(fmt.Sprintf("pm.max_requests must be between 0 and %d", maxFPMRequests))
	}
	switch p.PM {
	case "dynamic":
		if p.MinSpareServers < 1 {
			return model.NewValidationError("pm.min_spare_servers must be at least 1")
		}
		if p.MaxSpareServers < p.MinSpareServers {
			return model.NewValidationError("pm.max_spare_servers must not be less than pm.min_spare_servers")
		}
		if p.MaxSpareServers > p.MaxChildren {
			return model.NewValidationError("pm.max_spare_servers must not be greater than pm.max_children")
		}
		if p.StartServers < p.MinSpareServers || p.StartServers > p.MaxSpareServers {
			return model.NewValidationError("pm.start_servers must be between pm.min_spare_servers and pm.max_spare_servers")
		}
	case "ondemand":
		if p.ProcessIdleTimeout < 1 || p.ProcessIdleTimeout > maxFPMIdleTimeoutSec {
			return model.NewValidationError(fmt.Sprintf("pm.process_idle_timeout must be between 1 and %d seconds", maxFPMIdleTimeoutSec))
		}
	}
	return nil
}

// normalized keeps the fields the chosen pm ignores at their defaults, so
// switching pm back later starts from sane values.
func (p FPMPoolSettings) normalized() FPMPoolSettings {
	d := DefaultFPMPoolSettings()
	if p.PM != "dynamic" {
		p.StartServers, p.MinSpareServers, p.MaxSpareServers = d.StartServers, d.MinSpareServers, d.MaxSpareServers
		if p.MaxSpareServers > p.MaxChildren {
			p.StartServers, p.MinSpareServers, p.MaxSpareServers = 1, 1, p.MaxChildren
		}
	}
	if p.PM != "ondemand" {
		p.ProcessIdleTimeout = d.ProcessIdleTimeout
	}
	return p
}

// loadFPMPool returns the site's stored pool settings, or the defaults when
// none were saved.
func loadFPMPool(ctx context.Context, db *sql.DB, websiteID string) (FPMPoolSettings, error) {
	p := DefaultFPMPoolSettings()
	if db == nil {
		return p, nil
	}
	err := db.QueryRowContext(ctx,
		`SELECT pm, max_children, start_servers, min_spare_servers, max_spare_servers, max_requests, process_idle_timeout
		 FROM website_fpm_pools WHERE website_id = ?`, websiteID).
		Scan(&p.PM, &p.MaxChildren, &p.StartServers, &p.MinSpareServers, &p.MaxSpareServers, &p.MaxRequests, &p.ProcessIdleTimeout)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultFPMPoolSettings(), nil
	}
	if err != nil {
		return DefaultFPMPoolSettings(), fmt.Errorf("load PHP-FPM pool settings: %w", err)
	}
	return p, nil
}

func fpmPoolPath(w model.Website) string {
	return filepath.Join("/etc/php", w.PHPVersion, "fpm/pool.d", w.Domain+".conf")
}

func (s *Service) fpmSite(ctx context.Context, websiteID string) (model.Website, error) {
	w, err := s.Get(ctx, websiteID)
	if err != nil {
		return w, err
	}
	if !appTypeUsesPHP(w.AppType) || w.PHPVersion == "" {
		return w, model.NewValidationError("this website does not run PHP-FPM")
	}
	if !phpVersionPattern.MatchString(w.PHPVersion) {
		return w, model.NewValidationError("invalid PHP version " + w.PHPVersion)
	}
	return w, nil
}

// GetFPMPool returns the site's PHP-FPM process manager settings.
func (s *Service) GetFPMPool(ctx context.Context, websiteID string) (FPMPoolView, error) {
	w, err := s.fpmSite(ctx, websiteID)
	if err != nil {
		return FPMPoolView{}, err
	}
	p, err := loadFPMPool(ctx, s.db, websiteID)
	if err != nil {
		return FPMPoolView{}, err
	}
	return FPMPoolView{FPMPoolSettings: p, Defaults: DefaultFPMPoolSettings(), PHPVersion: w.PHPVersion, MemoryTotalMB: memoryTotalMB()}, nil
}

// SaveFPMPool validates the settings, rewrites the site's pool, checks the
// whole FPM configuration with php-fpm -t and reloads FPM. A pool that
// fails the check is rolled back to the previous file so FPM keeps running.
func (s *Service) SaveFPMPool(ctx context.Context, websiteID string, p FPMPoolSettings) (FPMPoolSettings, error) {
	if err := p.Validate(); err != nil {
		return p, err
	}
	p = p.normalized()

	unlock := s.mutations.Lock(websiteID)
	defer unlock()

	w, err := s.fpmSite(ctx, websiteID)
	if err != nil {
		return p, err
	}
	poolPath := fpmPoolPath(w)
	previous, err := s.exec.RunSudo(ctx, "cat", poolPath)
	if err != nil {
		return p, fmt.Errorf("read pool config: %w", err)
	}
	hadPrevious := previous != nil && previous.ExitCode == 0

	if err := s.installFPMPool(ctx, w, p); err != nil {
		return p, err
	}
	if testErr := s.runSudoOK(ctx, "php-fpm"+w.PHPVersion, "-t"); testErr != nil {
		if hadPrevious {
			if err := s.installPoolFile(ctx, poolPath, previous.Stdout); err != nil {
				return p, fmt.Errorf("php-fpm rejected the pool (%v) and restoring the previous pool failed: %w", testErr, err)
			}
		}
		return p, model.NewValidationError("php-fpm rejected the pool configuration: " + testErr.Error())
	}

	if _, err := s.db.ExecContext(ctx,
		`INSERT INTO website_fpm_pools (website_id, pm, max_children, start_servers, min_spare_servers, max_spare_servers, max_requests, process_idle_timeout, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(website_id) DO UPDATE SET pm = excluded.pm, max_children = excluded.max_children,
		   start_servers = excluded.start_servers, min_spare_servers = excluded.min_spare_servers,
		   max_spare_servers = excluded.max_spare_servers, max_requests = excluded.max_requests,
		   process_idle_timeout = excluded.process_idle_timeout, updated_at = excluded.updated_at`,
		websiteID, p.PM, p.MaxChildren, p.StartServers, p.MinSpareServers, p.MaxSpareServers, p.MaxRequests, p.ProcessIdleTimeout,
		time.Now().UTC().Format(time.RFC3339)); err != nil {
		return p, fmt.Errorf("save PHP-FPM pool settings: %w", err)
	}

	if err := s.runSudoOK(ctx, "systemctl", "reload", "php"+w.PHPVersion+"-fpm"); err != nil {
		return p, fmt.Errorf("reload PHP %s-FPM: %w", w.PHPVersion, err)
	}
	return p, nil
}

// installFPMPool renders the site's pool with the given settings and
// installs it for the site's current PHP version.
func (s *Service) installFPMPool(ctx context.Context, w model.Website, p FPMPoolSettings) error {
	homeDir := "/home/" + w.WebUser
	content, err := RenderPool(PoolData{
		Domain:     w.Domain,
		WebUser:    w.WebUser,
		PHPVersion: w.PHPVersion,
		HomeDir:    homeDir,
		LogDir:     homeDir + "/logs",
		Pool:       p,
	})
	if err != nil {
		return fmt.Errorf("render pool: %w", err)
	}
	return s.installPoolFile(ctx, fpmPoolPath(w), content)
}

// installPoolFile copies content into place through a panel-owned temp
// file; /etc/php is root-owned, so no user can redirect the write.
func (s *Service) installPoolFile(ctx context.Context, poolPath, content string) error {
	tmpFile, err := os.CreateTemp("", "jenderal_pool_*.tmp")
	if err != nil {
		return fmt.Errorf("create temp pool config: %w", err)
	}
	tmpPath := tmpFile.Name()
	defer os.Remove(tmpPath)
	if _, err := tmpFile.WriteString(content); err != nil {
		tmpFile.Close()
		return fmt.Errorf("write temp pool config: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp pool config: %w", err)
	}
	if err := s.runSudoOK(ctx, "cp", tmpPath, poolPath); err != nil {
		return fmt.Errorf("write pool config: %w", err)
	}
	return nil
}

// memoryTotalMB reads MemTotal from /proc/meminfo; 0 when unavailable.
func memoryTotalMB() int {
	f, err := os.Open("/proc/meminfo")
	if err != nil {
		return 0
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) >= 2 && fields[0] == "MemTotal:" {
			kb, err := strconv.Atoi(fields[1])
			if err != nil {
				return 0
			}
			return kb / 1024
		}
	}
	return 0 // includes sc.Err(): a read error means unknown memory
}
