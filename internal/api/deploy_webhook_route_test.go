package api

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/database"
	"github.com/mohammadirham37/jenderal_panel/internal/deployment"
)

// The git host calls the deploy webhook without a panel session: the public
// POST must reach the handler (403 for a bad token, not 401), while the PUT
// that configures it on the same path still requires a session.
func TestDeployWebhookIsPublicButConfigurationIsNot(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	auditSvc := audit.NewService(db)
	router := NewRouter(Dependencies{
		AuditSvc:      auditSvc,
		DeploymentSvc: deployment.NewService(db, nil, auditSvc),
	})

	req := httptest.NewRequest(http.MethodPost, "/api/v1/websites/01TESTSITE/deploy-webhook", strings.NewReader(`{}`))
	req.Header.Set("X-Deploy-Token", "wrong")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("public webhook: status %d, want 403 (body %s)", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPut, "/api/v1/websites/01TESTSITE/deploy-webhook", strings.NewReader(`{}`))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("configure webhook without session: status %d, want 401", rec.Code)
	}
}
