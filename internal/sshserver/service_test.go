package sshserver

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/mohammadirham37/jenderal_panel/internal/executor"
)

func setupTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	schema := `
	CREATE TABLE websites (
		id           TEXT PRIMARY KEY,
		octane_port  INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE nodejs_apps (
		id   TEXT PRIMARY KEY,
		port INTEGER NOT NULL DEFAULT 0
	);
	CREATE TABLE settings (
		key        TEXT PRIMARY KEY,
		value      TEXT NOT NULL,
		updated_at TEXT NOT NULL
	);
	`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func newTestService(t *testing.T, exec executor.CommandExecutor) *Service {
	t.Helper()
	return NewService(setupTestDB(t), exec, nil, 8443)
}

func TestCurrentPortParsesSshdTOutput(t *testing.T) {
	var calls []string
	svc := newTestService(t, &executor.MockExecutor{RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		calls = append(calls, name)
		if name == "mkdir" {
			return &executor.Result{ExitCode: 0}, nil // ensure /run/sshd
		}
		if name != "sshd" || args[0] != "-T" {
			t.Fatalf("expected sshd -T, got %s %v", name, args)
		}
		out := "port 2222\naddressfamily any\nlistenaddress 0.0.0.0:22\n"
		return &executor.Result{ExitCode: 0, Stdout: out}, nil
	}})

	port, err := svc.CurrentPort(context.Background())
	if err != nil {
		t.Fatalf("CurrentPort: %v", err)
	}
	if port != 2222 {
		t.Errorf("CurrentPort = %d, want 2222", port)
	}
	// The privilege separation directory must be ensured before sshd runs:
	// sshd fails outright when /run/sshd is missing.
	if len(calls) != 2 || calls[0] != "mkdir" || calls[1] != "sshd" {
		t.Fatalf("expected mkdir before sshd -T, got %v", calls)
	}
}

func TestValidatePortRejectsUnsafeChoices(t *testing.T) {
	db := setupTestDB(t)
	if _, err := db.Exec(`INSERT INTO websites (id, octane_port) VALUES ('w1', 8100)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO nodejs_apps (id, port) VALUES ('app1', 3000)`); err != nil {
		t.Fatal(err)
	}
	svc := &Service{db: db, panelPort: 8443}

	cases := map[int]bool{
		0:     false,
		22:    false, // current port
		8443:  false, // panel port
		8100:  false, // octane port
		3000:  false, // node app port
		2222:  true,
		65535: true,
		65536: false,
	}
	for port, want := range cases {
		err := svc.validatePort(context.Background(), port, 22)
		if (err == nil) != want {
			t.Errorf("validatePort(%d) error = %v, want valid=%v", port, err, want)
		}
	}
}

func TestPendingChangePersistence(t *testing.T) {
	ctx := context.Background()
	svc := newTestService(t, &executor.MockExecutor{RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
		t.Fatalf("unexpected sudo call: %s %v", name, args)
		return nil, nil
	}})

	if _, _, pending, err := svc.pendingChange(ctx); err != nil || pending {
		t.Fatalf("expected no pending change, got pending=%v err=%v", pending, err)
	}
	if err := svc.savePendingChange(ctx, 22, 2222); err != nil {
		t.Fatalf("savePendingChange: %v", err)
	}
	oldPort, newPort, pending, err := svc.pendingChange(ctx)
	if err != nil || !pending {
		t.Fatalf("expected pending change, got pending=%v err=%v", pending, err)
	}
	if oldPort != 22 || newPort != 2222 {
		t.Errorf("pending change = %d->%d, want 22->2222", oldPort, newPort)
	}
	if err := svc.clearPendingChange(ctx); err != nil {
		t.Fatalf("clearPendingChange: %v", err)
	}
	if _, _, pending, _ := svc.pendingChange(ctx); pending {
		t.Error("pending change should be cleared")
	}
}

func TestInstallDropInContentIsTwoPhase(t *testing.T) {
	var written string
	svc := newTestService(t, &executor.MockExecutor{
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			switch name {
			case "mkdir", "mv":
				return &executor.Result{ExitCode: 0}, nil
			default:
				t.Fatalf("unexpected sudo command %s %v", name, args)
				return nil, nil
			}
		},
		RunSudoWithInputFunc: func(ctx context.Context, input, name string, args ...string) (*executor.Result, error) {
			written = input
			return &executor.Result{ExitCode: 0}, nil
		},
	})

	if err := svc.writeDropIn(context.Background(), "Port 22\nPort 2222\n"); err != nil {
		t.Fatalf("writeDropIn: %v", err)
	}
	if !strings.Contains(written, "Port 22\n") || !strings.Contains(written, "Port 2222\n") {
		t.Errorf("drop-in = %q, want both ports during phase one", written)
	}
}

func TestParseListeningPorts(t *testing.T) {
	out := "LISTEN 0 4096 0.0.0.0:22 0.0.0.0:*\nLISTEN 0 4096 [::]:22 [::]:*\nLISTEN 0 511 *:8443 *:*\nLISTEN 0 4096 127.0.0.53%lo:53 0.0.0.0:*\n"
	got := parseListeningPorts(out)
	if len(got) != 3 || got[0] != 22 || got[1] != 8443 || got[2] != 53 {
		t.Fatalf("ports = %v", got)
	}
}

// sshMock simulates Ubuntu's socket-activated ssh: the socket listens on
// the ports of the drop-in only after daemon-reload + restart ssh.socket.
type sshMock struct {
	socket    bool
	dropIn    string
	applied   string // ports the socket listens on
	reloaded  bool
	calls     []string
	listening func(applied string) string
}

func (m *sshMock) exec() *executor.MockExecutor {
	return &executor.MockExecutor{
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			line := strings.TrimSpace(name + " " + strings.Join(args, " "))
			m.calls = append(m.calls, line)
			switch {
			case line == "systemctl is-active --quiet ssh.socket":
				if m.socket {
					return &executor.Result{}, nil
				}
				return &executor.Result{ExitCode: 3}, nil
			case line == "systemctl daemon-reload":
				m.reloaded = true
			case line == "systemctl restart ssh.socket":
				if m.reloaded {
					m.applied = m.dropIn
				}
			case line == "systemctl restart ssh.service":
				if !m.socket {
					m.applied = m.dropIn
				}
			case name == "mv":
				return &executor.Result{}, nil
			case name == "ss":
				return &executor.Result{Stdout: m.listening(m.applied)}, nil
			case name == "sshd" && len(args) > 0 && args[0] == "-T":
				return &executor.Result{Stdout: "port 22\n"}, nil
			}
			return &executor.Result{}, nil
		},
		RunSudoWithInputFunc: func(ctx context.Context, input, name string, args ...string) (*executor.Result, error) {
			m.dropIn = input
			return &executor.Result{}, nil
		},
	}
}

func listenOn(applied string) string {
	var b strings.Builder
	for _, line := range strings.Split(applied, "\n") {
		if p := strings.TrimPrefix(line, "Port "); p != line {
			b.WriteString("LISTEN 0 4096 0.0.0.0:" + p + " 0.0.0.0:*\n")
		}
	}
	return b.String()
}

func TestBeginChangeReloadsTheSSHSocket(t *testing.T) {
	m := &sshMock{socket: true, applied: "Port 22\n", listening: listenOn}
	svc := newTestService(t, m.exec())
	svc.listenWait = 0
	if err := svc.BeginChange(context.Background(), 2219); err != nil {
		t.Fatalf("BeginChange: %v\ncalls: %v", err, m.calls)
	}
	if !strings.Contains(m.applied, "Port 2219") {
		t.Fatalf("socket still on %q; calls: %v", m.applied, m.calls)
	}
}

// When the new port never binds, finalize must not drop the old port.
func TestFinalizeKeepsOldPortWhenNewPortIsNotListening(t *testing.T) {
	m := &sshMock{socket: true, applied: "Port 22\n", listening: func(string) string {
		return "LISTEN 0 4096 0.0.0.0:22 0.0.0.0:*\n"
	}}
	svc := newTestService(t, m.exec())
	svc.listenWait = 0
	if err := svc.savePendingChange(context.Background(), 22, 2219); err != nil {
		t.Fatal(err)
	}
	if err := svc.Finalize(context.Background()); err == nil {
		t.Fatal("finalize succeeded although 2219 is not listening")
	}
	for _, c := range m.calls {
		if strings.HasPrefix(c, "ufw delete allow 22/tcp") {
			t.Fatalf("old port firewall rule removed: %v", m.calls)
		}
	}
	if !strings.Contains(m.dropIn, "Port 22\n") || !strings.Contains(m.dropIn, "Port 2219\n") {
		t.Fatalf("drop-in = %q, want both ports kept", m.dropIn)
	}
	if _, _, pending, _ := svc.pendingChange(context.Background()); !pending {
		t.Fatal("pending change cleared")
	}
}
