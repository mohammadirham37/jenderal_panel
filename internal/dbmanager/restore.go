package dbmanager

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/mohammadirham37/jenderal_panel/internal/dbdump"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

// isGzip sniffs the gzip magic bytes via the shared dbdump package.
func isGzip(data []byte) bool {
	return dbdump.IsGzip(data)
}

// gunzipIfNeeded decompresses gzipped dumps and passes plain SQL through.
func gunzipIfNeeded(data []byte) ([]byte, error) {
	return dbdump.DecompressIfNeeded(data)
}

// restoreCommand builds the engine-specific restore command via the shared
// dbdump package. The dump is fed on stdin by RunSudoWithInput.
func restoreCommand(engineName, database string) (string, []string, error) {
	return dbdump.RestoreCommand(engineName, database)
}

// RestoreDatabase replaces the contents of a managed database with the given
// dump (plain or gzipped SQL, auto-detected by magic bytes). The dump is
// streamed into the engine without buffering it whole in memory and executed
// as the database superuser, so objects owned by other roles are
// dropped/recreated just like a manual superuser restore.
func (s *Service) RestoreDatabase(ctx context.Context, id string, dump io.Reader) error {
	return restoreError(s.restoreDatabase(ctx, id, dump))
}

func (s *Service) restoreDatabase(ctx context.Context, id string, dump io.Reader) error {
	var name, engineName string
	err := s.db.QueryRowContext(ctx,
		`SELECT name, engine FROM managed_databases WHERE id = ?`, id,
	).Scan(&name, &engineName)
	if err == sql.ErrNoRows {
		return model.ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("query managed database: %w", err)
	}

	// Peek the first bytes for the gzip magic number without consuming them.
	br := bufio.NewReader(dump)
	head, err := br.Peek(2)
	if err != nil {
		if err == io.EOF {
			return model.NewValidationError("dump file is empty")
		}
		return fmt.Errorf("read dump: %w", err)
	}

	var in io.Reader = br
	if dbdump.IsGzip(head) {
		zr, err := gzip.NewReader(br)
		if err != nil {
			return model.NewValidationError("dump file is not valid gzip: " + err.Error())
		}
		defer zr.Close()
		in = zr
	}

	// Dumps produced on MariaDB 11 carry UCA 14.0 collations that other
	// targets reject mid-file (ERROR 1273); rewrite them to the closest
	// collation the target actually supports.
	if engineName == "mysql" {
		in = newCollationCompatReader(in, s.supportedCollations(ctx, nil))
	}

	// Refuse dumps that carry client commands: the clients below run them
	// instead of treating them as SQL.
	staged, cleanup, err := stageCheckedDump(engineName, in)
	if err != nil {
		return err
	}
	defer cleanup()
	in = staged

	bin, args, err := restoreCommand(engineName, name)
	if err != nil {
		return err
	}

	restoreCtx, cancel := context.WithTimeout(ctx, restoreTimeout)
	defer cancel()
	var stderrBuf bytes.Buffer
	exit, err := s.exec.RunSudoWithInputStream(restoreCtx, in, &stderrBuf, bin, args...)
	if err != nil {
		return fmt.Errorf("database restore: %w", err)
	}
	if exit != 0 {
		return restoreExitError(exit, stderrBuf.String())
	}
	return nil
}

// ManageRestore replaces the contents of one of the management session's
// databases with the given dump (plain or gzipped SQL, auto-detected by
// magic bytes). It runs with the session's own credentials, so only
// databases the database user can write to are affected and the engine's
// permission errors surface as-is.
func (s *Service) ManageRestore(ctx context.Context, token, database string, dump io.Reader) error {
	return restoreError(s.manageRestore(ctx, token, database, dump))
}

func (s *Service) manageRestore(ctx context.Context, token, database string, dump io.Reader) error {
	session, err := s.manageSessionFor(token)
	if err != nil {
		return err
	}
	if err := validateIdentifier(database); err != nil {
		return err
	}
	switch session.Engine {
	case "mysql", "postgresql":
	default:
		return model.NewValidationError("restore is available for mysql and postgresql only")
	}

	// Peek the first bytes for the gzip magic number without consuming them.
	br := bufio.NewReader(dump)
	head, err := br.Peek(2)
	if err != nil {
		if err == io.EOF {
			return model.NewValidationError("dump file is empty")
		}
		return fmt.Errorf("read dump: %w", err)
	}

	var in io.Reader = br
	if dbdump.IsGzip(head) {
		zr, err := gzip.NewReader(br)
		if err != nil {
			return model.NewValidationError("dump file is not valid gzip: " + err.Error())
		}
		defer zr.Close()
		in = zr
	}

	// Dumps produced on MariaDB 11 carry UCA 14.0 collations that other
	// targets reject mid-file (ERROR 1273); rewrite them to the closest
	// collation the target actually supports.
	if session.Engine == "mysql" {
		in = newCollationCompatReader(in, s.supportedCollations(ctx,
			mysqlPasswordEnv(session.Password), "--user="+session.Username))
	}

	staged, cleanup, err := stageCheckedDump(session.Engine, in)
	if err != nil {
		return err
	}
	defer cleanup()
	in = staged

	var bin string
	var args []string
	var env map[string]string
	switch session.Engine {
	case "mysql":
		bin = "mysql"
		args = []string{"--user=" + session.Username, "--database=" + database}
		env = mysqlPasswordEnv(session.Password)
	case "postgresql":
		bin = "psql"
		args = pgConnArgs(session.Username, database)
		env = postgresPasswordEnv(session.Password)
	}

	restoreCtx, cancel := context.WithTimeout(ctx, restoreTimeout)
	defer cancel()
	var stderrBuf bytes.Buffer
	exit, err := s.exec.RunSudoWithInputStreamEnv(restoreCtx, env, in, &stderrBuf, bin, args...)
	if err != nil {
		return fmt.Errorf("database restore: %w", err)
	}
	if exit != 0 {
		return restoreExitError(exit, stderrBuf.String())
	}
	// psql exits 0 even when statements fail, so a restore that applied
	// nothing must not look successful: surface the real errors from stderr.
	if session.Engine == "postgresql" {
		if msg := realPsqlErrors(stderrBuf.String()); msg != "" {
			return model.NewDomainError("DB_RESTORE_FAILED", msg+restorePrivilegeHint(msg), nil)
		}
	}
	return nil
}

// restoreTimeout bounds one restore. Dumps of hundreds of MB take minutes,
// far beyond the executor's short default deadline that used to kill them.
const restoreTimeout = 6 * time.Hour

// restoreExitError reports a failed database client run with its stderr, or
// a plain explanation when there is none (exit -1 means it was killed).
func restoreExitError(exit int, stderr string) error {
	detail := strings.TrimSpace(stderr)
	if len(detail) > 2000 {
		detail = detail[:2000] + "…"
	}
	if detail == "" {
		if exit < 0 {
			detail = "the restore was interrupted (exit status -1): it ran out of time or the request was cancelled"
		} else {
			detail = fmt.Sprintf("the database client exited with status %d", exit)
		}
	}
	return model.NewDomainError("DB_RESTORE_FAILED", detail, nil)
}

// restoreError turns failures outside the engine (truncated gzip upload, a
// full temp disk) into a restore error that carries the reason, so the user
// sees it instead of the generic "check the panel log" message.
func restoreError(err error) error {
	if err == nil {
		return nil
	}
	var domainErr *model.DomainError
	if errors.As(err, &domainErr) {
		return err
	}
	return model.NewDomainError("DB_RESTORE_FAILED", "restore failed: "+err.Error(), err)
}

// restorePrivilegeHint appends actionable guidance for the most common
// restore failure: the database user lacking ownership/CREATE rights on the
// target database, so the dump's schema and tables cannot be created.
func restorePrivilegeHint(msg string) string {
	if !strings.Contains(msg, "permission denied for database") &&
		!strings.Contains(msg, "must be owner of schema") {
		return ""
	}
	return "\n\nHint: grant the database user ownership of this database from the Databases page (Grant Privileges), then retry the restore."
}

// benignPsqlNoiseRe matches error output that never affects the applied
// data: psql meta-commands from a newer client (\restrict) and SETs of
// server parameters the target version does not have. Dumps taken on
// newer PostgreSQL versions hit both when restored onto older ones.
var benignPsqlNoiseRe = regexp.MustCompile(`invalid command \\|unrecognized configuration parameter`)

// realPsqlErrors extracts actionable errors from psql stderr, or "" when
// only benign version-compat noise occurred.
func realPsqlErrors(stderr string) string {
	if !strings.Contains(stderr, "ERROR") && !strings.Contains(stderr, "invalid command") {
		return ""
	}
	var kept []string
	for _, line := range strings.Split(stderr, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || benignPsqlNoiseRe.MatchString(trimmed) {
			continue
		}
		kept = append(kept, trimmed)
	}
	if len(kept) == 0 {
		return ""
	}
	const maxLen = 2000
	msg := strings.Join(kept, "\n")
	if len(msg) > maxLen {
		msg = msg[:maxLen] + "…"
	}
	return msg
}

// stageCheckedDump validates the dump against the engine's client commands
// and writes it to a private temporary file, so the database client is only
// started once the whole dump is known to be plain SQL. The caller must call
// the returned cleanup.
func stageCheckedDump(engine string, in io.Reader) (*os.File, func(), error) {
	checked, err := dbdump.NewSafeSQLReader(engine, in)
	if err != nil {
		return nil, nil, err
	}
	tmp, err := os.CreateTemp("", "jenderal-restore-*.sql")
	if err != nil {
		return nil, nil, fmt.Errorf("stage dump in the temp directory: %w", err)
	}
	cleanup := func() {
		tmp.Close()
		os.Remove(tmp.Name())
	}
	if _, err := io.Copy(tmp, checked); err != nil {
		cleanup()
		var domainErr *model.DomainError
		if errors.As(err, &domainErr) {
			return nil, nil, err
		}
		return nil, nil, fmt.Errorf("read the dump (is the file complete?) or write it to %s: %w", os.TempDir(), err)
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("stage dump: %w", err)
	}
	return tmp, cleanup, nil
}
