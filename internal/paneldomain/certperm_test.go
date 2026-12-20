package paneldomain

import (
	"context"
	"database/sql"
	"io/fs"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/mohammadirham37/jenderal_panel/internal/executor"
)

const testDomain = "panel.example.com"

// fakeHost records sudo calls and serves file contents for `cat`/`tee`.
type fakeHost struct {
	mu     sync.Mutex
	files  map[string]string
	calls  []string
	chmods map[string]string
}

func newFakeHost() *fakeHost {
	return &fakeHost{files: map[string]string{}, chmods: map[string]string{}}
}

func (h *fakeHost) executor() *executor.MockExecutor {
	ok := &executor.Result{}
	return &executor.MockExecutor{
		RunSudoFunc: func(_ context.Context, name string, args ...string) (*executor.Result, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.calls = append(h.calls, name+" "+strings.Join(args, " "))
			switch name {
			case "cat":
				content, found := h.files[args[0]]
				if !found {
					return &executor.Result{ExitCode: 1, Stderr: "No such file"}, nil
				}
				return &executor.Result{Stdout: content}, nil
			case "chmod":
				h.chmods[args[1]] = args[0]
			}
			return ok, nil
		},
		RunSudoWithInputFunc: func(_ context.Context, input, name string, args ...string) (*executor.Result, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.calls = append(h.calls, name+" "+strings.Join(args, " "))
			if name == "tee" {
				h.files[args[0]] = input
			}
			return ok, nil
		},
	}
}

func newTestService(t *testing.T, h *fakeHost) *Service {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	for k, v := range map[string]string{settingDomain: testDomain, settingEnabled: "1", settingEmail: "a@example.com"} {
		if _, err := db.Exec(`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)`, k, v, now); err != nil {
			t.Fatal(err)
		}
	}
	return NewService(db, h.executor(), nil)
}

func permErr(path string) error {
	return &fs.PathError{Op: "stat", Path: path, Err: fs.ErrPermission}
}

// An install whose certificate directory is still root-only 0700 (and stays
// unreadable even after the repair attempt) must keep its HTTPS vhost.
func TestRefreshVhostNeverDowngradesTLSOnPermissionError(t *testing.T) {
	h := newFakeHost()
	s := newTestService(t, h)
	tlsVhost := renderTLSVhost(testDomain, s.upstreamURL(), certFile, keyFile, acmeWebroot, defaultBodySize) + "\n# stale\n"
	h.files[vhostAvailablePath(testDomain)] = tlsVhost
	s.statFile = func(p string) (os.FileInfo, error) { return nil, permErr(p) }

	s.refreshVhost(context.Background())

	if got := h.files[vhostAvailablePath(testDomain)]; got != tlsVhost {
		t.Fatalf("vhost was rewritten despite unreadable certificate:\n%s", got)
	}
	for _, c := range h.calls {
		if strings.HasPrefix(c, "tee ") || strings.HasPrefix(c, "systemctl reload") {
			t.Errorf("unexpected call %q", c)
		}
	}
}

// A permission error triggers the self-healing chmod; once the certificate
// is readable the vhost refresh keeps (renders) TLS.
func TestRefreshVhostHealsLegacyPermissionsAndKeepsTLS(t *testing.T) {
	h := newFakeHost()
	s := newTestService(t, h)
	h.files[vhostAvailablePath(testDomain)] = "# stale vhost\n"
	healed := false
	s.statFile = func(p string) (os.FileInfo, error) {
		h.mu.Lock()
		healed = h.chmods[certDir] == "0755" && h.chmods[certFile] == "0644"
		h.mu.Unlock()
		if !healed {
			return nil, permErr(p)
		}
		return nil, nil
	}

	s.refreshVhost(context.Background())

	if !healed {
		t.Fatal("legacy permissions were not repaired")
	}
	got := h.files[vhostAvailablePath(testDomain)]
	if !strings.Contains(got, "listen 443 ssl") {
		t.Fatalf("refreshed vhost lost TLS:\n%s", got)
	}
}

// Only a genuinely missing certificate renders the HTTP-only vhost.
func TestRefreshVhostHTTPOnlyWhenCertMissing(t *testing.T) {
	h := newFakeHost()
	s := newTestService(t, h)
	h.files[vhostAvailablePath(testDomain)] = "# stale vhost\n"
	s.statFile = func(p string) (os.FileInfo, error) {
		return nil, &fs.PathError{Op: "stat", Path: p, Err: fs.ErrNotExist}
	}

	s.refreshVhost(context.Background())

	got := h.files[vhostAvailablePath(testDomain)]
	if strings.Contains(got, "listen 443") || !strings.Contains(got, "listen 80") {
		t.Fatalf("expected HTTP-only vhost, got:\n%s", got)
	}
	if len(h.chmods) != 0 {
		t.Errorf("missing certificate must not trigger chmod, got %v", h.chmods)
	}
}

// setup() and Renew() install certificates through installCertificate,
// which must leave the directory 0755, the certificate 0644 and the key 0600.
func TestInstallCertificateAppliesPermissions(t *testing.T) {
	h := newFakeHost()
	s := newTestService(t, h)

	if err := s.installCertificate(context.Background(), []byte("CERT"), []byte("KEY")); err != nil {
		t.Fatal(err)
	}
	if h.files[certFile] != "CERT" || h.files[keyFile] != "KEY" {
		t.Fatalf("certificate files not written: %v", h.files)
	}
	want := map[string]string{certDir: "0755", certFile: "0644", keyFile: "0600"}
	for path, mode := range want {
		if h.chmods[path] != mode {
			t.Errorf("chmod %s = %q, want %q", path, h.chmods[path], mode)
		}
	}
	// The key must be restricted after it is written, never before.
	lastTee, keyChmod := -1, -1
	for i, c := range h.calls {
		if c == "tee "+keyFile {
			lastTee = i
		}
		if c == "chmod 0600 "+keyFile {
			keyChmod = i
		}
	}
	if keyChmod < lastTee {
		t.Errorf("key chmod (%d) ran before the key was written (%d)", keyChmod, lastTee)
	}
}

// Status reads the certificate expiry after repairing legacy permissions.
func TestReadCertHealsPermissionError(t *testing.T) {
	h := newFakeHost()
	s := newTestService(t, h)
	s.readFile = func(p string) ([]byte, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.chmods[certFile] != "0644" {
			return nil, permErr(p)
		}
		return []byte("PEM"), nil
	}
	data, err := s.readCert(context.Background())
	if err != nil || string(data) != "PEM" {
		t.Fatalf("readCert = %q, %v", data, err)
	}
}
