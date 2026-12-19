package website

import (
	"context"
	"errors"
	"testing"

	"github.com/mohammadirham37/jenderal_panel/internal/executor"
	"github.com/mohammadirham37/jenderal_panel/internal/model"
)

func TestTransferOwnershipMovesTheSiteBackups(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-transfer", "shop.example.com", "php", "8.3", "active")
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS users (id TEXT PRIMARY KEY, email TEXT, username TEXT);
		INSERT INTO users (id, email, username) VALUES ('old-owner', 'old@example.com', 'old'), ('new-owner', 'new@example.com', 'new');
		UPDATE websites SET created_by = 'old-owner' WHERE id = 'ws-transfer';
		CREATE TABLE backups (id TEXT, type TEXT, target TEXT, created_by TEXT);
		CREATE TABLE backup_schedules (id TEXT, type TEXT, target TEXT, created_by TEXT, updated_at TEXT);
		INSERT INTO backups VALUES ('b-site', 'website', 'shop.example.com', 'old-owner'),
			('b-other', 'website', 'other.example.com', 'old-owner'),
			('b-db', 'database', 'shop.example.com', 'old-owner');
		INSERT INTO backup_schedules VALUES ('s-site', 'website', 'shop.example.com', 'old-owner', ''),
			('s-other', 'website', 'other.example.com', 'old-owner', '');`); err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, &executor.MockExecutor{}, nil)

	w, err := svc.TransferOwnership(context.Background(), "ws-transfer", "new-owner")
	if err != nil {
		t.Fatalf("TransferOwnership() error = %v", err)
	}
	if w.CreatedBy != "new-owner" {
		t.Fatalf("created_by = %q", w.CreatedBy)
	}
	for _, c := range []struct{ table, id, want string }{
		{"backups", "b-site", "new-owner"},
		{"backups", "b-other", "old-owner"},
		{"backups", "b-db", "old-owner"},
		{"backup_schedules", "s-site", "new-owner"},
		{"backup_schedules", "s-other", "old-owner"},
	} {
		var got string
		if err := db.QueryRow(`SELECT created_by FROM `+c.table+` WHERE id = ?`, c.id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != c.want {
			t.Errorf("%s %s created_by = %q, want %q", c.table, c.id, got, c.want)
		}
	}
}

func TestTransferOwnershipRejectsUnknownUser(t *testing.T) {
	db := setupTestDB(t)
	defer db.Close()
	insertTestWebsite(t, db, "ws-transfer-x", "x.example.com", "static", "", "active")
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS users (id TEXT PRIMARY KEY, email TEXT, username TEXT)`); err != nil {
		t.Fatal(err)
	}
	svc := NewService(db, &executor.MockExecutor{}, nil)
	_, err := svc.TransferOwnership(context.Background(), "ws-transfer-x", "ghost")
	var domainErr *model.DomainError
	if !errors.As(err, &domainErr) || domainErr.Code != "VALIDATION_ERROR" {
		t.Fatalf("err = %v, want a validation error", err)
	}
}
