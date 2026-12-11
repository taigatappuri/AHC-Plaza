package distributed

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestConcurrentRegistryEditsAndStableIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workers.toml")
	if err := os.WriteFile(path, []byte("[[workers]]\nname='legacy'\nurl='http://legacy'\nenabled=true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWorkersConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	id := cfg.Workers[0].ID
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			_, err := UpdateWorkersConfig(path, func(cfg *WorkersConfig) error {
				return cfg.AddWorker(WorkerNode{ID: fmt.Sprintf("id-%d", i), Name: "node", URL: fmt.Sprintf("http://host-%d", i)})
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	node, err := SaveProvisionedWorker(context.Background(), path, ProvisionResult{
		Node: WorkerNode{ID: "new", Name: "renamed", URL: "http://legacy", Token: "new-token"},
	})
	if err != nil || node.ID != id {
		t.Fatalf("再登録でIDが変わりました: %s != %s (%v)", node.ID, id, err)
	}
	cfg, err = LoadWorkersConfig(path)
	if err != nil || len(cfg.Workers) != 13 {
		t.Fatalf("並行更新で登録が失われました: %d (%v)", len(cfg.Workers), err)
	}
}
