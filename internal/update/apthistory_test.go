package update

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mohammadirham37/jenderal_panel/internal/executor"
)

const sampleAptHistory = `
Start-Date: 2026-12-10  08:00:01
Commandline: /usr/bin/unattended-upgrade
Upgrade: libssl3t64:amd64 (3.0.13-0ubuntu3.4, 3.0.13-0ubuntu3.5), openssl:amd64 (3.0.13-0ubuntu3.4, 3.0.13-0ubuntu3.5)
End-Date: 2026-12-10  08:00:20

Start-Date: 2026-12-18  10:01:02
Commandline: apt-get upgrade -y --with-new-pkgs -o Dpkg::Lock::Timeout=120 -o Dpkg::Options::=--force-confdef -o Dpkg::Options::=--force-confold
Install: linux-image-6.8.0-60-generic:amd64 (6.8.0-60.63, automatic)
Upgrade: curl:amd64 (8.5.0-2ubuntu10.5, 8.5.0-2ubuntu10.6), libc6:amd64 (2.39-0ubuntu8.4, 2.39-0ubuntu8.5), base-files:amd64 (13ubuntu10.1, 13ubuntu10.2)
End-Date: 2026-12-18  10:03:40

Start-Date: 2026-12-19  09:00:00
Commandline: apt-get install -y php8.4-fpm
Requested-By: ubuntu (1000)
Install: php8.4-fpm:amd64 (8.4.1-1)
End-Date: 2026-12-19  09:00:30
`

func TestParseLastAptUpgradeSkipsInstallOnlyEntries(t *testing.T) {
	last, ok := parseLastAptUpgrade(sampleAptHistory, time.UTC)
	if !ok {
		t.Fatal("no upgrade found")
	}
	if last.StartedAt != "2026-12-18T10:01:02Z" || last.EndedAt != "2026-12-18T10:03:40Z" {
		t.Fatalf("times = %q .. %q", last.StartedAt, last.EndedAt)
	}
	if last.Source != "panel" {
		t.Fatalf("source = %q, want panel", last.Source)
	}
	if last.Count != 3 || strings.Join(last.Packages, ",") != "base-files,curl,libc6" {
		t.Fatalf("count = %d packages = %v", last.Count, last.Packages)
	}
}

func TestParseLastAptUpgradeRecognisesUnattendedUpgrades(t *testing.T) {
	history := strings.SplitN(sampleAptHistory, "Start-Date: 2026-12-18", 2)[0]
	last, ok := parseLastAptUpgrade(history, time.UTC)
	if !ok || last.Source != "unattended" || last.Count != 2 {
		t.Fatalf("last = %+v ok = %v", last, ok)
	}
}

func TestParseLastAptUpgradeWithoutUpgrades(t *testing.T) {
	if _, ok := parseLastAptUpgrade("Start-Date: 2026-12-19  09:00:00\nInstall: x:amd64 (1)\n", time.UTC); ok {
		t.Fatal("an install-only history has no upgrade")
	}
}

func TestAptLastUpgradeFallsBackToTheRotatedLog(t *testing.T) {
	mock := &executor.MockExecutor{
		RunSudoFunc: func(ctx context.Context, name string, args ...string) (*executor.Result, error) {
			if name == "zcat" {
				return &executor.Result{Stdout: sampleAptHistory}, nil
			}
			return &executor.Result{Stdout: "Start-Date: 2026-12-19  09:00:00\nInstall: x:amd64 (1)\n"}, nil
		},
	}
	svc := NewService(mock, "0.1.0", nil)
	last, err := svc.AptLastUpgrade(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !last.Found || last.Count != 3 {
		t.Fatalf("last = %+v", last)
	}
}

func TestAptUpgradeRefreshesTheIndexFirst(t *testing.T) {
	svc, runner, invoked := capturingApt(t)
	taskID, err := svc.AptUpgrade()
	if err != nil {
		t.Fatal(err)
	}
	waitForTask(t, runner, taskID)
	joined := strings.Join(invoked(), " ")
	update := strings.Index(joined, "'apt-get' 'update'")
	upgrade := strings.Index(joined, "'apt-get' 'upgrade'")
	if update < 0 || upgrade < 0 || update > upgrade {
		t.Fatalf("apt-get update must run before apt-get upgrade: %s", joined)
	}
}
