package sshaccount

import (
	"context"
	"strings"
	"testing"

	"github.com/mohammadirham37/jenderal_panel/internal/audit"
	"github.com/mohammadirham37/jenderal_panel/internal/executor"
)

// failingTeeExecutor accepts the key but cannot write authorized_keys.
type failingTeeExecutor struct{ fakeSSHExecutor }

func (f *failingTeeExecutor) Run(ctx context.Context, name string, args ...string) (*executor.Result, error) {
	if name == "ssh-keygen" {
		return &executor.Result{Stdout: "256 SHA256:abc test (ED25519)\n"}, nil
	}
	return f.fakeSSHExecutor.Run(ctx, name, args...)
}

func (f *failingTeeExecutor) RunSudoWithInput(ctx context.Context, input, name string, args ...string) (*executor.Result, error) {
	return nil, errFakeTee
}

var errFakeTee = &fakeError{"tee: /home/admin/.ssh/authorized_keys.new: Permission denied"}

type fakeError struct{ msg string }

func (e *fakeError) Error() string { return e.msg }

func ranCommand(f *fakeSSHExecutor, name string) bool {
	for _, call := range f.calls {
		if call[0] == name {
			return true
		}
	}
	return false
}

func renameTestUser(t *testing.T, svc *Service, username string) {
	t.Helper()
	if _, err := svc.db.Exec(`UPDATE users SET username = ? WHERE id = 'u-admin'`, username); err != nil {
		t.Fatal(err)
	}
}

func TestProtectedAccountsAreNeverAdopted(t *testing.T) {
	cases := []struct {
		name, username, passwd, groups, want string
	}{
		{"panel service account", "jenderal", "jenderal:x:998:998::/home/jenderal:/usr/sbin/nologin", "", "reserved"},
		{"root", "root", "root:x:0:0:root:/root:/bin/bash", "", "reserved"},
		{"system daemon", "postgres", "postgres:x:114:120::/var/lib/postgresql:/bin/bash", "", "system account"},
		{"home outside /home/<name>", "deploy", "deploy:x:1005:1005::/srv/deploy:/bin/bash", "", "home outside"},
		{"cloud image sudo user", "ubuntu", "ubuntu:x:1000:1000::/home/ubuntu:/bin/bash", "ubuntu adm sudo", "member of adm"},
		{"docker group (root equivalent)", "ops", "ops:x:1003:1003::/home/ops:/bin/bash", "ops docker", "member of docker"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeSSHExecutor{passwd: tc.passwd, groups: tc.groups}
			svc := NewService(setupSSHTestDB(t), fake, audit.NewService(setupSSHTestDB(t)))
			renameTestUser(t, svc, tc.username)

			err := svc.Provision(context.Background(), "u-admin")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Provision() error = %v, want it to mention %q", err, tc.want)
			}
			if _, err := svc.AddKey(context.Background(), "u-admin", "laptop", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIA test"); err == nil {
				t.Fatal("AddKey() accepted a key for a protected account")
			}
			if err := svc.Resume(context.Background(), "u-admin"); err == nil {
				t.Fatal("Resume() gave a protected account a login shell")
			}
			if err := svc.SetPassword(context.Background(), "u-admin", "secret"); err != nil {
				t.Fatalf("SetPassword() = %v, want a silent skip", err)
			}
			if err := svc.Lock(context.Background(), "u-admin"); err != nil {
				t.Fatalf("Lock() = %v, want a silent skip", err)
			}
			if err := svc.Delete(context.Background(), "u-admin"); err != nil {
				t.Fatalf("Delete() = %v", err)
			}
			for _, cmd := range []string{"useradd", "usermod", "userdel", "chpasswd", "mkdir"} {
				if ranCommand(fake, cmd) {
					t.Errorf("%s ran against the protected account %q", cmd, tc.username)
				}
			}
			if fake.chpasswdN != 0 || len(fake.teeWrites) != 0 {
				t.Errorf("wrote to the protected account: chpasswd=%d tee=%v", fake.chpasswdN, fake.teeWrites)
			}
		})
	}
}

func TestPanelCreatedAccountsStayManageable(t *testing.T) {
	fake := &fakeSSHExecutor{passwd: "dev:x:1002:1002::/home/dev:/bin/bash", groups: "dev web_shop_example_com"}
	svc := NewService(setupSSHTestDB(t), fake, audit.NewService(setupSSHTestDB(t)))
	if err := svc.CheckUsername(context.Background(), "dev"); err != nil {
		t.Fatalf("CheckUsername(dev) = %v", err)
	}
	fresh := NewService(setupSSHTestDB(t), &fakeSSHExecutor{}, nil)
	if err := fresh.CheckUsername(context.Background(), "newuser"); err != nil {
		t.Fatalf("CheckUsername(newuser) = %v", err)
	}
}

func TestAddKeyDoesNotKeepAKeyItCouldNotInstall(t *testing.T) {
	db := setupSSHTestDB(t)
	fake := &failingTeeExecutor{fakeSSHExecutor{exists: true}}
	svc := NewService(db, fake, audit.NewService(setupSSHTestDB(t)))
	if _, err := db.Exec(`UPDATE users SET ssh_enabled = 1 WHERE id = 'u-admin'`); err != nil {
		t.Fatal(err)
	}
	_, err := svc.AddKey(context.Background(), "u-admin", "laptop", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIA test")
	if err == nil || !strings.Contains(err.Error(), "could not add the SSH key") {
		t.Fatalf("AddKey() error = %v, want the visible reason", err)
	}
	var stored int
	if err := db.QueryRow(`SELECT COUNT(*) FROM user_ssh_keys`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != 0 {
		t.Fatalf("%d keys stored after a failed install", stored)
	}
}
