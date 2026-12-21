package deployment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
	"github.com/mohammadirham37/jenderal_panel/internal/siteops"
)

// Service manages git-based deployments for websites.
type Service struct {
	db    *sql.DB
	exec  executor.CommandExecutor
	audit *audit.Service
	queue chan string

	// runners tracks the cancel func of each running deployment so a stuck
	// run can be stopped from the UI.
	mu          sync.Mutex
	runners     map[string]context.CancelFunc
	sshAccounts sshAccountSyncer
	serving     servingAccessRestorer
	deployHook  deployHookRunner
}

// NewService creates a new deployment service with a buffered work queue.
func NewService(db *sql.DB, exec executor.CommandExecutor, auditSvc *audit.Service) *Service {
	return &Service{
		db:      db,
		exec:    exec,
		audit:   auditSvc,
		queue:   make(chan string, 100),
		runners: make(map[string]context.CancelFunc),
	}
}

// sshAccountSyncer is the sshaccount capability deployments need: refresh
// the owner's site access after a deploy rewrote the project files.
type sshAccountSyncer interface {
	SyncOwnedWebsites(ctx context.Context, userID string) error
}

// servingAccessRestorer re-applies the web server's filesystem access after a
// deploy. A deploy recreates the project directory and chowns it, which loses
// the nginx group/default ACLs established during provisioning — without a
// re-application nginx answers every request with "File not found".
type servingAccessRestorer interface {
	RestoreServingAccess(ctx context.Context, websiteID string) error
}

// SetSSHAccounts wires the SSH account service so finished deployments can
// re-apply the owning panel user's site access.
func (s *Service) SetSSHAccounts(svc sshAccountSyncer) {
	s.sshAccounts = svc
}

// deployHookRunner runs the post-deploy steps for app-service sites (go
// today): build, restart, health check. Implemented by the website service;
// the narrow interface keeps deployment independent of the website package.
type deployHookRunner interface {
	RunDeployHook(ctx context.Context, websiteID string, write func(string)) error
}

// SetDeployHook wires the website service so go deployments build and
// restart the app after the clone succeeds.
func (s *Service) SetDeployHook(runner deployHookRunner) {
	s.deployHook = runner
}

// SetServingAccessRestorer wires the website provisioner so finished
// deployments re-apply the nginx worker's access to the rewritten project.
func (s *Service) SetServingAccessRestorer(svc servingAccessRestorer) {
	s.serving = svc
}

// Start launches a background goroutine that processes queued deployments.
// It stops when ctx is cancelled.
func (s *Service) Start(ctx context.Context) {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case deploymentID := <-s.queue:
				s.deploy(ctx, deploymentID)
			}
		}
	}()
}

// WebhookAuth is what a git host sent to the deploy webhook.
type WebhookAuth struct {
	// Token is a plain shared secret: X-Deploy-Token, Authorization:
	// Bearer, or GitLab's X-Gitlab-Token.
	Token string
	// Signature is an HMAC-SHA256 of Body keyed with the secret, hex encoded
	// with or without the "sha256=" prefix: GitHub, Gitea, Forgejo and Gogs
	// (X-Hub-Signature-256 / X-Gitea-Signature).
	Signature string
	// Event is the host's event name (X-GitHub-Event, X-Gitea-Event, ...).
	Event string
	Body  []byte
}

// WebhookResult says what the webhook did.
type WebhookResult struct {
	// Status is "deploying", "ignored" (push to another branch or a tag)
	// or "pong" (the host's test delivery).
	Status     string            `json:"status"`
	Reason     string            `json:"reason,omitempty"`
	Deployment *model.Deployment `json:"-"`
}

// verifyWebhook reports whether auth proves knowledge of secret.
func verifyWebhook(secret string, a WebhookAuth) bool {
	if secret == "" {
		return false
	}
	if a.Token != "" && subtle.ConstantTimeCompare([]byte(a.Token), []byte(secret)) == 1 {
		return true
	}
	if a.Signature != "" {
		got, err := hex.DecodeString(strings.TrimPrefix(strings.TrimSpace(a.Signature), "sha256="))
		if err != nil {
			return false
		}
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(a.Body)
		return hmac.Equal(got, mac.Sum(nil))
	}
	return false
}

// pushedRefs extracts the refs a push payload updates: the top-level "ref"
// (GitHub, GitLab, Gitea, Forgejo, Gogs) or Bitbucket Cloud's
// push.changes[].new. Empty when the body is not a push or not JSON.
func pushedRefs(body []byte) []string {
	var payload struct {
		Ref  string `json:"ref"`
		Push struct {
			Changes []struct {
				New *struct {
					Type string `json:"type"`
					Name string `json:"name"`
				} `json:"new"`
			} `json:"changes"`
		} `json:"push"`
	}
	if len(body) == 0 || json.Unmarshal(body, &payload) != nil {
		return nil
	}
	if payload.Ref != "" {
		return []string{payload.Ref}
	}
	var refs []string
	for _, c := range payload.Push.Changes {
		switch {
		case c.New == nil: // branch or tag deleted
			refs = append(refs, "refs/deleted")
		case c.New.Type == "branch":
			refs = append(refs, "refs/heads/"+c.New.Name)
		case c.New.Type == "tag" || c.New.Type == "annotated_tag":
			refs = append(refs, "refs/tags/"+c.New.Name)
		}
	}
	return refs
}

// WebhookDeploy authenticates a git host's webhook call and starts a
// deployment of the website's stored repository and branch. Unknown sites,
// sites without a webhook and bad credentials all answer forbidden, so the
// public endpoint reveals nothing. Test deliveries answer "pong"; pushes to
// another branch or tags are acknowledged and ignored.
func (s *Service) WebhookDeploy(ctx context.Context, websiteID string, a WebhookAuth) (WebhookResult, error) {
	var repo, branch, secret string
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(git_repo, ''), COALESCE(git_branch, ''), COALESCE(deploy_webhook_secret, '') FROM websites WHERE id = ?`,
		websiteID,
	).Scan(&repo, &branch, &secret)
	if err == sql.ErrNoRows {
		return WebhookResult{}, model.ErrForbidden
	}
	if err != nil {
		return WebhookResult{}, fmt.Errorf("load website git config: %w", err)
	}
	if repo == "" || !verifyWebhook(secret, a) {
		return WebhookResult{}, model.ErrForbidden
	}
	if strings.EqualFold(a.Event, "ping") {
		return WebhookResult{Status: "pong"}, nil
	}
	if refs := pushedRefs(a.Body); len(refs) > 0 && !slices.Contains(refs, "refs/heads/"+branch) {
		return WebhookResult{Status: "ignored", Reason: strings.Join(refs, ", ") + " is not the deployed branch " + branch}, nil
	}
	d, err := s.Deploy(ctx, websiteID, repo, branch)
	if err != nil {
		return WebhookResult{}, err
	}
	return WebhookResult{Status: "deploying", Deployment: &d}, nil
}

// Deploy creates a new deployment record in pending status and enqueues it for
// asynchronous processing.
func (s *Service) Deploy(ctx context.Context, websiteID, repo, branch string) (model.Deployment, error) {
	id := ulid.Make().String()
	now := time.Now().UTC().Format(time.RFC3339)

	d := model.Deployment{
		ID:        id,
		WebsiteID: websiteID,
		Repo:      repo,
		Branch:    branch,
		Status:    "pending",
		CreatedAt: time.Now().UTC(),
		UpdatedAt: time.Now().UTC(),
	}

	_, err := s.db.ExecContext(ctx,
		`INSERT INTO deployments (id, website_id, repo, branch, status, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, websiteID, repo, branch, "pending", now, now,
	)
	if err != nil {
		return model.Deployment{}, fmt.Errorf("insert deployment: %w", err)
	}

	s.queue <- id

	return d, nil
}

// deployTimeout bounds the entire deployment run (clone of large repos can
// exceed the executor's short default timeout).
const deployTimeout = 15 * time.Minute

// deploy performs the actual git deployment steps for the given deployment ID.
func (s *Service) deploy(ctx context.Context, deploymentID string) {
	// Load the deployment record. On failure mark the deployment failed
	// directly so it does not stay pending forever with no visible error.
	d, err := s.GetDeployment(ctx, deploymentID)
	if err != nil {
		s.failDeployment(ctx, deploymentID, "load deployment: "+err.Error(), 0)
		return
	}
	if d.Status != "pending" {
		// Cancelled (or already handled): the queue entry must not run.
		return
	}

	// Deployments queued by an older panel carried the repo in the log.
	repo := d.Repo
	if repo == "" && strings.HasPrefix(d.Log, "repo=") {
		repo = strings.TrimPrefix(d.Log, "repo=")
	}

	// Load website information.
	var webUser, docRoot, ownerID, framework, appType string
	err = s.db.QueryRowContext(ctx,
		`SELECT web_user, document_root, created_by, framework, app_type FROM websites WHERE id = ?`,
		d.WebsiteID,
	).Scan(&webUser, &docRoot, &ownerID, &framework, &appType)
	if err != nil {
		s.failDeployment(ctx, deploymentID, "load website: "+err.Error(), 0)
		return
	}

	// Update status to running.
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.ExecContext(ctx,
		`UPDATE deployments SET status = ?, log = '', updated_at = ? WHERE id = ?`,
		"running", now, deploymentID,
	)

	start := time.Now()

	// Bound the whole deployment run; the executor's default timeout is too
	// short for cloning real repositories. The cancel func is registered so
	// a stuck run can be stopped from the UI.
	ctx, cancel := context.WithTimeout(ctx, deployTimeout)
	defer cancel()
	s.mu.Lock()
	s.runners[deploymentID] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.runners, deploymentID)
		s.mu.Unlock()
	}()

	var logBuf strings.Builder

	appendLog := func(step string, res *executor.Result, err error) bool {
		logBuf.WriteString("==> " + step + "\n")
		if res != nil {
			if res.Stdout != "" {
				logBuf.WriteString(res.Stdout)
				if !strings.HasSuffix(res.Stdout, "\n") {
					logBuf.WriteString("\n")
				}
			}
			if res.Stderr != "" {
				logBuf.WriteString(res.Stderr)
				if !strings.HasSuffix(res.Stderr, "\n") {
					logBuf.WriteString("\n")
				}
			}
		}
		if err != nil {
			logBuf.WriteString("ERROR: " + err.Error() + "\n")
			return false
		}
		if res != nil && res.ExitCode != 0 {
			logBuf.WriteString(fmt.Sprintf("exit code %d\n", res.ExitCode))
			return false
		}
		return true
	}

	// Every file probe below runs as root: site homes are 0710 owned by the
	// web user, so the panel account cannot stat inside them. A plain probe
	// would silently report "missing" and skip the deploy-key setup, the
	// pre-clone wipe, composer, and the artisan steps.

	// Check for deploy key and set GIT_SSH_COMMAND if exists.
	homeDir := "/home/" + webUser
	deployKeyPath := homeDir + "/.ssh/deploy_key"
	gitSSHCmd := ""
	res, err := s.exec.RunSudo(ctx, "test", "-f", deployKeyPath)
	if err == nil && res.ExitCode == 0 {
		gitSSHCmd = fmt.Sprintf("GIT_SSH_COMMAND='ssh -i %s -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null' ", deployKeyPath)
		appendLog("deploy key found", nil, nil)
	}

	// Laravel sites always live at <home>/app with the document root at
	// <home>/app/public: cloning anywhere else nests the project inside the
	// vhost root (the "app inside public/app" mess). Pure clone only —
	// composer and artisan steps are run manually over SSH, not on deploy.
	pureClone := strings.Contains(strings.ToLower(framework), "laravel")
	projectRoot := docRoot
	if pureClone || docRoot == homeDir+"/app/public" {
		projectRoot = homeDir + "/app"
	}
	// Go sites keep the repository at <home>/app (Laravel convention) with
	// the unit and build running from there; legacy sites cloned into the
	// document root keep their old location.
	if appType == "go" {
		if root, _ := siteops.AppProjectRoot(ctx, s.exec, homeDir, docRoot); root != "" {
			projectRoot = root
		}
	}

	// Step 1: Check if .git dir exists in the project root.
	res, err = s.exec.RunSudo(ctx, "test", "-d", projectRoot+"/.git")
	gitExists := err == nil && res.ExitCode == 0 && !pureClone

	// Step 2/3: Clone or pull (run as web_user via sudo -u).
	if gitExists {
		shellCmd := fmt.Sprintf("cd %s && %sgit pull origin %s", projectRoot, gitSSHCmd, d.Branch)
		res, err = s.exec.RunSudo(ctx, "su", "-s", "/bin/bash", "-c", shellCmd, webUser)
		if !appendLog("git pull", res, err) {
			s.failDeployment(ctx, deploymentID, logBuf.String(), int(time.Since(start).Milliseconds()))
			return
		}
	} else {
		// A fresh clone needs an empty target: leftover files from a
		// previous install make `git clone` refuse to run. Clear the
		// project root first so the user does not have to delete the files
		// by hand through the file manager — but preserve .env and the
		// storage directory across the wipe: they hold secrets and uploaded
		// files that a re-clone cannot restore.
		preserveDir := homeDir + "/.deploy-preserve"
		res, err = s.exec.RunSudo(ctx, "test", "-e", projectRoot)
		if err == nil && res.ExitCode == 0 {
			for _, name := range []string{".env", "storage"} {
				probe, probeErr := s.exec.RunSudo(ctx, "test", "-e", projectRoot+"/"+name)
				if probeErr != nil || probe == nil || probe.ExitCode != 0 {
					continue
				}
				// Copied as the site account: root would follow a symlink
				// planted at .env or storage and read/write its target.
				if _, err := s.exec.RunSudo(ctx, "-u", webUser, "--", "mkdir", "-p", preserveDir); err != nil {
					s.failDeployment(ctx, deploymentID, "prepare deploy preserve dir: "+err.Error(), int(time.Since(start).Milliseconds()))
					return
				}
				if _, err := s.exec.RunSudo(ctx, "-u", webUser, "--", "cp", "-a", "--no-dereference", projectRoot+"/"+name, preserveDir+"/"+name); err != nil {
					s.failDeployment(ctx, deploymentID, "preserve "+name+": "+err.Error(), int(time.Since(start).Milliseconds()))
					return
				}
				appendLog("preserve "+name, nil, nil)
			}
			res, err = s.exec.RunSudo(ctx, "rm", "-rf", projectRoot)
			if !appendLog("clear existing project files", res, err) {
				s.failDeployment(ctx, deploymentID, logBuf.String(), int(time.Since(start).Milliseconds()))
				return
			}
		}
		shellCmd := fmt.Sprintf("%sgit clone %s %s", gitSSHCmd, repo, projectRoot)
		res, err = s.exec.RunSudo(ctx, "su", "-s", "/bin/bash", "-c", shellCmd, webUser)
		if !appendLog("git clone", res, err) {
			s.failDeployment(ctx, deploymentID, logBuf.String(), int(time.Since(start).Milliseconds()))
			return
		}
		shellCmd = fmt.Sprintf("cd %s && git checkout %s", projectRoot, d.Branch)
		res, err = s.exec.RunSudo(ctx, "su", "-s", "/bin/bash", "-c", shellCmd, webUser)
		if !appendLog("git checkout", res, err) {
			s.failDeployment(ctx, deploymentID, logBuf.String(), int(time.Since(start).Milliseconds()))
			return
		}
		// Restore the preserved .env and storage contents into the fresh
		// clone, then drop the staging directory.
		if _, err := s.exec.RunSudo(ctx, "test", "-e", preserveDir); err == nil {
			restored := false
			for _, name := range []string{".env", "storage"} {
				probe, probeErr := s.exec.RunSudo(ctx, "test", "-e", preserveDir+"/"+name)
				if probeErr != nil || probe == nil || probe.ExitCode != 0 {
					continue
				}
				if name == ".env" {
					res, err = s.exec.RunSudo(ctx, "cp", "-a", preserveDir+"/.env", projectRoot+"/.env")
				} else {
					res, err = s.exec.RunSudo(ctx, "cp", "-a", preserveDir+"/storage/.", projectRoot+"/storage/")
				}
				if !appendLog("restore "+name, res, err) {
					s.failDeployment(ctx, deploymentID, logBuf.String(), int(time.Since(start).Milliseconds()))
					return
				}
				restored = true
			}
			_, _ = s.exec.RunSudo(ctx, "rm", "-rf", preserveDir)
			if restored {
				appendLog("restored preserved files", nil, nil)
			}
		}
	}

	// Step 4: Get commit hash (run as web_user to avoid git "dubious
	// ownership" errors on the project root).
	revCmd := fmt.Sprintf("cd %s && git rev-parse --short HEAD", projectRoot)
	res, err = s.exec.RunSudo(ctx, "su", "-s", "/bin/bash", "-c", revCmd, webUser)
	commitHash := ""
	if err == nil && res.ExitCode == 0 {
		commitHash = strings.TrimSpace(res.Stdout)
	}
	appendLog("git rev-parse", res, err)

	// Deploys are a pure clone on purpose: composer install and artisan
	// (migrate/cache) steps are run manually over SSH so the deploy never
	// fails on app-level tooling.

	// Step 7: chown the project root (covers a nested document root) and
	// the document root itself.
	res, err = s.exec.RunSudo(ctx, "chown", "-R", webUser+":"+webUser, projectRoot)
	if !appendLog("chown", res, err) {
		s.failDeployment(ctx, deploymentID, logBuf.String(), int(time.Since(start).Milliseconds()))
		return
	}
	if docRoot != projectRoot {
		res, err = s.exec.RunSudo(ctx, "chown", "-R", webUser+":"+webUser, docRoot)
		if !appendLog("chown document root", res, err) {
			s.failDeployment(ctx, deploymentID, logBuf.String(), int(time.Since(start).Milliseconds()))
			return
		}
	}

	// The clone + chown above recreated the project tree without the nginx
	// group and serving ACLs; re-apply them so the site does not 404
	// ("File not found") after a successful deploy. Logged, not fatal: the
	// code is deployed either way and the diagnose page can repair it.
	if s.serving != nil {
		if err := s.serving.RestoreServingAccess(ctx, d.WebsiteID); err != nil {
			appendLog("restore serving permissions", nil, err)
		}
	}

	// Go apps: build the new checkout and restart the unit before the
	// deployment is marked successful. A failed build leaves the previously
	// deployed binary running but fails the deployment.
	if s.deployHook != nil && appType == "go" {
		if err := s.deployHook.RunDeployHook(ctx, d.WebsiteID, func(line string) {
			logBuf.WriteString(line + "\n")
		}); err != nil {
			logBuf.WriteString("ERROR: app deploy hook: " + err.Error() + "\n")
			s.failDeployment(ctx, deploymentID, logBuf.String(), int(time.Since(start).Milliseconds()))
			return
		}
	}

	// Success — update status, guarded so a deployment the user stopped
	// mid-run keeps its cancelled status instead of being overwritten.
	duration := int(time.Since(start).Milliseconds())
	now = time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.ExecContext(ctx,
		`UPDATE deployments SET status = ?, commit_hash = ?, duration_ms = ?, log = ?, updated_at = ? WHERE id = ? AND status = 'running'`,
		"success", commitHash, duration, logBuf.String(), now, deploymentID,
	)

	// The deploy rewrote the project files: refresh the owning SSH account's
	// ACLs so files created without them (e.g. .env) become accessible again.
	if s.sshAccounts != nil && ownerID != "" {
		syncCtx := context.WithoutCancel(ctx)
		if err := s.sshAccounts.SyncOwnedWebsites(syncCtx, ownerID); err != nil {
			logBuf.WriteString("ERROR: ssh access resync: " + err.Error() + "\n")
			_, _ = s.db.ExecContext(ctx,
				`UPDATE deployments SET log = ?, updated_at = ? WHERE id = ? AND status = 'success'`,
				logBuf.String(), time.Now().UTC().Format(time.RFC3339), deploymentID)
		}
	}
}

// CancelDeployment marks a pending deployment as cancelled so the worker
// skips it, and stops a running deployment via its registered cancel func.
func (s *Service) CancelDeployment(ctx context.Context, id string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := s.db.ExecContext(ctx,
		`UPDATE deployments SET status = 'cancelled', log = '', updated_at = ? WHERE id = ? AND status IN ('pending', 'running')`,
		now, id)
	if err != nil {
		return fmt.Errorf("cancel deployment: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		if _, getErr := s.GetDeployment(ctx, id); getErr != nil {
			return model.ErrNotFound
		}
		return model.NewValidationError("only pending or running deployments can be cancelled")
	}
	s.mu.Lock()
	cancel := s.runners[id]
	delete(s.runners, id)
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// failDeployment marks a deployment as failed with the collected log output.
// DeleteDeployment removes a deployment record from the history. Running
// deployments are protected so the worker can always close them out.
func (s *Service) DeleteDeployment(ctx context.Context, id string) error {
	d, err := s.GetDeployment(ctx, id)
	if err != nil {
		return err
	}
	if d.Status == "running" {
		return model.NewValidationError("a running deployment cannot be deleted; cancel pending ones or wait for it to finish")
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM deployments WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete deployment: %w", err)
	}
	return nil
}

// failDeployment marks a deployment as failed with the collected log output.
// The update is guarded by status so a deployment the user cancelled or
// stopped mid-run is not overwritten.
func (s *Service) failDeployment(ctx context.Context, id, log string, durationMs int) {
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.ExecContext(ctx,
		`UPDATE deployments SET status = ?, duration_ms = ?, log = ?, updated_at = ? WHERE id = ? AND status IN ('pending', 'running')`,
		"failed", durationMs, log, now, id,
	)
}

// GetDeployment returns a single deployment by ID.
func (s *Service) GetDeployment(ctx context.Context, id string) (model.Deployment, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, website_id, commit_hash, repo, branch, status, duration_ms, log, created_at, updated_at
		 FROM deployments WHERE id = ?`, id,
	)
	d, err := scanDeployment(row)
	if err == sql.ErrNoRows {
		return model.Deployment{}, model.ErrNotFound
	}
	if err != nil {
		return model.Deployment{}, fmt.Errorf("get deployment: %w", err)
	}
	return d, nil
}

// ListByWebsite returns all deployments for a website, newest first.
func (s *Service) ListByWebsite(ctx context.Context, websiteID string) ([]model.Deployment, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, website_id, commit_hash, repo, branch, status, duration_ms, log, created_at, updated_at
		 FROM deployments WHERE website_id = ? ORDER BY created_at DESC`, websiteID,
	)
	if err != nil {
		return nil, fmt.Errorf("list deployments: %w", err)
	}
	defer rows.Close()

	var deployments []model.Deployment
	for rows.Next() {
		var d model.Deployment
		var commitHash, log sql.NullString
		var durationMs sql.NullInt64
		var createdStr, updatedStr string

		if err := rows.Scan(
			&d.ID, &d.WebsiteID, &commitHash, &d.Repo, &d.Branch, &d.Status,
			&durationMs, &log, &createdStr, &updatedStr,
		); err != nil {
			return nil, fmt.Errorf("scan deployment: %w", err)
		}

		d.CommitHash = commitHash.String
		d.Log = log.String
		d.DurationMs = int(durationMs.Int64)
		d.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)
		d.UpdatedAt, _ = time.Parse(time.RFC3339, updatedStr)

		deployments = append(deployments, d)
	}

	return deployments, rows.Err()
}

// scanner is satisfied by both *sql.Row and *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

// scanDeployment scans a deployment row handling nullable columns.
func scanDeployment(s scanner) (model.Deployment, error) {
	var d model.Deployment
	var commitHash, log sql.NullString
	var durationMs sql.NullInt64
	var createdStr, updatedStr string

	err := s.Scan(
		&d.ID, &d.WebsiteID, &commitHash, &d.Repo, &d.Branch, &d.Status,
		&durationMs, &log, &createdStr, &updatedStr,
	)
	if err != nil {
		return model.Deployment{}, err
	}

	d.CommitHash = commitHash.String
	d.Log = log.String
	d.DurationMs = int(durationMs.Int64)
	d.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)
	d.UpdatedAt, _ = time.Parse(time.RFC3339, updatedStr)

	return d, nil
}

// RedactRepo strips credentials from a repository URL before it leaves the
// server: https://user:token@host/... becomes https://host/... . SSH
// remotes (git@host:org/repo.git) carry no secret and are returned as is.
func RedactRepo(repo string) string {
	u, err := url.Parse(repo)
	if err != nil || u.Scheme == "" || u.Host == "" || u.User == nil {
		return repo
	}
	if u.Scheme == "ssh" {
		u.User = url.User(u.User.Username())
		return u.String()
	}
	u.User = nil
	return u.String()
}

// redactForClient prepares a deployment for an API response: no repository
// credentials, and no pre-run repo marker in the log.
func redactForClient(d model.Deployment) model.Deployment {
	d.Repo = RedactRepo(d.Repo)
	if strings.HasPrefix(d.Log, "repo=") {
		d.Log = ""
	}
	return d
}
