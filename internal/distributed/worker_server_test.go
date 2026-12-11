package distributed

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDirectoryCacheChecksContentHash(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "src"), 0o750); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "src", "main.txt")
	if err := os.WriteFile(file, []byte("first"), 0o640); err != nil {
		t.Fatal(err)
	}
	first, hash, err := ArchiveDirectory(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("second"), 0o640); err != nil {
		t.Fatal(err)
	}
	second, _, err := ArchiveDirectory(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := NewWorkerCache(t.TempDir(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer c.gcWG.Wait()
	for _, sub := range []string{"tools", "projects"} {
		dir := filepath.Join(c.Root, sub, hash)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".ready"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if c.HasTools(hash) || c.HasProject(hash) {
		t.Fatal("旧版の未検証のキャッシュが再利用されました")
	}
	for name, put := range map[string]func(string, []byte) error{"tools": c.PutTools, "project": c.PutProject} {
		if err := put(hash, second); err == nil {
			t.Errorf("%s が異なる内容を同じハッシュで受け付けました", name)
		}
		if err := put(hash, first); err != nil {
			t.Fatalf("%s の正しい内容を再送できません: %v", name, err)
		}
	}
}

func TestWorkerSessionIsolationAndCleanup(t *testing.T) {
	ws, err := NewWorkerServer(WorkerServerOptions{DataDir: t.TempDir(), Token: "test", MaxCacheBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	httpServer := httptest.NewServer(ws.Handler())
	defer httpServer.Close()
	node := WorkerNode{ID: "remote", URL: httpServer.URL, Token: "test"}
	client := NewWorkerClient(node, 1)
	data := []byte("case\n")
	hash := fmt.Sprintf("%x", sha256.Sum256(data))
	if err := ws.Cache.PutBlob(hash, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	toolArchive, toolHash, err := ArchiveDirectory(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Cache.PutTools(toolHash, toolArchive); err != nil {
		t.Fatal(err)
	}
	bundle := &RunBundle{RunID: "r", SourceHash: hash, SettingName: "config.toml", SettingTOML: "[test]\n", ToolsHash: toolHash, InputBlobMap: map[string]string{"0000.txt": hash}}
	ctx := context.Background()
	if _, err := client.Prepare(ctx, bundle, WorkerRunOptions{}); err != nil {
		t.Fatal(err)
	}
	dir := ws.runs["r"].workspaceDir
	if _, err := client.Prepare(ctx, bundle, WorkerRunOptions{}); err == nil {
		t.Fatal("同じRun IDの再準備で実行中のワークスペースが置き換わりました")
	}
	if err := os.WriteFile(filepath.Join(dir, "tools/in/0000.txt"), []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	blob, _ := ws.Cache.BlobPath(hash)
	if got, err := os.ReadFile(blob); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("入力キャッシュが変化しました: %q %v", got, err)
	}
	target, _ := ws.Cache.ToolsTargetDir(toolHash)
	if err := os.WriteFile(filepath.Join(target, "binary"), make([]byte, 2048), 0644); err != nil {
		t.Fatal(err)
	}
	base, _ := ws.Cache.ToolsDir(toolHash)
	marker := filepath.Join(base, verifiedDirectoryMarker)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(marker, old, old); err != nil {
		t.Fatal(err)
	}
	ws.Cache.EnforceLimit()
	if _, err := os.Stat(filepath.Join(target, "binary")); err != nil {
		t.Fatalf("実行中のビルドキャッシュが消えました: %v", err)
	}
	if err := ws.Cache.CleanAll(); err == nil {
		t.Fatal("稼働中のワーカーで全削除が実行されました")
	}
	if err := client.Cleanup(ctx, "r"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Prepare(ctx, bundle, WorkerRunOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ws.runs["r"].settingPath); err != nil {
		t.Fatal(err)
	}
	// 不足した資材で準備が失敗しても、新しい作業ディレクトリを残さない。
	bundle.RunID = "incomplete"
	bundle.InputBlobMap["0000.txt"] = strings.Repeat("0", 64)
	if _, err := client.Prepare(ctx, bundle, WorkerRunOptions{}); err == nil {
		t.Fatal("存在しないblobが受理されました")
	}
	// Cleanup と Close は残っているすべてのセッションの解放を待つ。
	ws.Close()
	dirs, err := os.ReadDir(filepath.Join(ws.Cache.Root, "runs"))
	if err != nil || len(dirs) != 0 {
		t.Fatalf("作業ディレクトリが残っています: %v (%v)", dirs, err)
	}
}
