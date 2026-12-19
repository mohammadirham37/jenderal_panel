package update

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mohammadirham37/jenderal_panel/internal/dbmanager"
	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
	"github.com/mohammadirham37/jenderal_panel/internal/noderuntime"
	"github.com/mohammadirham37/jenderal_panel/internal/php"
	"github.com/mohammadirham37/jenderal_panel/internal/taskrunner"
)

const (
	githubAPIURL = "https://api.github.com/repos/mohammadirham37/jenderal_panel/commits/main"
	// githubCommitsAPIURL is the list endpoint; it returns an array of
	// commits and accepts per_page, unlike githubAPIURL which is the
	// single-commit endpoint.
	githubCommitsAPIURL = "https://api.github.com/repos/mohammadirham37/jenderal_panel/commits"
	repoURL             = "https://github.com/mohammadirham37/jenderal_panel.git"
	sourceDir           = "/opt/jenderal/source"
	httpTimeout         = 30 * time.Second

	// restartScriptSuffix marks an installed binary whose self-update has
	// scheduled a verified service restart that has not completed yet.
	restartScriptSuffix = ".restart-update.sh"
)

type Service struct {
	exec       executor.CommandExecutor
	currentVer string
	tasks      *taskrunner.Runner
	httpClient *http.Client
	updateMu   sync.Mutex
	updateTask string
	aptMu      sync.Mutex
	aptRunning bool
	// runSudoStream indirection exists for tests; production streams stdout
	// and stderr through exec.RunSudoStreamSplit into the same writer.
	runSudoStream func(ctx context.Context, w io.Writer, name string, args ...string) (int, error)
}

func NewService(exec executor.CommandExecutor, version string, tasks *taskrunner.Runner) *Service {
	s := &Service{
		exec:       exec,
		currentVer: version,
		tasks:      tasks,
		httpClient: &http.Client{Timeout: httpTimeout},
	}
	if exec != nil {
		// apt prints its errors ("E: ...", "W: ...") on stderr; without it a
		// failed apt-get update only shows its exit code.
		s.runSudoStream = func(ctx context.Context, w io.Writer, name string, args ...string) (int, error) {
			return exec.RunSudoStreamSplit(ctx, w, w, name, args...)
		}
	}
	return s
}

// Current reports the revision served by this running process without making
// an external request. It is used to detect readiness after self-update.
func (s *Service) Current() model.UpdateInfo {
	return model.UpdateInfo{CurrentVersion: displayVersion(s.currentVer)}
}

// Check returns current version and latest commit from GitHub.
func (s *Service) Check(ctx context.Context) (model.UpdateInfo, error) {
	info := s.Current()

	// Get latest commit hash from main branch
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, githubAPIURL, nil)
	if err != nil {
		return info, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "jenderal-panel/"+s.currentVer)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return info, fmt.Errorf("check update: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return info, fmt.Errorf("GitHub API returned %d: %s", resp.StatusCode, string(body))
	}

	var commit struct {
		SHA     string `json:"sha"`
		HTMLURL string `json:"html_url"`
		Commit  struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&commit); err != nil {
		return info, err
	}

	latestRevision := strings.TrimSpace(commit.SHA)
	if len(latestRevision) < 8 {
		return info, fmt.Errorf("GitHub API returned an invalid commit SHA")
	}
	info.LatestVersion = displayVersion(latestRevision)
	info.ReleaseURL = commit.HTMLURL
	info.UpdateAvail = !strings.EqualFold(strings.TrimSpace(s.currentVer), latestRevision)

	return info, nil
}

// Changelog returns the most recent commits on main from GitHub so the panel
// can show what each update contains. Message is the commit subject line and
// Body carries the explanatory text after it.
func (s *Service) Changelog(ctx context.Context, limit int) ([]model.CommitInfo, error) {
	if limit <= 0 || limit > 50 {
		limit = 15
	}
	url := fmt.Sprintf("%s?sha=main&per_page=%d", githubCommitsAPIURL, limit)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "jenderal-panel/"+s.currentVer)

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch changelog: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("GitHub API returned %d: %s", resp.StatusCode, string(body))
	}

	var commits []struct {
		SHA     string `json:"sha"`
		HTMLURL string `json:"html_url"`
		Commit  struct {
			Message string `json:"message"`
			Author  struct {
				Name string `json:"name"`
				Date string `json:"date"`
			} `json:"author"`
		} `json:"commit"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&commits); err != nil {
		return nil, err
	}

	out := make([]model.CommitInfo, 0, len(commits))
	for _, c := range commits {
		subject := c.Commit.Message
		body := ""
		if idx := strings.IndexByte(subject, '\n'); idx >= 0 {
			body = strings.TrimSpace(subject[idx+1:])
			subject = subject[:idx]
		}
		out = append(out, model.CommitInfo{
			SHA:     displayVersion(c.SHA),
			Message: strings.TrimSpace(subject),
			Body:    body,
			Author:  c.Commit.Author.Name,
			Date:    c.Commit.Author.Date,
			URL:     c.HTMLURL,
		})
	}
	return out, nil
}

func displayVersion(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 8 && isHexRevision(value) {
		return value[:8]
	}
	return value
}

func isHexRevision(value string) bool {
	for _, char := range value {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') && (char < 'A' || char > 'F') {
			return false
		}
	}
	return value != ""
}

// Update pulls latest source, rebuilds, and replaces binary.
// Returns task ID for progress tracking.
func (s *Service) Update(ctx context.Context) (string, error) {
	execPath, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("get executable path: %w", err)
	}

	s.updateMu.Lock()
	defer s.updateMu.Unlock()
	if s.updateTask != "" {
		if task, ok := s.tasks.Get(s.updateTask); ok && task.Status == "running" {
			return "", model.NewValidationError("a panel update is already running")
		}
		s.updateTask = ""
	}
	if _, err := os.Stat(execPath + restartScriptSuffix); err == nil {
		return "", model.NewValidationError("a panel update restart is still in progress")
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("check update restart state: %w", err)
	}

	taskID := s.tasks.Run("Update Jenderal Panel", "bash", "-c", UpdateScript(execPath))
	s.updateTask = taskID

	return taskID, nil
}

// RestartPending reports whether a prior self-update has scheduled a verified
// service restart for the given binary path that has not completed yet.
func RestartPending(execPath string) bool {
	_, err := os.Stat(execPath + restartScriptSuffix)
	return err == nil
}

// aptOpTimeout bounds one apt run. Package upgrades can legitimately take far
// longer than the executor's default timeout, so the task carries its own
// generous deadline (the executor only applies its default when the context
// has none).
const aptOpTimeout = 2 * time.Hour

// beginApt serializes apt operations — concurrent apt-get runs would fight
// over the dpkg lock. The returned release func marks the slot free again.
func (s *Service) beginApt() (func(), error) {
	s.aptMu.Lock()
	defer s.aptMu.Unlock()
	if s.aptRunning {
		return nil, model.NewValidationError("another package operation is already running")
	}
	s.aptRunning = true
	var once sync.Once
	return func() {
		once.Do(func() {
			s.aptMu.Lock()
			s.aptRunning = false
			s.aptMu.Unlock()
		})
	}, nil
}

// AptUpdate refreshes the Ubuntu package index (apt-get update) as a task.
func (s *Service) AptUpdate() (string, error) {
	release, err := s.beginApt()
	if err != nil {
		return "", err
	}
	taskID := s.tasks.RunFuncWithOptions(taskrunner.Options{Name: "apt-get update", Timeout: aptOpTimeout}, func(ctx context.Context, log func(string)) error {
		defer release()
		return s.runApt(ctx, log, "update")
	})
	return taskID, nil
}

// AptUpgrade refreshes the package index and installs pending Ubuntu
// package upgrades (apt-get update, then apt-get upgrade) as one task, so an
// upgrade never runs against a stale index. Local configuration files are
// kept when packages ship changed defaults, so a server upgrade never
// silently rewrites hand-edited configs.
func (s *Service) AptUpgrade() (string, error) {
	release, err := s.beginApt()
	if err != nil {
		return "", err
	}
	taskID := s.tasks.RunFuncWithOptions(taskrunner.Options{Name: "apt-get update && upgrade", Timeout: aptOpTimeout}, func(ctx context.Context, log func(string)) error {
		defer release()
		return s.runApt(ctx, log, "update", "upgrade")
	})
	return taskID, nil
}

// runApt streams apt-get operations, in order, into the task log; the first
// failure stops the rest. DEBIAN_FRONTEND and the confold policy keep
// non-interactive runs from hanging on prompts, and the lock timeout avoids
// failing instantly when another apt process holds the dpkg lock.
func (s *Service) runApt(ctx context.Context, log func(string), actions ...string) error {
	ctx, cancel := context.WithTimeout(ctx, aptOpTimeout)
	defer cancel()
	output := &taskLogWriter{log: log}
	defer output.flush()
	// A server still carrying the deprecated ondrej PPA cannot run apt-get
	// update at all (its Label changed), so move it to packages.sury.org
	// first. A failed migration is reported but does not stop apt.
	if exit, err := s.runSudoStream(ctx, output, "bash", "-c", php.LegacyRepositoryMigrationScript()); err != nil || exit != 0 {
		output.flush()
		log("WARNING: could not move PHP packages off the deprecated ondrej PPA; apt may fail on it.")
	}
	// pgdg's meta packages follow the newest PostgreSQL major; without the
	// pin an upgrade (--with-new-pkgs) installs it next to the one in use.
	if exit, err := s.runSudoStream(ctx, output, "bash", "-c", dbmanager.PGDGMetaPinScript()); err != nil || exit != 0 {
		output.flush()
		log("WARNING: could not pin the PostgreSQL (pgdg) meta packages.")
	}
	for _, action := range actions {
		if err := s.runAptAction(ctx, output, log, action); err != nil {
			return err
		}
	}
	return nil
}

// runAptAction runs one apt-get action in the AptUnit transient unit.
func (s *Service) runAptAction(ctx context.Context, output *taskLogWriter, log func(string), action string) error {
	if action == "upgrade" {
		log("")
		log("=== apt-get upgrade ===")
	}
	args := []string{"env", "DEBIAN_FRONTEND=noninteractive", "apt-get", action}
	if action == "upgrade" {
		args = append(args,
			"-y",
			"--with-new-pkgs",
			"-o", "Dpkg::Lock::Timeout=120",
			"-o", "Dpkg::Options::=--force-confdef",
			"-o", "Dpkg::Options::=--force-confold",
		)
	}
	exit, err := s.runSudoStream(ctx, output, "bash", "-c", aptUnitScript(args))
	if err != nil {
		return fmt.Errorf("apt-get %s: %w", action, err)
	}
	if exit == aptBusyExit {
		return model.NewValidationError("a package operation started earlier (before a panel restart) is still running; wait for it to finish")
	}
	if exit != 0 {
		return fmt.Errorf("apt-get %s exited with code %d", action, exit)
	}
	output.flush()
	log("apt-get " + action + " finished.")
	return nil
}

// AptUnit is the transient systemd unit apt runs in. Outside the panel's
// own cgroup, a panel restart (self-update, needrestart after a library
// upgrade, a crash) no longer kills apt or leaves dpkg half-configured.
const (
	AptUnit    = "jenderal-apt"
	aptLogPath = "/var/log/jenderal-apt.log"
	// aptBusyExit is returned when the unit from an earlier run is still
	// active.
	aptBusyExit = 75
)

// aptUnitScript starts apt in AptUnit and follows its log until it ends,
// exiting with apt's status. The arguments are fixed by the panel; they are
// shell-quoted anyway.
func aptUnitScript(args []string) string {
	quoted := make([]string, len(args))
	for i, a := range args {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return `set -u
unit=` + AptUnit + `
log=` + aptLogPath + `
if systemctl is-active --quiet "$unit"; then
    echo "A package operation started before a panel restart is still running ($unit); its log: $log" >&2
    exit ` + fmt.Sprint(aptBusyExit) + `
fi
systemctl reset-failed "$unit" >/dev/null 2>&1 || true
install -m 0640 /dev/null "$log"
systemd-run --unit="$unit" --collect --quiet --wait \
    --property=StandardOutput=append:"$log" --property=StandardError=append:"$log" \
    -- ` + strings.Join(quoted, " ") + ` &
run=$!
tail -n +1 -F --pid="$run" "$log" 2>/dev/null
wait "$run"
`
}

// needrestartConfPath excludes the panel from needrestart. Ubuntu's
// unattended upgrades restart services linked against an upgraded library
// (the panel links libc); a restart in the middle of a panel task fails it.
const needrestartConfPath = "/etc/needrestart/conf.d/jenderal-panel.conf"

const needrestartConf = "# Managed by Jenderal Panel: never restart the panel automatically after\n" +
	"# a library upgrade; it would cut off running panel tasks.\n" +
	"$nrconf{override_rc}{qr(^jenderal\\.service$)} = 0;\n"

// EnsureNeedrestartExclusion installs needrestartConfPath when needrestart
// is present. It reports whether the file was written.
func EnsureNeedrestartExclusion(ctx context.Context, exec executor.CommandExecutor) (bool, error) {
	if res, err := exec.RunSudo(ctx, "test", "-d", "/etc/needrestart/conf.d"); err != nil || res == nil || res.ExitCode != 0 {
		return false, nil
	}
	if res, err := exec.RunSudo(ctx, "cat", needrestartConfPath); err == nil && res != nil && res.ExitCode == 0 && res.Stdout == needrestartConf {
		return false, nil
	}
	res, err := exec.RunSudoWithInput(ctx, needrestartConf, "tee", needrestartConfPath)
	if err != nil {
		return false, err
	}
	if res == nil || res.ExitCode != 0 {
		return false, fmt.Errorf("write %s failed", needrestartConfPath)
	}
	return true, nil
}

// taskLogWriter forwards command output to the task log line by line so the
// UI shows progress while apt is still running.
type taskLogWriter struct {
	log     func(string)
	pending []byte
}

func (w *taskLogWriter) Write(p []byte) (int, error) {
	w.pending = append(w.pending, p...)
	for {
		idx := bytes.IndexByte(w.pending, '\n')
		if idx < 0 {
			break
		}
		if line := strings.TrimRight(string(w.pending[:idx]), "\r"); line != "" {
			w.log(line)
		}
		w.pending = w.pending[idx+1:]
	}
	return len(p), nil
}

func (w *taskLogWriter) flush() {
	if line := strings.TrimRight(string(w.pending), "\r"); line != "" {
		w.log(line)
	}
	w.pending = nil
}

// cleanupFunctions removes what a finished update no longer needs. Build
// outputs are regenerated on every update; the npm and nvm download caches
// are only needed to install something new; the Go caches are kept for
// faster rebuilds (the sqlite cgo build is slow on small VPSes) but cleared
// once they pass a size cap. Caches that earlier updates left in root's
// home are removed once. Nothing here can fail the update.
func cleanupFunctions() string {
	// The returned text becomes part of a fmt format string, so literal
	// percent signs are doubled.
	return `
dir_mb() { du -sm "$1" 2>/dev/null | cut -f1; }

clean_build_leftovers() (
    set +e
    source_dir=$1
    before=$(df -BM --output=avail / | tail -n 1 | tr -dc 0-9)

    rm -rf "$source_dir/cmd/jenderal/web_build" "$source_dir/web/build" "$source_dir/web/.svelte-kit/output"

    ` + escapePercent(noderuntime.PanelNPMCommand("cache", "clean", "--force")) + ` >/dev/null 2>&1
    ` + escapePercent(noderuntime.PanelPruneCommand()) + ` 2>&1 | sed 's/^/    /'

    for entry in "$GOCACHE:2048:-cache" "$GOMODCACHE:1024:-modcache"; do
        dir=${entry%%%%:*}; rest=${entry#*:}; limit=${rest%%%%:*}; flag=${rest#*:}
        size=$(dir_mb "$dir")
        if [ "${size:-0}" -gt "$limit" ]; then
            echo "    Go cache $dir is ${size}MB (cap ${limit}MB); clearing"
            go clean "$flag"
        fi
    done

    marker="$BUILD_CACHE_DIR/.legacy-root-go-cache-removed"
    if [ ! -e "$marker" ]; then
        for home in /root /var/lib/jenderal; do
            [ -d "$home/.cache/go-build" ] && GOCACHE="$home/.cache/go-build" go clean -cache
            [ -d "$home/go/pkg/mod" ] && GOMODCACHE="$home/go/pkg/mod" go clean -modcache
        done
        touch "$marker"
    fi

    after=$(df -BM --output=avail / | tail -n 1 | tr -dc 0-9)
    if [ -n "$before" ] && [ -n "$after" ] && [ "$after" -gt "$before" ]; then
        echo "    Freed $((after - before))MB"
    fi
)
`
}

func escapePercent(s string) string { return strings.ReplaceAll(s, "%", "%%") }

// UpdateScript renders the one-shot self-update — pull source, rebuild the
// frontend, embed and compile the binary, replace it atomically, and schedule
// a verified service restart with rollback. It is shared by the web update
// task and the `jenderal update` SSH command; every path derives from the
// installed binary location.
func UpdateScript(execPath string) string {
	replacementPath := execPath + ".new"
	backupPath := execPath + ".bak"
	restartScriptPath := execPath + restartScriptSuffix
	rollbackPath := execPath + ".rollback"

	// Single bash script for entire update — avoids PATH/env issues between steps
	return fmt.Sprintf(`#!/bin/bash
	set -e
# The panel unit runs with UMask=0077, which this script inherits. The
# source tree is public and the panel user runs npm in it, so files created
# here must be readable (secrets below set their modes explicitly).
umask 022
export PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin:$PATH

# Go caches live in one known place instead of root's home, where earlier
# updates left them out of sight. -modcacherw keeps the module cache
# deletable (Go writes it read-only by default).
BUILD_CACHE_DIR=/var/cache/jenderal
mkdir -p "$BUILD_CACHE_DIR"
export GOCACHE="$BUILD_CACHE_DIR/go-build" GOMODCACHE="$BUILD_CACHE_DIR/go-mod" GOFLAGS="-modcacherw"
# Build temporaries on disk: Ubuntu 26.04 mounts /tmp as tmpfs (half the
# RAM), which go build's work directory and gcc's temporaries for the
# sqlite cgo build fill up on a small server ("No space left on device").
BUILD_TMP_DIR="$BUILD_CACHE_DIR/tmp"
rm -rf "$BUILD_TMP_DIR"
mkdir -p -m 0700 "$BUILD_TMP_DIR"
export TMPDIR="$BUILD_TMP_DIR" GOTMPDIR="$BUILD_TMP_DIR"
`+cleanupFunctions()+`
# The frontend and Go builds need ~2.5GB of memory. What counts is what is
# free right now, not the installed RAM: on a server that has been up for a
# while, databases, PHP-FPM and page cache hold much of it, and a build that
# runs short does not fail but thrashes swap and looks stuck. Add a
# temporary swapfile when available RAM plus free swap is below ~2.5GB and
# remove it once the build is done (or failed).
BUILD_SWAPFILE=/jenderal-update-swap
SWAP_ENABLED=false
available_mb() {
    awk '/^MemAvailable/ {m=$2} /^SwapFree/ {s=$2} END {print int((m+s)/1024)}' /proc/meminfo
}
ensure_build_swap() {
    total=$(available_mb)
    if [ "$total" -ge 2600 ]; then return 0; fi
    needed=$((3072 - total))
    if [ "$needed" -gt 2048 ]; then needed=2048; fi
    if [ "$needed" -lt 512 ]; then needed=512; fi
    free=$(df -BM / | awk 'NR==2 {print int($4)}')
    if [ "$free" -lt $((needed + 2048)) ]; then
        echo "WARNING: only ${total}MB memory available and not enough disk for a build swap; the build may run out of memory"
        return 0
    fi
    echo ">>> Low memory (${total}MB available): adding ${needed}MB temporary swap for the build..."
    fallocate -l ${needed}M "$BUILD_SWAPFILE" 2>/dev/null || dd if=/dev/zero of="$BUILD_SWAPFILE" bs=1M count=$needed status=none
    chmod 600 "$BUILD_SWAPFILE"
    mkswap "$BUILD_SWAPFILE" > /dev/null 2>&1 || true
    if ! swapon "$BUILD_SWAPFILE" 2>/dev/null; then
        echo "WARNING: could not enable swap; the build may run out of memory"
        rm -f "$BUILD_SWAPFILE"
        return 0
    fi
    SWAP_ENABLED=true
    trap cleanup_build_swap EXIT
    echo ">>> Swap: ${needed}MB active"
}
cleanup_build_swap() {
    if [ "${SWAP_ENABLED}" = true ]; then
        swapoff "$BUILD_SWAPFILE" 2>/dev/null || true
        rm -f "$BUILD_SWAPFILE"
        SWAP_ENABLED=false
        echo ">>> Build swap removed"
    fi
}
ensure_build_swap

echo ">>> Step 1: Pulling latest source..."
if [ -d %s/.git ]; then
    cd %s && git pull 2>&1
else
    rm -rf %s
    git clone --depth 1 %s %s 2>&1
fi
# A clone made by an earlier update under UMask=0077 is root-only; the
# panel user could not enter it ("EACCES ... mkdir .../web").
find %s -path %s/web/node_modules -prune -o \( ! -perm -o+r -o \( -type d ! -perm -o+x \) \) -exec chmod go+rX {} +

echo ">>> Step 2: Installing frontend dependencies..."
echo ">>> Preparing panel-owned NVM runtime..."
%s
cd %s/web
chown -hR jenderal:jenderal .
%s 2>&1

echo ">>> Step 3: Building frontend..."
# A build left over from an earlier update that hung still holds memory.
pkill -KILL -u jenderal -f 'vite[ ]build' 2>/dev/null || true
echo "    Memory available: $(available_mb)MB (RAM + free swap)"
# The build normally takes under a minute; if memory runs out it can stall
# instead of failing, so it is stopped after 20 minutes rather than leaving
# the update hanging until the server is rebooted.
build_status=0
timeout --signal=TERM --kill-after=30s 20m %s 2>&1 || build_status=$?
if [ "$build_status" -ne 0 ]; then
    if [ "$build_status" -eq 124 ] || [ "$build_status" -eq 137 ]; then
        pkill -KILL -u jenderal -f 'vite[ ]build' 2>/dev/null || true
        echo "ERROR: the frontend build did not finish within 20 minutes (memory available now: $(available_mb)MB). The server is probably short of memory; free some (or add swap) and run the update again." >&2
    fi
    exit "$build_status"
fi

echo ">>> Step 4: Preparing embed..."
cd %s
rm -rf cmd/jenderal/web_build
cp -r web/build cmd/jenderal/web_build

echo ">>> Step 5: Compiling Go binary..."
if [ ! -d "$GOCACHE" ] || [ -z "$(ls -A "$GOCACHE" 2>/dev/null)" ]; then
    echo "    The Go build cache is empty, so everything (including the SQLite C library) is compiled from scratch."
    echo "    This can take 5-15 minutes on a small VPS with no further output; later updates are much faster."
fi
rm -f %s
trap 'cleanup_build_swap; rm -f %s' EXIT
revision="$(git rev-parse --verify HEAD^{commit})"
case "$revision" in
    ''|*[!0-9a-f]*) echo "Invalid source revision: $revision" >&2; exit 1 ;;
esac
CGO_ENABLED=1 go build -o %s -ldflags "-X main.version=$revision" ./cmd/jenderal 2>&1
cleanup_build_swap
rm -rf "$BUILD_TMP_DIR"

echo ">>> Step 6: Installing branded Nginx welcome page..."
mkdir -p /var/www/html
install -m 0644 %s/internal/landing/landing.css /var/www/html/jenderal-landing.css
install -m 0644 %s/internal/landing/nginx-welcome.html /var/www/html/index.nginx-debian.html

echo ">>> Step 7: Preparing replacement binary..."
chown jenderal:jenderal %s
chmod +x %s

echo ">>> Step 8: Backing up current binary..."
cp -f %s %s

echo ">>> Step 9: Replacing binary atomically..."
mv -f %s %s
trap - EXIT

echo ">>> Step 10: Cleaning up build leftovers..."
clean_build_leftovers %s || echo "WARNING: cleanup did not finish; the update itself succeeded"

echo ">>> Step 11: Scheduling verified service restart..."
cat > %s <<'JENDERAL_RESTART_SCRIPT'
#!/bin/bash
set -e
restart_script=%s
binary=%s
backup_binary=%s
rollback_binary=%s

cleanup() {
    rm -f "$restart_script" "$rollback_binary"
}
trap cleanup EXIT

if systemctl restart jenderal; then
    sleep 5
    if systemctl is-active --quiet jenderal; then
        exit 0
    fi
fi

echo "New Jenderal binary failed to stay active; restoring backup." >&2
systemctl stop jenderal || true
cp -f "$backup_binary" "$rollback_binary"
chown jenderal:jenderal "$rollback_binary"
chmod +x "$rollback_binary"
mv -f "$rollback_binary" "$binary"
systemctl start jenderal
sleep 5
systemctl is-active --quiet jenderal
JENDERAL_RESTART_SCRIPT
chmod 700 %s
if ! systemd-run --quiet --collect --property=Type=exec --unit="jenderal-update-restart-$$" --on-active=5s /bin/bash %s; then
    cp -f %s %s
    chown jenderal:jenderal %s
    chmod +x %s
    mv -f %s %s
    rm -f %s
    exit 1
fi

echo ">>> Update complete! Service restart scheduled."
`,
		sourceDir, sourceDir, sourceDir, repoURL, sourceDir,
		sourceDir, sourceDir,
		noderuntime.PanelBootstrapShell(), sourceDir, noderuntime.PanelNPMCommand("install", "--loglevel=error"), noderuntime.PanelNPMCommand("run", "build"),
		sourceDir,
		replacementPath, replacementPath, replacementPath,
		sourceDir, sourceDir,
		replacementPath, replacementPath,
		execPath, backupPath,
		replacementPath, execPath,
		sourceDir,
		restartScriptPath,
		restartScriptPath, execPath, backupPath, rollbackPath,
		restartScriptPath, restartScriptPath,
		backupPath, rollbackPath,
		rollbackPath, rollbackPath,
		rollbackPath, execPath,
		restartScriptPath,
	)
}
