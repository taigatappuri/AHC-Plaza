package distributed

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"syscall"
	"time"
)

const DefaultMaxCacheBytes int64 = 5 << 30 // 5 GiB

// WorkerCache はワーカー側の blobs / tools / cargo-home / runs を管理します。
type WorkerCache struct {
	Root          string
	MaxCacheBytes int64
	mu            sync.Mutex
	gcMu          sync.Mutex
	gcScheduled   bool
	gcWG          sync.WaitGroup
	activeTools   map[string]int
}

// 旧版では照合前に .ready が作られたので、検証済みのエントリだけを再利用する。
const verifiedDirectoryMarker = ".verified"

func NewWorkerCache(root string, maxBytes int64) (*WorkerCache, error) {
	if root == "" {
		return nil, errors.New("worker data directory is required")
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxCacheBytes
	}
	for _, sub := range []string{"blobs", "tools", "projects", "runs", "cargo-home"} {
		if err := os.MkdirAll(filepath.Join(root, sub), 0o755); err != nil {
			return nil, fmt.Errorf("キャッシュディレクトリを作成できません: %w", err)
		}
	}
	return &WorkerCache{Root: root, MaxCacheBytes: maxBytes, activeTools: make(map[string]int)}, nil
}

// 同じデータ領域を使う常駐ワーカーと clean コマンドを排他する。
func (c *WorkerCache) lockDataDir() (func(), error) {
	file, err := os.OpenFile(filepath.Join(c.Root, "worker.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		return nil, fmt.Errorf("ワーカーのデータディレクトリは使用中です: %w", err)
	}
	return func() { _ = file.Close() }, nil
}

func (c *WorkerCache) CargoHomeDir() string {
	return filepath.Join(c.Root, "cargo-home")
}

func (c *WorkerCache) BlobPath(hash string) (string, error) {
	if !validSHA256(hash) {
		return "", fmt.Errorf("不正なSHA-256ハッシュです: %q", hash)
	}
	return filepath.Join(c.Root, "blobs", hash), nil
}

func (c *WorkerCache) HasBlob(hash string) bool {
	p, err := c.BlobPath(hash)
	if err != nil {
		return false
	}
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	now := time.Now()
	_ = os.Chtimes(p, now, now)
	return true
}

func (c *WorkerCache) PutBlob(expectedHash string, reader io.Reader) error {
	dst, err := c.BlobPath(expectedHash)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Join(c.Root, "blobs"), "upload-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, hasher), reader); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	actual := hex.EncodeToString(hasher.Sum(nil))
	if actual != expectedHash {
		return fmt.Errorf("blobハッシュが一致しません: expected=%s actual=%s", expectedHash, actual)
	}
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	cleanup = false
	c.triggerEnforceLimit()
	return nil
}

// CopyBlob は Run 内の書き換えがキャッシュや別の Run に及ばないよう実体をコピーする。
func (c *WorkerCache) CopyBlob(hash, dst string) error {
	src, err := c.BlobPath(hash)
	if err != nil {
		return err
	}
	return copyFileMode(src, dst, 0o644)
}

func (c *WorkerCache) ToolsDir(hash string) (string, error) {
	if !validSHA256(hash) {
		return "", fmt.Errorf("不正なtoolsハッシュです: %q", hash)
	}
	return filepath.Join(c.Root, "tools", hash), nil
}

func (c *WorkerCache) ToolsSrcDir(hash string) (string, error) {
	base, err := c.ToolsDir(hash)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "src"), nil
}

func (c *WorkerCache) ToolsTargetDir(hash string) (string, error) {
	base, err := c.ToolsDir(hash)
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "cargo-target"), nil
}

func (c *WorkerCache) HasTools(hash string) bool {
	base, err := c.ToolsDir(hash)
	if err != nil {
		return false
	}
	marker := filepath.Join(base, verifiedDirectoryMarker)
	if _, err := os.Stat(marker); err != nil {
		return false
	}
	now := time.Now()
	_ = os.Chtimes(marker, now, now)
	_ = os.Chtimes(base, now, now)
	return true
}

func (c *WorkerCache) retainTools(hash string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.HasTools(hash) {
		return false
	}
	c.activeTools[hash]++
	return true
}

func (c *WorkerCache) releaseTools(hash string) {
	if hash == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.HasTools(hash)
	c.activeTools[hash]--
	if c.activeTools[hash] == 0 {
		delete(c.activeTools, hash)
	}
}

func (c *WorkerCache) PutTools(hash string, tarGz []byte) error {
	base, err := c.ToolsDir(hash)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.HasTools(hash) {
		return nil
	}
	tmpDir, err := os.MkdirTemp(filepath.Join(c.Root, "tools"), "unpack-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	srcDir := filepath.Join(tmpDir, "src")
	if err := extractTarGz(bytes.NewReader(tarGz), srcDir, 512<<20, hash, nil); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(tmpDir, "cargo-target"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, verifiedDirectoryMarker), []byte(nowRFC3339()+"\n"), 0o644); err != nil {
		return err
	}
	_ = os.RemoveAll(base)
	if err := os.Rename(tmpDir, base); err != nil {
		return err
	}
	c.triggerEnforceLimit()
	return nil
}

func (c *WorkerCache) ProjectDir(hash string) (string, error) {
	if !validSHA256(hash) {
		return "", fmt.Errorf("不正なprojectハッシュです: %q", hash)
	}
	return filepath.Join(c.Root, "projects", hash), nil
}

func (c *WorkerCache) HasProject(hash string) bool {
	base, err := c.ProjectDir(hash)
	if err != nil {
		return false
	}
	marker := filepath.Join(base, verifiedDirectoryMarker)
	if _, err := os.Stat(marker); err != nil {
		return false
	}
	now := time.Now()
	_ = os.Chtimes(marker, now, now)
	return true
}

func (c *WorkerCache) PutProject(hash string, tarGz []byte) error {
	base, err := c.ProjectDir(hash)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.HasProject(hash) {
		return nil
	}
	tmpDir, err := os.MkdirTemp(filepath.Join(c.Root, "projects"), "unpack-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmpDir)
	srcDir := filepath.Join(tmpDir, "src")
	if err := extractTarGz(bytes.NewReader(tarGz), srcDir, 512<<20, hash, nil); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tmpDir, verifiedDirectoryMarker), []byte(nowRFC3339()+"\n"), 0o644); err != nil {
		return err
	}
	_ = os.RemoveAll(base)
	if err := os.Rename(tmpDir, base); err != nil {
		return err
	}
	c.triggerEnforceLimit()
	return nil
}

func (c *WorkerCache) triggerEnforceLimit() {
	c.gcMu.Lock()
	if c.gcScheduled {
		c.gcMu.Unlock()
		return
	}
	c.gcScheduled = true
	c.gcWG.Add(1)
	c.gcMu.Unlock()
	go func() {
		defer c.gcWG.Done()
		defer func() {
			c.gcMu.Lock()
			c.gcScheduled = false
			c.gcMu.Unlock()
		}()
		c.EnforceLimit()
	}()
}

// TotalBytes はキャッシュ全体（blobs / tools / projects / cargo-home）の使用容量を返します。
func (c *WorkerCache) TotalBytes() int64 {
	var total int64
	for _, sub := range []string{"blobs", "tools", "projects", "cargo-home"} {
		total += dirSize(filepath.Join(c.Root, sub))
	}
	return total
}

// EnforceLimit はキャッシュ容量が上限を超えた場合、古い tools / projects / blobs から順に削除します。
func (c *WorkerCache) EnforceLimit() {
	c.mu.Lock()
	defer c.mu.Unlock()
	total := c.TotalBytes()
	if total <= c.MaxCacheBytes {
		return
	}
	type candidate struct {
		path    string
		modTime time.Time
		size    int64
	}
	var items []candidate
	for _, sub := range []string{"tools", "projects", "blobs"} {
		parent := filepath.Join(c.Root, sub)
		entries, err := os.ReadDir(parent)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !validSHA256(e.Name()) || sub == "tools" && c.activeTools[e.Name()] > 0 {
				continue
			}
			p := filepath.Join(parent, e.Name())
			info, err := e.Info()
			if err != nil {
				continue
			}
			mt := info.ModTime()
			if sub != "blobs" {
				if mi, err := os.Stat(filepath.Join(p, verifiedDirectoryMarker)); err == nil {
					mt = mi.ModTime()
				}
			}
			items = append(items, candidate{path: p, modTime: mt, size: dirSize(p)})
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].modTime.Before(items[j].modTime) })
	// 直近5分以内にアクセスされたキャッシュは実行中の可能性があるため保護する
	activeCutoff := time.Now().Add(-5 * time.Minute)
	target := c.MaxCacheBytes * 80 / 100
	for _, item := range items {
		if total <= target {
			break
		}
		if item.modTime.After(activeCutoff) {
			continue
		}
		if err := os.RemoveAll(item.path); err == nil {
			total -= item.size
		}
	}
}

// CleanAll はキャッシュと停止済みワークスペースを削除します。
func (c *WorkerCache) CleanAll() error {
	unlock, err := c.lockDataDir()
	if err != nil {
		return err
	}
	defer unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, sub := range []string{"blobs", "tools", "projects", "runs", "cargo-home"} {
		dir := filepath.Join(c.Root, sub)
		if err := os.RemoveAll(dir); err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return nil
}

func dirSize(path string) int64 {
	var total int64
	_ = filepath.WalkDir(path, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

func copyFileMode(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// copyTreeRegular は元のファイルやキャッシュを破壊しないよう実ファイルとしてコピー展開します。
func copyTreeRegular(srcRoot, dstRoot string, excludeTop ...string) error {
	return filepath.WalkDir(srcRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dstRoot, 0o755)
		}
		if slices.Contains(excludeTop, rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("シンボリックリンクはコピーできません: %s", rel)
		}
		dst := filepath.Join(dstRoot, rel)
		if d.IsDir() {
			return os.MkdirAll(dst, info.Mode().Perm())
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("通常ファイル以外はコピーできません: %s", rel)
		}
		if err := copyFileMode(path, dst, info.Mode().Perm()); err != nil {
			return err
		}
		return os.Chtimes(dst, info.ModTime(), info.ModTime())
	})
}
