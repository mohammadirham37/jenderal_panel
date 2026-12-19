package update

import (
	"bufio"
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// AptLastUpgrade describes the most recent apt run that upgraded packages,
// read from apt's own history log so upgrades started from a terminal or by
// unattended-upgrades count too.
type AptLastUpgrade struct {
	Found     bool     `json:"found"`
	StartedAt string   `json:"started_at,omitempty"`
	EndedAt   string   `json:"ended_at,omitempty"`
	Source    string   `json:"source,omitempty"` // panel, unattended, manual
	Command   string   `json:"command,omitempty"`
	Count     int      `json:"count"`
	Packages  []string `json:"packages,omitempty"`
}

// aptHistoryLogs are read newest first; the rotated copy covers a log that
// rotated since the last upgrade.
var aptHistoryLogs = []struct {
	path string
	gz   bool
}{
	{"/var/log/apt/history.log", false},
	{"/var/log/apt/history.log.1.gz", true},
}

// maxListedPackages bounds the package list the UI receives.
const maxListedPackages = 200

// AptLastUpgrade returns the most recent upgrade in apt's history log.
func (s *Service) AptLastUpgrade(ctx context.Context) (AptLastUpgrade, error) {
	if s.exec == nil {
		return AptLastUpgrade{}, nil
	}
	for _, log := range aptHistoryLogs {
		cmd := "cat"
		if log.gz {
			cmd = "zcat"
		}
		res, err := s.exec.RunSudo(ctx, cmd, log.path)
		if err != nil {
			return AptLastUpgrade{}, fmt.Errorf("read apt history: %w", err)
		}
		if res == nil || res.ExitCode != 0 {
			continue // missing log (fresh server or not rotated yet)
		}
		if last, ok := parseLastAptUpgrade(res.Stdout, time.Local); ok {
			return last, nil
		}
	}
	return AptLastUpgrade{}, nil
}

// parseLastAptUpgrade returns the last history entry with an Upgrade: line.
// Entries are blank-line separated "Key: value" blocks; dates are server
// local time ("2026-12-18  10:01:02").
func parseLastAptUpgrade(history string, loc *time.Location) (AptLastUpgrade, bool) {
	var last AptLastUpgrade
	found := false
	entry := map[string]string{}
	flush := func() {
		if upgrades := entry["Upgrade"]; upgrades != "" {
			last = aptEntry(entry, upgrades, loc)
			found = true
		}
		entry = map[string]string{}
	}
	scanner := bufio.NewScanner(strings.NewReader(history))
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			flush()
			continue
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "Start-Date" && len(entry) > 0 {
			flush() // a block without its trailing blank line
		}
		entry[key] = strings.TrimSpace(value)
	}
	flush()
	return last, found
}

func aptEntry(entry map[string]string, upgrades string, loc *time.Location) AptLastUpgrade {
	packages := aptPackageNames(upgrades)
	out := AptLastUpgrade{
		Found:     true,
		StartedAt: aptHistoryTime(entry["Start-Date"], loc),
		EndedAt:   aptHistoryTime(entry["End-Date"], loc),
		Command:   entry["Commandline"],
		Source:    aptSource(entry),
		Count:     len(packages),
	}
	sort.Strings(packages)
	if len(packages) > maxListedPackages {
		packages = packages[:maxListedPackages]
	}
	out.Packages = packages
	return out
}

// aptPackageNames turns "libc6:amd64 (2.39-0, 2.39-1), curl:amd64 (8.5, 8.6)"
// into ["libc6", "curl"]. Commas also separate the versions inside the
// parentheses, so split on the "), " between entries instead.
func aptPackageNames(upgrades string) []string {
	var names []string
	for part := range strings.SplitSeq(upgrades, "), ") {
		name, _, _ := strings.Cut(strings.TrimSpace(part), " ")
		name, _, _ = strings.Cut(name, ":")
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

func aptSource(entry map[string]string) string {
	cmd := entry["Commandline"]
	switch {
	case strings.Contains(cmd, "Dpkg::Options::=--force-confold") && strings.Contains(cmd, "--with-new-pkgs"):
		return "panel"
	case strings.Contains(cmd, "unattended-upgr") || (cmd == "" && entry["Requested-By"] == ""):
		return "unattended"
	default:
		return "manual"
	}
}

func aptHistoryTime(value string, loc *time.Location) string {
	value = strings.Join(strings.Fields(value), " ")
	if value == "" {
		return ""
	}
	t, err := time.ParseInLocation("2006-01-02 15:04:05", value, loc)
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
