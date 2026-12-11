package distributed

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type countingCredentials struct {
	prompts       int
	sudoPasswords []string
}

func (c *countingCredentials) RequestSSHPassword(context.Context, string) (string, error) {
	c.prompts++
	return "test", nil
}

func (c *countingCredentials) RequestSudoPassword(context.Context, string) (string, error) {
	if len(c.sudoPasswords) == 0 {
		panic("予期しない sudo の問い合わせ")
	}
	password := c.sudoPasswords[0]
	c.sudoPasswords = c.sudoPasswords[1:]
	return password, nil
}

func installTestCommand(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestSSHDoesNotRetryRemotePermissionErrors(t *testing.T) {
	installTestCommand(t, "ssh", `
case "$*" in
  *BatchMode=yes*) echo 'Permission denied (publickey,password)' >&2; exit 255 ;;
esac
echo 'Permission denied while starting the worker' >&2
exit 1`)
	creds := &countingCredentials{}
	sess := sshSession{target: "fixture", creds: creds}
	_, stderr, err := sess.run(t.Context(), "start", nil)
	if err == nil || !strings.Contains(stderr, "starting the worker") || creds.prompts != 1 {
		t.Fatalf("プロンプト回数 %d、リモートのエラー %q (%v)", creds.prompts, stderr, err)
	}
}

func TestSudoPromptsOnLocalizedHost(t *testing.T) {
	installTestCommand(t, "ssh", `for cmd do :; done
unset LC_ALL
exec /bin/sh -c "$cmd"`)
	installTestCommand(t, "sudo", `
if [ "$1" = -n ]; then
  if [ "$LC_ALL" = C ]; then echo 'sudo: a password is required' >&2; else echo 'sudo: パスワードが必要です' >&2; fi
  exit 1
fi
read -r password
if [ "$password" != test ]; then
  if [ "$LC_ALL" = C ]; then echo 'sudo: 1 incorrect password attempt' >&2; else echo 'sudo: パスワードが違います' >&2; fi
  exit 1
fi
shift 3
exec "$@"`)
	creds := &countingCredentials{sudoPasswords: []string{"wrong", "test"}}
	sess := sshSession{target: "fixture", creds: creds}
	for range 2 {
		stdout, stderr, err := sess.runSudo(t.Context(), "printf ok")
		if err != nil || stdout != "ok" {
			t.Fatalf("sudo の実行結果 %q、標準エラー %q (%v)", stdout, stderr, err)
		}
	}
	if len(creds.sudoPasswords) != 0 || creds.prompts != 0 {
		t.Fatal("sudo の認証だけで初回入力と再入力を求める必要があります")
	}
}

func TestSSHUploadCanReplaceRunningBinary(t *testing.T) {
	installTestCommand(t, "ssh", `for cmd do :; done
exec /bin/sh -c "$cmd"`)
	dir := t.TempDir()
	target := filepath.Join(dir, "worker's binary")
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.ReadFile(sleep)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, exe, 0o755); err != nil {
		t.Fatal(err)
	}
	running := exec.Command(target, "30")
	if err := running.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = running.Process.Kill(); _ = running.Wait() }()
	sess := sshSession{target: "fixture"}
	if err := sess.uploadBytes(t.Context(), []byte("replacement"), target, "0750"); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "replacement" {
		t.Fatalf("更新後のファイル %q (%v)", data, err)
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0o750 {
		t.Fatalf("更新後のモード %v (%v)", info, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 {
		t.Fatalf("転送後のファイル %v (%v)", files, err)
	}
}

func TestDockerCleanupReportsFailures(t *testing.T) {
	installTestCommand(t, "docker", `
case "$2" in
  ls) [ "$TEST_DOCKER" = unavailable ] && exit 1
      [ "$TEST_DOCKER" = missing ] || echo fixture; exit 0 ;;
  inspect) [ "$TEST_DOCKER" = foreign ] || echo 1; exit 0 ;;
  rm) [ "$TEST_DOCKER" = owned ]; exit $? ;;
esac
exit 1`)
	for _, mode := range []string{"unavailable", "missing", "foreign", "owned", "remove-failed"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("TEST_DOCKER", mode)
			err := exec.Command("sh", "-c", removeWorkerContainerCommand("fixture")).Run()
			wantOK := mode == "missing" || mode == "owned"
			if (err == nil) != wantOK {
				t.Fatalf("削除時の終了状態 %v、成功の期待値 %t", err, wantOK)
			}
		})
	}
}
