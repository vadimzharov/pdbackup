package kopia

import (
	"context"
	"errors"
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
	got := strings.Join(redactArgs([]string{"--password=secret", "--access-key=secret", "--secret-access-key=secret", "--bucket=public"}), " ")
	if strings.Contains(got, "=secret") || !strings.Contains(got, "--bucket=public") {
		t.Fatalf("unexpected redaction: %s", got)
	}
}

func TestBackupFailsWhenRetentionFails(t *testing.T) {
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
			if err := r.Backup(); err == nil {
				t.Fatalf("backup succeeded despite failed %s", operation)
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
