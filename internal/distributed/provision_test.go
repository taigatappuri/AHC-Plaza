package distributed

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type countingCredentials struct{ prompts int }

func (c *countingCredentials) RequestSSHPassword(context.Context, string) (string, error) {
	c.prompts++
	return "test", nil
}

func (c *countingCredentials) RequestSudoPassword(context.Context, string) (string, error) {
	panic("予期しない sudo の問い合わせ")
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
