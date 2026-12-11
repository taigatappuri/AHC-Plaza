package distributed

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	ScheduleModeDeterministic = "deterministic"
	ScheduleModeDynamic       = "dynamic"

	DeployModeDocker = "docker"
	DeployModeNative = "native"
)

// WorkersConfig はユーザー単位で保存される分散実行・計算資源の設定です。
type WorkersConfig struct {
	Settings GlobalSettings `toml:"settings" json:"settings"`
	Workers  []WorkerNode   `toml:"workers" json:"workers"`
}

// GlobalSettings は分散実行のデフォルト動作を定義します。
type GlobalSettings struct {
	DefaultScheduleMode string  `toml:"default_schedule_mode" json:"default_schedule_mode"`
	IncludeLocal        bool    `toml:"include_local" json:"include_local"`
	TimeScaling         bool    `toml:"time_scaling" json:"time_scaling"`
	LocalThreads        int     `toml:"local_threads" json:"local_threads"`
	LocalBenchmarkScore float64 `toml:"local_benchmark_score" json:"local_benchmark_score"`
	LocalBenchmarkAt    string  `toml:"local_benchmark_at" json:"local_benchmark_at"`
}

// WorkerNode は1つのリモート計算資源を表します。
type WorkerNode struct {
	ID               string  `toml:"id" json:"id"`
	Name             string  `toml:"name" json:"name"`
	URL              string  `toml:"url" json:"url"`
	Token            string  `toml:"token" json:"token"`
	Threads          int     `toml:"threads" json:"threads"`
	Enabled          bool    `toml:"enabled" json:"enabled"`
	Group            string  `toml:"group" json:"group"`
	SpeedFactor      float64 `toml:"speed_factor" json:"speed_factor"`
	BenchmarkScore   float64 `toml:"benchmark_score" json:"benchmark_score"`
	BenchmarkThreads int     `toml:"benchmark_threads" json:"benchmark_threads"`
	BenchmarkAt      string  `toml:"benchmark_at" json:"benchmark_at"`
	SSHHost          string  `toml:"ssh_host" json:"ssh_host"`
	SSHPort          int     `toml:"ssh_port" json:"ssh_port"`
	SSHUser          string  `toml:"ssh_user" json:"ssh_user"`
	SSHKeyPath       string  `toml:"ssh_key_path" json:"ssh_key_path"`
	DeployMode       string  `toml:"deploy_mode" json:"deploy_mode"`
	ContainerName    string  `toml:"container_name" json:"container_name"`
}

// SanitizedWorkerNode はAPI応答向けにトークンを伏せたノード情報です。
type SanitizedWorkerNode struct {
	WorkerNode
	HasToken bool `json:"has_token"`
}

func DefaultWorkersConfig() WorkersConfig {
	return WorkersConfig{
		Settings: GlobalSettings{
			DefaultScheduleMode: ScheduleModeDeterministic,
			IncludeLocal:        true,
			TimeScaling:         false,
			LocalThreads:        0,
		},
		Workers: []WorkerNode{},
	}
}

// DefaultConfigPath は workers.toml の既定パスを返します。
func DefaultConfigPath() (string, error) {
	if override := strings.TrimSpace(os.Getenv("AHC_PLAZA_WORKERS_CONFIG")); override != "" {
		return filepath.Abs(override)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "ahc-plaza", "workers.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("ホームディレクトリを特定できません: %w", err)
	}
	return filepath.Join(home, ".config", "ahc-plaza", "workers.toml"), nil
}

// LoadWorkersConfig は設定ファイルを読み込みます。ファイルが存在しない場合は既定値を返します。
func LoadWorkersConfig(path string) (WorkersConfig, error) {
	if path == "" {
		var err error
		path, err = DefaultConfigPath()
		if err != nil {
			return WorkersConfig{}, err
		}
	}
	cfg := DefaultWorkersConfig()
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	} else if err != nil {
		return WorkersConfig{}, fmt.Errorf("計算資源設定を確認できません: %w", err)
	}
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return WorkersConfig{}, fmt.Errorf("計算資源設定を読み込めません: %w", err)
	}
	normalizeConfig(&cfg)
	if err := cfg.Validate(); err != nil {
		return WorkersConfig{}, err
	}
	return cfg, nil
}

// SaveWorkersConfig は設定を検証して 0600 権限で保存します。
func SaveWorkersConfig(path string, cfg WorkersConfig) (WorkersConfig, error) {
	if path == "" {
		var err error
		path, err = DefaultConfigPath()
		if err != nil {
			return WorkersConfig{}, err
		}
	}
	normalizeConfig(&cfg)
	if err := cfg.Validate(); err != nil {
		return WorkersConfig{}, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return WorkersConfig{}, fmt.Errorf("設定ディレクトリを作成できません: %w", err)
	}
	tmp := path + ".tmp"
	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return WorkersConfig{}, fmt.Errorf("計算資源設定を開けません: %w", err)
	}
	if err := toml.NewEncoder(file).Encode(cfg); err != nil {
		file.Close()
		_ = os.Remove(tmp)
		return WorkersConfig{}, fmt.Errorf("計算資源設定を書き込めません: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return WorkersConfig{}, fmt.Errorf("計算資源設定を閉じられません: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return WorkersConfig{}, fmt.Errorf("計算資源設定を保存できません: %w", err)
	}
	return cfg, nil
}

func normalizeConfig(cfg *WorkersConfig) {
	if cfg.Settings.DefaultScheduleMode == "" {
		cfg.Settings.DefaultScheduleMode = ScheduleModeDeterministic
	}
	if cfg.Workers == nil {
		cfg.Workers = []WorkerNode{}
	}
	for i := range cfg.Workers {
		w := &cfg.Workers[i]
		w.ID = strings.TrimSpace(w.ID)
		w.Name = strings.TrimSpace(w.Name)
		w.URL = strings.TrimRight(strings.TrimSpace(w.URL), "/")
		w.Token = strings.TrimSpace(w.Token)
		w.Group = strings.TrimSpace(w.Group)
		w.SSHHost = strings.TrimSpace(w.SSHHost)
		w.SSHUser = strings.TrimSpace(w.SSHUser)
		w.SSHKeyPath = strings.TrimSpace(w.SSHKeyPath)
		w.DeployMode = strings.TrimSpace(w.DeployMode)
		w.ContainerName = strings.TrimSpace(w.ContainerName)
		if w.Name == "" && w.ID != "" {
			w.Name = w.ID
		}
		if w.ID == "" && w.Name != "" {
			w.ID = GenerateNodeID(w.Name)
		}
	}
}

var nonSlugPattern = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func GenerateNodeID(name string) string {
	slug := strings.ToLower(strings.Trim(nonSlugPattern.ReplaceAllString(strings.TrimSpace(name), "-"), "-"))
	if slug == "" {
		slug = "worker"
	}
	if len(slug) > 24 {
		slug = slug[:24]
	}
	raw := make([]byte, 3)
	_, _ = rand.Read(raw)
	return fmt.Sprintf("%s-%s", slug, hex.EncodeToString(raw))
}

func GenerateToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("トークンを生成できません: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func (c WorkersConfig) Validate() error {
	if c.Settings.DefaultScheduleMode != ScheduleModeDeterministic && c.Settings.DefaultScheduleMode != ScheduleModeDynamic {
		return fmt.Errorf("default_schedule_mode は %q または %q にしてください", ScheduleModeDeterministic, ScheduleModeDynamic)
	}
	if c.Settings.LocalThreads < 0 {
		return errors.New("local_threads は 0 以上にしてください")
	}
	if c.Settings.LocalBenchmarkScore < 0 {
		return errors.New("local_benchmark_score は 0 以上にしてください")
	}
	seenIDs := make(map[string]struct{}, len(c.Workers))
	for i, w := range c.Workers {
		if w.ID == "" {
			return fmt.Errorf("workers[%d].id は必須です", i)
		}
		if _, dup := seenIDs[w.ID]; dup {
			return fmt.Errorf("workers[%d].id が重複しています: %q", i, w.ID)
		}
		seenIDs[w.ID] = struct{}{}
		if w.Name == "" {
			return fmt.Errorf("workers[%d].name は必須です", i)
		}
		if err := ValidateWorkerURL(w.URL); err != nil {
			return fmt.Errorf("workers[%d].url: %w", i, err)
		}
		if w.Threads < 0 {
			return fmt.Errorf("workers[%d].threads は 0 以上にしてください", i)
		}
		if w.SpeedFactor < 0 {
			return fmt.Errorf("workers[%d].speed_factor は 0 以上にしてください", i)
		}
		if w.SSHPort < 0 || w.SSHPort > 65535 {
			return fmt.Errorf("workers[%d].ssh_port が不正です", i)
		}
		if w.DeployMode != "" && w.DeployMode != DeployModeDocker && w.DeployMode != DeployModeNative {
			return fmt.Errorf("workers[%d].deploy_mode が不正です: %q", i, w.DeployMode)
		}
	}
	return nil
}

func ValidateWorkerURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("URLは必須です")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("URLの形式が不正です: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("URLスキームは http または https にしてください: %q", parsed.Scheme)
	}
	if parsed.Host == "" {
		return errors.New("URLにホスト名が含まれていません")
	}
	return nil
}

func (w WorkerNode) Sanitize() SanitizedWorkerNode {
	copyNode := w
	hasToken := copyNode.Token != ""
	copyNode.Token = ""
	return SanitizedWorkerNode{WorkerNode: copyNode, HasToken: hasToken}
}

// EffectiveSpeedFactor は基準マシン(1.0)に対する速度比を返します。
func (w WorkerNode) EffectiveSpeedFactor(localBenchmarkScore float64) float64 {
	if w.SpeedFactor > 0 {
		return w.SpeedFactor
	}
	if w.BenchmarkScore > 0 && localBenchmarkScore > 0 {
		return w.BenchmarkScore / localBenchmarkScore
	}
	return 1.0
}

// ParseConnectURI は ahc-worker://host:port?token=...&name=... 形式の接続文字列を解析します。
func ParseConnectURI(raw string) (WorkerNode, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return WorkerNode{}, errors.New("接続文字列が空です")
	}
	if !strings.HasPrefix(trimmed, "ahc-worker://") {
		return WorkerNode{}, errors.New("接続文字列は ahc-worker:// で始めてください")
	}
	rest := strings.TrimPrefix(trimmed, "ahc-worker://")
	scheme := "http"
	if strings.HasPrefix(rest, "https://") {
		scheme = "https"
		rest = strings.TrimPrefix(rest, "https://")
	} else if strings.HasPrefix(rest, "http://") {
		rest = strings.TrimPrefix(rest, "http://")
	}
	parsed, err := url.Parse(scheme + "://" + rest)
	if err != nil {
		return WorkerNode{}, fmt.Errorf("接続文字列を解析できません: %w", err)
	}
	if parsed.Host == "" {
		return WorkerNode{}, errors.New("接続先ホストが指定されていません")
	}
	q := parsed.Query()
	token := strings.TrimSpace(q.Get("token"))
	name := strings.TrimSpace(q.Get("name"))
	if name == "" {
		name = parsed.Hostname()
	}
	threads := 0
	if t := strings.TrimSpace(q.Get("threads")); t != "" {
		v, convErr := strconv.Atoi(t)
		if convErr != nil || v < 0 {
			return WorkerNode{}, fmt.Errorf("threads が不正です: %q", t)
		}
		threads = v
	}
	baseURL := &url.URL{
		Scheme: parsed.Scheme,
		Host:   parsed.Host,
		Path:   strings.TrimRight(parsed.Path, "/"),
	}
	return WorkerNode{
		ID:      GenerateNodeID(name),
		Name:    name,
		URL:     baseURL.String(),
		Token:   token,
		Threads: threads,
		Enabled: true,
	}, nil
}

// BuildConnectURI は共有・貼り付け用の接続文字列を生成します。
func BuildConnectURI(endpointURL, token, name string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(endpointURL), "/")
	prefix := trimmed
	if strings.HasPrefix(trimmed, "http://") {
		prefix = strings.TrimPrefix(trimmed, "http://")
	}
	params := url.Values{}
	if token != "" {
		params.Set("token", token)
	}
	if name != "" {
		params.Set("name", name)
	}
	if encoded := params.Encode(); encoded != "" {
		return fmt.Sprintf("ahc-worker://%s?%s", prefix, encoded)
	}
	return fmt.Sprintf("ahc-worker://%s", prefix)
}

// FindNode はIDでワーカーを検索します。
func (c WorkersConfig) FindNode(id string) (WorkerNode, int, bool) {
	for i, w := range c.Workers {
		if w.ID == id {
			return w, i, true
		}
	}
	return WorkerNode{}, -1, false
}

// RecalculateSpeedFactors はローカル基準スコアから各ワーカーの speed_factor を更新します。
func (c *WorkersConfig) RecalculateSpeedFactors() {
	if c.Settings.LocalBenchmarkScore <= 0 {
		return
	}
	for i := range c.Workers {
		if c.Workers[i].BenchmarkScore > 0 {
			c.Workers[i].SpeedFactor = c.Workers[i].BenchmarkScore / c.Settings.LocalBenchmarkScore
		}
	}
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}
