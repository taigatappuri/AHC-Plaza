package distributed

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// HealthResponse は GET /v1/health の応答です。
type HealthResponse struct {
	Status          string `json:"status"`
	Version         string `json:"version"`
	Hostname        string `json:"hostname"`
	OS              string `json:"os"`
	Arch            string `json:"arch"`
	NumCPU          int    `json:"num_cpu"`
	DefaultThreads  int    `json:"default_threads"`
	HasPahcer       bool   `json:"has_pahcer"`
	PahcerVersion   string `json:"pahcer_version,omitempty"`
	HasGXX          bool   `json:"has_gxx"`
	CompilerVersion string `json:"compiler_version,omitempty"`
	HasCargo        bool   `json:"has_cargo"`
	ActiveRuns      int    `json:"active_runs"`
	CacheBytes      int64  `json:"cache_bytes"`
}

// BenchmarkRequest は POST /v1/benchmark のリクエストです。
type BenchmarkRequest struct {
	Threads int `json:"threads"`
}

// BenchmarkResponse は並列実効ベンチマークの計測結果です。
type BenchmarkResponse struct {
	Score      float64 `json:"score"`
	Threads    int     `json:"threads"`
	Method     string  `json:"method"`
	DurationMS int64   `json:"duration_ms"`
}

// BlobCheckRequest は未所持 blob ハッシュを問い合わせるリクエストです。
type BlobCheckRequest struct {
	Hashes []string `json:"hashes"`
}

type BlobCheckResponse struct {
	Missing []string `json:"missing"`
}

// ToolsCheckResponse は tools アーカイブのキャッシュ有無を返します。
type ToolsCheckResponse struct {
	Exists bool `json:"exists"`
}

// PrepareRunRequest はワーカー上に Run ワークスペースを準備するリクエストです。
type PrepareRunRequest struct {
	RunID         string            `json:"run_id"`
	ToolsHash     string            `json:"tools_hash,omitempty"`
	ProjectHash   string            `json:"project_hash,omitempty"`
	SourceTarget  string            `json:"source_target"`
	SourceHash    string            `json:"source_hash"`
	SettingTOML   string            `json:"setting_toml"`
	SettingName   string            `json:"setting_name"`
	InputBlobs    map[string]string `json:"input_blobs"` // "0000.txt" -> sha256
	Threads       int               `json:"threads"`
	TimeoutMS     int               `json:"timeout_ms"`
	Env           []string          `json:"env,omitempty"`
	SpeedFactor   float64           `json:"speed_factor,omitempty"`
	TimeScaling   bool              `json:"time_scaling,omitempty"`
	BaseTimeoutMS int               `json:"base_timeout_ms,omitempty"`
}

type PrepareRunResponse struct {
	Ready           bool   `json:"ready"`
	EffectiveThread int    `json:"effective_threads"`
	CompilerVersion string `json:"compiler_version,omitempty"`
	PahcerVersion   string `json:"pahcer_version,omitempty"`
}

// RunChunkRequest はワーカーへ部分 seed 範囲の実行を指示します。
type RunChunkRequest struct {
	ChunkID   string `json:"chunk_id"`
	StartSeed int    `json:"start_seed"`
	EndSeed   int    `json:"end_seed"`
	NoCompile bool   `json:"no_compile"`
	Threads   int    `json:"threads,omitempty"`
	TimeoutMS int    `json:"timeout_ms,omitempty"`
}

// CaseOutcome はワーカーから返却される1ケースの結果です。
type CaseOutcome struct {
	Seed            uint64  `json:"seed"`
	Score           float64 `json:"score"`
	ExecutionTimeNs int64   `json:"execution_time_ns"`
	Status          string  `json:"status"`
	ErrorMessage    string  `json:"error_message,omitempty"`
	MissingScore    bool    `json:"missing_score,omitempty"`
	TimedOut        bool    `json:"timed_out,omitempty"`
	WrongAnswer     bool    `json:"wrong_answer,omitempty"`
}

// RunChunkResponse はチャンク実行の結果と圧縮された out/err を返します。
type RunChunkResponse struct {
	ChunkID           string        `json:"chunk_id"`
	Status            string        `json:"status"` // "succeeded", "failed", "cancelled", "compile_failed"
	ExitCode          int           `json:"exit_code"`
	Error             string        `json:"error,omitempty"`
	Stdout            string        `json:"stdout,omitempty"`
	Stderr            string        `json:"stderr,omitempty"`
	Cases             []CaseOutcome `json:"cases"`
	ArtifactsTarGzB64 string        `json:"artifacts_tar_gz_b64,omitempty"`
}

var validSHA256 = func(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

// ArchiveDirectory はディレクトリを再現可能な tar.gz とそのコンテンツハッシュに変換します。
// excludeTopDirs に含まれるトップレベルディレクトリ（例: target, in, out, err, .git）は除外されます。
func ArchiveDirectory(root string, excludeTopDirs map[string]bool) ([]byte, string, error) {
	info, err := os.Stat(root)
	if err != nil {
		return nil, "", err
	}
	if !info.IsDir() {
		return nil, "", fmt.Errorf("ディレクトリではありません: %s", root)
	}
	type entry struct {
		rel  string
		abs  string
		mode os.FileMode
		dir  bool
	}
	var entries []entry
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		top := strings.SplitN(slashRel, "/", 2)[0]
		if excludeTopDirs[top] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("シンボリックリンクは同期できません: %s", slashRel)
		}
		if d.IsDir() {
			entries = append(entries, entry{rel: slashRel, abs: path, mode: fi.Mode().Perm(), dir: true})
			return nil
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("通常ファイル以外は同期できません: %s", slashRel)
		}
		entries = append(entries, entry{rel: slashRel, abs: path, mode: fi.Mode().Perm()})
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })

	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, "", err
	}
	tw := tar.NewWriter(gz)
	hasher := sha256.New()

	for _, e := range entries {
		if e.dir {
			io.WriteString(hasher, directoryHashRecord(e.rel, e.mode, nil))
			hdr := &tar.Header{
				Name:     e.rel + "/",
				Mode:     int64(e.mode),
				Typeflag: tar.TypeDir,
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return nil, "", err
			}
			continue
		}
		data, err := os.ReadFile(e.abs)
		if err != nil {
			return nil, "", err
		}
		sum := sha256.Sum256(data)
		io.WriteString(hasher, directoryHashRecord(e.rel, e.mode, sum[:]))
		hdr := &tar.Header{
			Name:     e.rel,
			Mode:     int64(e.mode),
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, "", err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, "", err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, "", err
	}
	if err := gz.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), hex.EncodeToString(hasher.Sum(nil)), nil
}

func directoryHashRecord(name string, mode os.FileMode, fileHash []byte) string {
	if fileHash == nil {
		return fmt.Sprintf("D:%s:%o\n", name, mode)
	}
	return fmt.Sprintf("F:%s:%o:%x\n", name, mode, fileHash)
}

// ExtractTarGz は通常ファイルとディレクトリだけを destination に展開する。
func ExtractTarGz(reader io.Reader, destination string, maxBytes int64) error {
	return extractTarGz(reader, destination, maxBytes, "", nil)
}

func extractTarGz(reader io.Reader, destination string, maxBytes int64, expectedHash string, allowed map[string]bool) error {
	if maxBytes <= 0 {
		maxBytes = 512 << 20
	}
	gz, err := gzip.NewReader(reader)
	if err != nil {
		return fmt.Errorf("gzipを展開できません: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	if err := os.MkdirAll(destination, 0o755); err != nil {
		return err
	}
	absDest, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	var total int64
	records := make(map[string]string)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("tarを展開できません: %w", err)
		}
		if allowed != nil && (hdr.Typeflag != tar.TypeReg || !allowed[hdr.Name]) {
			return fmt.Errorf("チャンクの成果物に含められないパスです: %q", hdr.Name)
		}
		cleaned := filepath.Clean(filepath.FromSlash(hdr.Name))
		if cleaned == "." || cleaned == "" {
			continue
		}
		if filepath.IsAbs(cleaned) || !filepath.IsLocal(cleaned) {
			return fmt.Errorf("不正なアーカイブパスです: %q", hdr.Name)
		}
		if _, exists := records[cleaned]; exists {
			return fmt.Errorf("アーカイブ内のパスが重複しています: %q", hdr.Name)
		}
		target := filepath.Join(absDest, cleaned)
		relCheck, err := filepath.Rel(absDest, target)
		if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("展開先外のパスです: %q", hdr.Name)
		}
		originalMode := os.FileMode(hdr.Mode).Perm()
		switch hdr.Typeflag {
		case tar.TypeDir:
			if expectedHash != "" {
				records[cleaned] = directoryHashRecord(cleaned, originalMode, nil)
			}
			mode := originalMode
			if mode == 0 {
				mode = 0o755
			}
			if err := os.MkdirAll(target, mode|0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if hdr.Size > maxBytes-total {
				return fmt.Errorf("展開サイズが上限(%d bytes)を超えました", maxBytes)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := originalMode
			if mode == 0 {
				mode = 0o644
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return err
			}
			var dst io.Writer = f
			hasher := sha256.New()
			if expectedHash != "" {
				dst = io.MultiWriter(f, hasher)
			}
			n, copyErr := io.Copy(dst, io.LimitReader(tr, maxBytes-total+1))
			closeErr := f.Close()
			if copyErr != nil {
				return copyErr
			}
			if closeErr != nil {
				return closeErr
			}
			if expectedHash != "" {
				records[cleaned] = directoryHashRecord(cleaned, originalMode, hasher.Sum(nil))
			} else if allowed != nil {
				records[cleaned] = ""
			}
			total += n
			if total > maxBytes {
				return fmt.Errorf("展開サイズが上限(%d bytes)を超えました", maxBytes)
			}
		default:
			return fmt.Errorf("サポート外のファイル種別です: %q", hdr.Name)
		}
	}
	// tar の終端の後にある gzip のチェックサムまで確認する。
	if _, err := io.CopyN(io.Discard, gz, maxBytes-total+1); err != io.EOF {
		if err != nil {
			return err
		}
		return fmt.Errorf("展開サイズが上限(%d bytes)を超えました", maxBytes)
	}
	if expectedHash != "" {
		hasher := sha256.New()
		for _, path := range slices.Sorted(maps.Keys(records)) {
			io.WriteString(hasher, records[path])
		}
		if hex.EncodeToString(hasher.Sum(nil)) != expectedHash {
			return errors.New("受信したディレクトリの内容とハッシュが一致しません")
		}
	}
	return nil
}

// ArchiveFiles は指定した相対パス→絶対パスのファイルを tar.gz にまとめます。
func ArchiveFiles(files map[string]string) ([]byte, error) {
	names := make([]string, 0, len(files))
	for rel := range files {
		names = append(names, rel)
	}
	sort.Strings(names)

	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(gz)
	for _, rel := range names {
		abs := files[rel]
		data, err := os.ReadFile(abs)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		hdr := &tar.Header{
			Name:     filepath.ToSlash(rel),
			Mode:     0o644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
