package kopia

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vadimzharov/pdbackup/internal/config"
)

func TestCommandTimeout(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "kopia"), []byte("#!/bin/sh\nsleep 30 &\nwait\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r := New(&config.Config{KopiaTimeout: 100 * time.Millisecond})
	start := time.Now()
	_, err := r.runCapture([]string{"test"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout, got %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("timed out process did not exit promptly")
	}
}

func TestCredentialsStayOutOfArguments(t *testing.T) {
	r := New(&config.Config{S3Bucket: "bucket", S3AccessKey: "access-value", S3SecretKey: "secret-value", KopiaPassword: "password-value"})
	args, err := r.s3Args()
	if err != nil {
		t.Fatal(err)
	}
	args = append(args, r.repoConnectArgs()...)
	for _, secret := range []string{"access-value", "secret-value", "password-value"} {
		if strings.Contains(strings.Join(args, " "), secret) {
			t.Fatalf("secret appeared in arguments")
		}
	}
	cmd, cancel, _ := r.command(args)
	defer cancel()
	for _, want := range []string{"AWS_ACCESS_KEY_ID=access-value", "AWS_SECRET_ACCESS_KEY=secret-value", "KOPIA_PASSWORD=password-value"} {
		if !strings.Contains(strings.Join(cmd.Env, "\n"), want) {
			t.Errorf("missing credential environment entry")
		}
	}
}

func TestRedactArgs(t *testing.T) {
	got := strings.Join(redactArgs([]string{"--password=secret", "--access-key", "splitsecret", "--secret-access-key=secret", "--bucket=public"}), " ")
	if strings.Contains(got, "=secret") || strings.Contains(got, "splitsecret") || !strings.Contains(got, "--bucket=public") {
		t.Fatalf("unexpected redaction: %s", got)
	}
}

func TestBackupContinuesWhenRetentionFails(t *testing.T) {
	for _, operation := range []string{"policy set", "snapshot expire"} {
		t.Run(operation, func(t *testing.T) {
			dir := t.TempDir()
			script := "#!/bin/sh\ncase \"$*\" in *\"$FAIL_OPERATION\"*) exit 1;; esac\nexit 0\n"
			if err := os.WriteFile(filepath.Join(dir, "kopia"), []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("FAIL_OPERATION", operation)
			r := New(&config.Config{S3Bucket: "test", SourceDir: "/data", KopiaTimeout: time.Second})
			if err := r.Backup(); err != nil {
				t.Fatalf("backup failed after %s: %v", operation, err)
			}
		})
	}
}

func TestLongRunningCommands(t *testing.T) {
	for _, tc := range []struct {
		args []string
		long bool
	}{
		{[]string{"--config-file=x", "snapshot", "create", "/data"}, true},
		{[]string{"restore", "id", "/data"}, true},
		{[]string{"maintenance", "run", "--full"}, true},
		{[]string{"maintenance", "run"}, false},
		{[]string{"snapshot", "list", "restore"}, false},
	} {
		if got := isLongRunning(tc.args); got != tc.long {
			t.Errorf("%v: got %v", tc.args, got)
		}
	}
}

func TestDataAndOrdinaryTimeouts(t *testing.T) {
	r := New(&config.Config{KopiaTimeout: time.Minute, KopiaDataTimeout: 10 * time.Hour})
	for _, tc := range []struct {
		args     []string
		expected time.Duration
	}{
		{[]string{"snapshot", "create", "/data"}, 10 * time.Hour},
		{[]string{"repository", "connect", "s3"}, time.Minute},
	} {
		_, cancel, ctx := r.command(tc.args)
		deadline, ok := ctx.Deadline()
		remaining := time.Until(deadline)
		cancel()
		if !ok || remaining > tc.expected || remaining < tc.expected-time.Second {
			t.Errorf("%v: unexpected timeout %s", tc.args, remaining)
		}
	}
}

func TestBackupsDoNotTakeOwnershipOrForceMaintenance(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$CALLS_FILE\"\n"
	if err := os.WriteFile(filepath.Join(dir, "kopia"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CALLS_FILE", log)
	for i := 0; i < 2; i++ {
		if err := New(&config.Config{S3Bucket: "test", SourceDir: "/data"}).Backup(); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "maintenance set") || strings.Contains(string(data), "maintenance run --full") {
		t.Fatalf("backup changed maintenance ownership or forced full maintenance: %s", data)
	}
}

func TestPruneOwnershipTransferIsExplicit(t *testing.T) {
	for _, claim := range []bool{false, true} {
		t.Run(fmt.Sprint(claim), func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "calls")
			script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$CALLS_FILE\"\n"
			if err := os.WriteFile(filepath.Join(dir, "kopia"), []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("CALLS_FILE", log)
			if err := New(&config.Config{S3Bucket: "test"}).Prune(claim); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(data), "maintenance set --owner=me"); got != claim {
				t.Fatalf("owner transfer: got %v, want %v", got, claim)
			}
		})
	}
}

func TestQuickMaintenanceOnlyForOwner(t *testing.T) {
	for _, tc := range []struct {
		owner string
		want  bool
	}{{"client@host", true}, {"other@host", false}} {
		t.Run(tc.owner, func(t *testing.T) {
			dir := t.TempDir()
			log := filepath.Join(dir, "calls")
			script := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$CALLS_FILE\"\ncase \"$*\" in *'maintenance info'*) printf '{\"owner\":\"%s\"}' \"$TEST_OWNER\";; esac\n"
			if err := os.WriteFile(filepath.Join(dir, "kopia"), []byte(script), 0755); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("CALLS_FILE", log)
			t.Setenv("TEST_OWNER", tc.owner)
			r := New(&config.Config{KopiaUsername: "client", KopiaHostname: "host"})
			if err := r.quickMaintenanceIfOwner(); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(data), "maintenance run"); got != tc.want {
				t.Fatalf("quick maintenance: got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSetupDoesNotCreateAfterConnectTimeout(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "created")
	script := "#!/bin/sh\ncase \"$*\" in *\"repository connect\"*) sleep 30;; *\"repository create\"*) touch \"$CREATE_MARKER\";; esac\n"
	if err := os.WriteFile(filepath.Join(dir, "kopia"), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CREATE_MARKER", marker)
	r := New(&config.Config{S3Bucket: "test", KopiaTimeout: 100 * time.Millisecond})
	if err := r.Setup(); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected timeout, got %v", err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("repository create unexpectedly ran: %v", err)
	}
}
