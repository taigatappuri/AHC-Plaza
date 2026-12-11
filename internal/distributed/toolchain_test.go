package distributed

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkerBuildDigestTracksConfiguredCompiler(t *testing.T) {
	makeWorkspace := func() string {
		t.Helper()
		dir := t.TempDir()
		setting := "[[test.compile_steps]]\nprogram='./compile'\n[[test.test_steps]]\nprogram='./solver'\nstdin='in'\n"
		if err := os.WriteFile(filepath.Join(dir, "settings.toml"), []byte(setting), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "compile"), []byte("compiler v1"), 0700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	first, second := makeWorkspace(), makeWorkspace()
	externalRunner := filepath.Join(t.TempDir(), "pahcer")
	if err := os.WriteFile(externalRunner, []byte("runner"), 0700); err != nil {
		t.Fatal(err)
	}
	digest := func(dir string) string {
		t.Helper()
		hash, err := workerBuildDigest(filepath.Join(dir, "settings.toml"), dir, externalRunner)
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	original := digest(first)
	if digest(second) != original {
		t.Fatal("同じ環境が一時ディレクトリの名前で区別されました")
	}
	if err := os.WriteFile(filepath.Join(second, "compile"), []byte("compiler v2"), 0700); err != nil {
		t.Fatal(err)
	}
	if digest(second) == original {
		t.Fatal("設定に指定したコンパイラの更新を検知できません")
	}
}
