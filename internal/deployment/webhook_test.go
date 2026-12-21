package deployment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

const testSecret = "s3cret-webhook-value"

func newWebhookSite(t *testing.T) (*Service, string) {
	t.Helper()
	db := setupTestDB(t)
	svc := NewService(db, newMockExecutor(), audit.NewService(db))
	id := insertWebsite(t, db, "hook.example.com", "web_hook", "/home/web_hook/app")
	if _, err := db.Exec(`UPDATE websites SET git_repo = 'https://github.com/acme/app.git', git_branch = 'main', deploy_webhook_secret = ? WHERE id = ?`, testSecret, id); err != nil {
		t.Fatal(err)
	}
	return svc, id
}

func sign(body []byte) string {
	mac := hmac.New(sha256.New, []byte(testSecret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestWebhookAcceptsTokenAndSignature(t *testing.T) {
	svc, id := newWebhookSite(t)
	ctx := context.Background()
	push := []byte(`{"ref":"refs/heads/main"}`)
	for name, a := range map[string]WebhookAuth{
		"token (X-Deploy-Token / Bearer / X-Gitlab-Token)": {Token: testSecret, Body: push},
		"GitHub/Gitea HMAC signature":                      {Signature: sign(push), Body: push},
		"Gitea signature without prefix":                   {Signature: sign(push)[len("sha256="):], Body: push},
	} {
		res, err := svc.WebhookDeploy(ctx, id, a)
		if err != nil || res.Status != "deploying" || res.Deployment == nil {
			t.Errorf("%s: result %+v, err %v", name, res, err)
		}
	}
}

func TestWebhookRejectsBadCredentials(t *testing.T) {
	svc, id := newWebhookSite(t)
	ctx := context.Background()
	push := []byte(`{"ref":"refs/heads/main"}`)
	for name, a := range map[string]WebhookAuth{
		"no credentials":          {Body: push},
		"wrong token":             {Token: "nope", Body: push},
		"signature of other body": {Signature: sign([]byte(`{}`)), Body: push},
		"garbage signature":       {Signature: "sha256=zz", Body: push},
	} {
		if _, err := svc.WebhookDeploy(ctx, id, a); !errors.Is(err, model.ErrForbidden) {
			t.Errorf("%s: want forbidden, got %v", name, err)
		}
	}
	if _, err := svc.WebhookDeploy(ctx, "missing-site", WebhookAuth{Token: testSecret}); !errors.Is(err, model.ErrForbidden) {
		t.Errorf("unknown site: want forbidden, got %v", err)
	}
}

func TestWebhookPingAndOtherBranches(t *testing.T) {
	svc, id := newWebhookSite(t)
	ctx := context.Background()
	ping := []byte(`{"zen":"hi"}`)
	if res, err := svc.WebhookDeploy(ctx, id, WebhookAuth{Event: "ping", Signature: sign(ping), Body: ping}); err != nil || res.Status != "pong" {
		t.Errorf("ping: %+v %v", res, err)
	}
	// Bitbucket Cloud: push.changes[].new instead of a top-level ref.
	bbMain := []byte(`{"push":{"changes":[{"new":{"type":"branch","name":"main"}}]}}`)
	if res, err := svc.WebhookDeploy(ctx, id, WebhookAuth{Signature: sign(bbMain), Body: bbMain}); err != nil || res.Status != "deploying" {
		t.Errorf("bitbucket main: %+v %v", res, err)
	}
	bbDev := []byte(`{"push":{"changes":[{"new":{"type":"branch","name":"develop"}}]}}`)
	if res, err := svc.WebhookDeploy(ctx, id, WebhookAuth{Signature: sign(bbDev), Body: bbDev}); err != nil || res.Status != "ignored" {
		t.Errorf("bitbucket develop: %+v %v", res, err)
	}
	for _, ref := range []string{"refs/heads/develop", "refs/tags/v1.0.0"} {
		body := []byte(`{"ref":"` + ref + `"}`)
		res, err := svc.WebhookDeploy(ctx, id, WebhookAuth{Signature: sign(body), Body: body})
		if err != nil || res.Status != "ignored" || res.Deployment != nil {
			t.Errorf("%s: %+v %v", ref, res, err)
		}
	}
}
