package apprestart

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// SSH restarts are read from the sudo journal by ONE long-running
// `journalctl --follow` process instead of a journalctl run per minute.
//
// Every journalctl start opens all journal files and positions itself in
// each of them (match lookup plus bisection to the cursor or --since time),
// whatever the cursor says: the cursor only decides where output begins, not
// which files are read. On a multi-GB journal that is spread over many files
// and does not fit in the page cache, every start goes back to disk. A
// follower pays that cost once and afterwards only reads what journald
// appends; rotation is handled by journalctl itself.

const (
	// journalStartWindow is how far back a reader without a saved position
	// starts (first start, or after the saved position was rejected).
	journalStartWindow = 15 * time.Minute
	// journalMaxCursorAge bounds how far back a saved position is honoured;
	// an older one (panel stopped for days) starts this far back instead.
	journalMaxCursorAge = 24 * time.Hour
	// journalReaderLifetime restarts the follower once a day.
	journalReaderLifetime = 24 * time.Hour
	// journalSlowStart is the start-up time that is logged as a warning.
	journalSlowStart = 2 * time.Second
	// journalCursorFlush is how often the position is saved while only
	// unrelated sudo entries go by; restarts save it at once.
	journalCursorFlush = 10 * time.Second
	// journalSettingPoll is how often the on/off setting is re-read.
	journalSettingPoll = 30 * time.Second
	journalBackoffMin  = 5 * time.Second
	journalBackoffMax  = 5 * time.Minute
	// journalHealthyRun resets the restart backoff.
	journalHealthyRun = 10 * time.Minute
	// journalSizeWarn is the journal size from which a warning is shown.
	journalSizeWarn = 1 << 30
	// journalSizeCheck is how often the journal size is measured.
	journalSizeCheck = 6 * time.Hour
)

var errJournalDisabled = errors.New("journal reader turned off")

type journalEntry struct {
	Cursor   string `json:"__CURSOR"`
	Realtime string `json:"__REALTIME_TIMESTAMP"`
	Message  any    `json:"MESSAGE"`
}

func (e journalEntry) time() time.Time {
	usec, err := strconv.ParseInt(e.Realtime, 10, 64)
	if err != nil || usec <= 0 {
		return time.Time{}
	}
	return time.UnixMicro(usec).UTC()
}

// JournalWatchEnabled reports whether the SSH restart journal reader runs.
// It is on unless app_restart.journal_watch is set to off.
func (s *Service) JournalWatchEnabled(ctx context.Context) bool {
	var v string
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, journalWatchSetting).Scan(&v)
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "off", "false", "0", "no", "disabled":
		return false
	}
	return true
}

func (s *Service) savedCursor(ctx context.Context) string {
	var cursor string
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, journalCursorSetting).Scan(&cursor)
	return strings.TrimSpace(cursor)
}

func (s *Service) saveCursor(ctx context.Context, cursor string) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		journalCursorSetting, cursor, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return fmt.Errorf("save journal cursor: %w", err)
	}
	return nil
}

// cursorTime extracts the realtime (t=, hex microseconds) of a journal cursor.
func cursorTime(cursor string) (time.Time, bool) {
	for part := range strings.SplitSeq(cursor, ";") {
		if v, ok := strings.CutPrefix(part, "t="); ok {
			usec, err := strconv.ParseInt(v, 16, 64)
			if err != nil || usec <= 0 {
				return time.Time{}, false
			}
			return time.UnixMicro(usec).UTC(), true
		}
	}
	return time.Time{}, false
}

// journalArgs builds the follower's arguments. A saved position resumes
// right after the last processed entry (no entry twice, none skipped across
// panel restarts and journal rotation); without one, or when it is older
// than journalMaxCursorAge, reading starts a bounded time back instead of at
// the beginning of the journal.
func journalArgs(cursor string, now time.Time) []string {
	args := []string{"-t", "sudo", "-o", "json", "--no-pager", "-q", "--follow"}
	if cursor != "" {
		if at, ok := cursorTime(cursor); !ok || now.Sub(at) <= journalMaxCursorAge {
			return append(args, "--after-cursor="+cursor)
		}
		log.Printf("app restart access: the saved journal position is older than %s; reading SSH restarts from %s on",
			journalMaxCursorAge, now.Add(-journalMaxCursorAge).Format(time.RFC3339))
		return append(args, "--since=@"+strconv.FormatInt(now.Add(-journalMaxCursorAge).Unix(), 10))
	}
	return append(args, "--since=@"+strconv.FormatInt(now.Add(-journalStartWindow).Unix(), 10))
}

// watchJournal keeps one journal follower running, restarting it with
// exponential backoff when it stops and pausing while the setting is off.
func (s *Service) watchJournal(ctx context.Context) {
	backoff := journalBackoffMin
	for ctx.Err() == nil {
		if !s.JournalWatchEnabled(ctx) {
			if !sleepCtx(ctx, journalSettingPoll) {
				return
			}
			continue
		}
		started := time.Now()
		err := s.followJournal(ctx)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errJournalDisabled) {
			log.Printf("app restart access: journal reader turned off (%s)", journalWatchSetting)
			continue
		}
		if time.Since(started) >= journalHealthyRun {
			backoff = journalBackoffMin
		}
		if err != nil {
			log.Printf("app restart access: journal reader stopped: %v; restarting in %s", err, backoff)
		}
		if !sleepCtx(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, journalBackoffMax)
	}
}

// followJournal runs one `journalctl --follow` until it exits, the context
// ends, its lifetime is over or the setting is turned off. Every SSH restart
// is logged before its cursor is saved, so a crash in between at worst
// re-reads that one entry, never skips it.
func (s *Service) followJournal(parent context.Context) error {
	cursor := s.savedCursor(parent)
	ctx, cancel := context.WithTimeout(parent, journalReaderLifetime)
	defer cancel()

	spawned := time.Now()
	pr, pw := io.Pipe()
	stderr := &tailBuffer{max: 4096}
	done := make(chan error, 1)
	go func() {
		code, err := s.exec.RunSudoStreamSplit(ctx, pw, stderr, "journalctl", journalArgs(cursor, spawned)...)
		if err == nil && code != 0 && ctx.Err() == nil {
			err = fmt.Errorf("journalctl exited with status %d: %s", code, strings.TrimSpace(stderr.String()))
		}
		_ = pw.CloseWithError(err)
		done <- err
	}()

	var disabled atomic.Bool
	go func() {
		ticker := time.NewTicker(journalSettingPoll)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !s.JournalWatchEnabled(ctx) {
					disabled.Store(true)
					cancel()
					return
				}
			}
		}
	}()

	// The panel's own sudo call is a journal entry newer than spawned: the
	// time until it (or anything newer) arrives is how long journalctl
	// needed to open the journal and reach its end.
	go func() {
		if sleepCtx(ctx, 500*time.Millisecond) {
			_, _ = s.exec.RunSudo(ctx, "true")
		}
	}()

	last, saved := cursor, cursor
	lastFlush := time.Now()
	caughtUp := false
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var e journalEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil || e.Cursor == "" {
			continue
		}
		at := e.time()
		if !caughtUp && !at.IsZero() && !at.Before(spawned) {
			caughtUp = true
			s.reportJournalStart(time.Since(spawned))
		}
		last = e.Cursor
		if message, ok := e.Message.(string); ok {
			if at.IsZero() {
				at = time.Now().UTC()
			}
			if restart, ok := parseSudoRestart(message, at); ok {
				s.logSSHRestart(ctx, restart)
				if err := s.saveCursor(context.WithoutCancel(ctx), last); err != nil {
					log.Printf("app restart access: %v", err)
				} else {
					saved, lastFlush = last, time.Now()
				}
				continue
			}
		}
		if last != saved && time.Since(lastFlush) >= journalCursorFlush {
			if err := s.saveCursor(ctx, last); err == nil {
				saved, lastFlush = last, time.Now()
			}
		}
	}
	scanErr := sc.Err()
	// Unblock the writer and stop journalctl (SIGTERM through sudo).
	_ = pr.CloseWithError(io.ErrClosedPipe)
	cancel()
	runErr := <-done

	if last != saved {
		if err := s.saveCursor(context.WithoutCancel(parent), last); err != nil {
			log.Printf("app restart access: %v", err)
		}
	}
	if disabled.Load() {
		return errJournalDisabled
	}
	if parent.Err() != nil {
		return nil
	}
	if runErr != nil {
		if cursor != "" && last == cursor && strings.Contains(strings.ToLower(stderr.String()), "cursor") {
			// The saved position is unusable: start a short window back
			// instead of at the beginning of the journal.
			_ = s.saveCursor(context.WithoutCancel(parent), "")
			return fmt.Errorf("saved journal position rejected, next start reads the last %s: %w", journalStartWindow, runErr)
		}
		return runErr
	}
	if scanErr != nil && !errors.Is(scanErr, io.ErrClosedPipe) {
		return fmt.Errorf("read sudo journal: %w", scanErr)
	}
	if time.Since(spawned) < journalReaderLifetime {
		return errors.New("journalctl stopped unexpectedly")
	}
	return nil
}

func (s *Service) reportJournalStart(d time.Duration) {
	size := ""
	if n := s.journalUsage.Load(); n > 0 {
		size = " (journal " + humanBytes(n) + ")"
	}
	if d > journalSlowStart {
		log.Printf("app restart access: WARNING: the journal reader needed %s to open the journal%s; "+
			"a smaller journal (SystemMaxUse=200M in /etc/systemd/journald.conf) makes this fast", d.Round(time.Millisecond), size)
		return
	}
	log.Printf("app restart access: journal reader ready in %s%s", d.Round(time.Millisecond), size)
}

var diskUsageRegex = regexp.MustCompile(`take up ([0-9.]+)\s*([KMGTPE]?)`)

// parseDiskUsage reads `journalctl --disk-usage` ("... take up 4.7G in the
// file system.") into bytes.
func parseDiskUsage(out string) int64 {
	m := diskUsageRegex.FindStringSubmatch(out)
	if m == nil {
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	exp := strings.Index("KMGTPE", m[2]) + 1
	if m[2] == "" {
		exp = 0
	}
	for range exp {
		v *= 1024
	}
	return int64(v)
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// JournalUsage is the last measured journal size in bytes (0 = unknown).
func (s *Service) JournalUsage() int64 { return s.journalUsage.Load() }

// watchJournalSize measures the journal size now and every few hours (a
// stat of the journal files, cheap) and warns when it is large. The panel
// never changes journald.conf or deletes journal files itself.
func (s *Service) watchJournalSize(ctx context.Context) {
	for {
		if res, err := s.exec.RunSudo(ctx, "journalctl", "--disk-usage"); err == nil && res != nil && res.ExitCode == 0 {
			n := parseDiskUsage(res.Stdout + res.Stderr)
			s.journalUsage.Store(n)
			if n >= journalSizeWarn {
				log.Printf("app restart access: WARNING: the systemd journal uses %s; reading it is slow on small servers. "+
					"Consider SystemMaxUse=200M in /etc/systemd/journald.conf (the panel does not change it).", humanBytes(n))
			}
		}
		if !sleepCtx(ctx, journalSizeCheck) {
			return
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// tailBuffer keeps the last max bytes written to it (journalctl stderr).
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = b.buf[len(b.buf)-b.max:]
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
