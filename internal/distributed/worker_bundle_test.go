//go:build worker_bundle && linux && (amd64 || arm64)

package distributed

import (
	"debug/elf"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBundledWorkerUpload(t *testing.T) {
	// 競技ディレクトリから開いた GUI と同じく、作業場所にソースがない状態で転送する。
	dir := t.TempDir()
	t.Chdir(dir)
	installTestCommand(t, "ssh", `for cmd do :; done
exec /bin/sh -c "$cmd"`)
	arch, machine := "arm64", elf.EM_AARCH64
	if runtime.GOARCH == "arm64" {
		arch, machine = "amd64", elf.EM_X86_64
	}
	target := filepath.Join(dir, "worker")
	sess := sshSession{target: "fixture"}
	if err := sess.uploadWorkerBinary(t.Context(), "", arch, target, t.Logf); err != nil {
		t.Fatal(err)
	}
	binary, err := elf.Open(target)
	if err != nil {
		t.Fatal(err)
	}
	defer binary.Close()
	if binary.Machine != machine {
		t.Fatalf("転送されたワーカーは %v、接続先は %v", binary.Machine, machine)
	}

	override := filepath.Join(dir, "custom-worker")
	if err := os.WriteFile(override, []byte("custom"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sess.uploadWorkerBinary(t.Context(), override, arch, target, t.Logf); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "custom" {
		t.Fatalf("指定したワーカーが転送されませんでした (%v)", err)
	}
}
