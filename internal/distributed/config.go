package distributed

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"
)

const (
	ScheduleModeDeterministic = "deterministic"
	ScheduleModeDynamic       = "dynamic"

	DeployModeDocker = "docker"
	DeployModeNative = "native"

	SpeedFactorAuto   = "auto"
	SpeedFactorManual = "manual"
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
	SpeedFactorMode  string  `toml:"speed_factor_mode" json:"speed_factor_mode"`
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
	return writeWorkersConfig(path, func(string) (WorkersConfig, error) {
		return cfg, nil
	})
}

// UpdateWorkersConfig は CLI と複数の GUI 間で、読み込みから置き換えまでを排他する。
func UpdateWorkersConfig(path string, edit func(*WorkersConfig) error) (WorkersConfig, error) {
	return writeWorkersConfig(path, func(path string) (WorkersConfig, error) {
		cfg, err := LoadWorkersConfig(path)
		if err != nil {
			return WorkersConfig{}, err
		}
		err = edit(&cfg)
		return cfg, err
	})
}

func writeWorkersConfig(path string, next func(string) (WorkersConfig, error)) (WorkersConfig, error) {
	if path == "" {
		var err error
		path, err = DefaultConfigPath()
		if err != nil {
			return WorkersConfig{}, err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return WorkersConfig{}, fmt.Errorf("設定ディレクトリを作成できません: %w", err)
	}
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return WorkersConfig{}, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return WorkersConfig{}, err
	}
	cfg, err := next(path)
	if err != nil {
		return WorkersConfig{}, err
	}
	normalizeConfig(&cfg)
	if err := cfg.Validate(); err != nil {
		return WorkersConfig{}, err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".workers-*.toml")
	if err != nil {
		return WorkersConfig{}, fmt.Errorf("計算資源設定を開けません: %w", err)
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if err := toml.NewEncoder(file).Encode(cfg); err != nil {
		file.Close()
		return WorkersConfig{}, fmt.Errorf("計算資源設定を書き込めません: %w", err)
	}
	if err := file.Close(); err != nil {
		return WorkersConfig{}, fmt.Errorf("計算資源設定を閉じられません: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return WorkersConfig{}, fmt.Errorf("計算資源設定を保存できません: %w", err)
	}
	return cfg, nil
}

// RegisterWorker は同じ接続先の再登録でも ID を維持する。
func (c *WorkersConfig) RegisterWorker(node WorkerNode) WorkerNode {
	node.URL = strings.TrimRight(strings.TrimSpace(node.URL), "/")
	for i, previous := range c.Workers {
		if previous.URL == node.URL {
			node.ID = previous.ID
			if node.BenchmarkScore == 0 && node.Threads == previous.Threads {
				node.BenchmarkScore = previous.BenchmarkScore
				node.BenchmarkThreads = previous.BenchmarkThreads
				node.BenchmarkAt = previous.BenchmarkAt
			}
			if node.Threads == previous.Threads && previous.SpeedFactorMode == SpeedFactorManual {
				node.SpeedFactorMode = SpeedFactorManual
				node.SpeedFactor = previous.SpeedFactor
			}
			c.Workers[i] = node
			return node
		}
	}
	c.Workers = append(c.Workers, node)
	return node
}

// SetLocalThreads は負荷条件が変わった基準値と、そこから算出した速度比を無効にする。
func (c *WorkersConfig) SetLocalThreads(threads int) {
	if c.Settings.LocalThreads == threads {
		return
	}
	for i := range c.Workers {
		w := &c.Workers[i]
		w.refreshSpeedFactor(c.Settings.LocalBenchmarkScore)
		if w.SpeedFactorMode == SpeedFactorAuto {
			w.SpeedFactor = 0
		}
	}
	c.Settings.LocalThreads = threads
	c.Settings.LocalBenchmarkScore = 0
	c.Settings.LocalBenchmarkAt = ""
}

func (w *WorkerNode) ClearCalibration() {
	w.BenchmarkScore = 0
	w.BenchmarkThreads = 0
	w.BenchmarkAt = ""
	w.SpeedFactor = 0
	w.SpeedFactorMode = SpeedFactorAuto
}

func (c *WorkersConfig) AddWorker(node WorkerNode) error {
	for _, w := range c.Workers {
		if w.URL == strings.TrimRight(strings.TrimSpace(node.URL), "/") {
			return fmt.Errorf("この接続先はすでに登録されています: %s", w.Name)
		}
	}
	c.Workers = append(c.Workers, node)
	return nil
}

var ErrWorkerNotFound = errors.New("ワーカーが見つかりません")

func (c *WorkersConfig) RemoveWorker(id string) error {
	_, idx, ok := c.FindNode(id)
	if !ok {
		return fmt.Errorf("%w: %s", ErrWorkerNotFound, id)
	}
	c.Workers = append(c.Workers[:idx], c.Workers[idx+1:]...)
	return nil
}

func (c *WorkersConfig) RemoveDeployment(node WorkerNode) error {
	current, _, exists := c.FindNode(node.ID)
	if !exists {
		return nil
	}
	if current.URL != node.URL || current.Token != node.Token || current.SSHHost != node.SSHHost || current.DeployMode != node.DeployMode || current.ContainerName != node.ContainerName {
		return errors.New("処理中に接続先が更新されたため、現在の登録を保持しました")
	}
	return c.RemoveWorker(node.ID)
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
		// 旧版が並列数変更前の計測を保存している場合も実行に使用しない。
		if w.Threads > 0 && w.BenchmarkThreads > 0 && w.Threads != w.BenchmarkThreads {
			w.ClearCalibration()
		}
		w.refreshSpeedFactor(cfg.Settings.LocalBenchmarkScore)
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
			// ID がない手書き設定も、保存するまでの複数の読み込みで同じノードを指す。
			digest := sha256.Sum256([]byte(w.URL))
			w.ID = fmt.Sprintf("%s-%x", nodeIDPrefix(w.Name), digest[:6])
		}
	}
}

var nonSlugPattern = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)

func GenerateNodeID(name string) string {
	raw := make([]byte, 3)
	_, _ = rand.Read(raw)
	return fmt.Sprintf("%s-%s", nodeIDPrefix(name), hex.EncodeToString(raw))
}

func nodeIDPrefix(name string) string {
	slug := strings.ToLower(strings.Trim(nonSlugPattern.ReplaceAllString(strings.TrimSpace(name), "-"), "-"))
	if slug == "" {
		slug = "worker"
	}
	if len(slug) > 24 {
		slug = slug[:24]
	}
	return slug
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
	if !finiteNonnegative(c.Settings.LocalBenchmarkScore) {
		return errors.New("local_benchmark_score は 0 以上にしてください")
	}
	seenIDs := make(map[string]struct{}, len(c.Workers))
	for i, w := range c.Workers {
		if w.ID == "" {
			return fmt.Errorf("workers[%d].id は必須です", i)
		}
		if w.ID == "local" {
			return fmt.Errorf("workers[%d].id の local はローカル計算資源用の予約名です", i)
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
		if w.SpeedFactorMode != "" && w.SpeedFactorMode != SpeedFactorAuto && w.SpeedFactorMode != SpeedFactorManual {
			return fmt.Errorf("workers[%d].speed_factor_mode は auto または manual にしてください", i)
		}
		if w.SpeedFactorMode == SpeedFactorManual && w.SpeedFactor == 0 {
			return fmt.Errorf("workers[%d].手動の speed_factor は 0 より大きくしてください", i)
		}
		if !finiteNonnegative(w.SpeedFactor) || !finiteNonnegative(w.BenchmarkScore) {
			return fmt.Errorf("workers[%d] の速度係数とベンチマーク値には 0 以上の有限値を指定してください", i)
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

func finiteNonnegative(v float64) bool {
	return v >= 0 && !math.IsInf(v, 0)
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

// SelectedWorkers は指定したIDのノードを登録順で返す。useDefaultsのとき、IDの省略は有効な全ノードを指す。
func (c WorkersConfig) SelectedWorkers(ids []string, useDefaults bool) ([]WorkerNode, error) {
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" {
			selected[id] = true
		}
	}
	explicit := len(selected) > 0
	var workers []WorkerNode
	for _, node := range c.Workers {
		if (explicit && selected[node.ID]) || (!explicit && useDefaults && node.Enabled) {
			workers = append(workers, node)
			delete(selected, node.ID)
		}
	}
	for _, id := range ids {
		if selected[id] {
			return nil, fmt.Errorf("指定された計算資源が見つかりません: %s", id)
		}
	}
	return workers, nil
}

// RecalculateSpeedFactors はローカル基準スコアから各ワーカーの speed_factor を更新します。
func (c *WorkersConfig) RecalculateSpeedFactors() {
	for i := range c.Workers {
		c.Workers[i].refreshSpeedFactor(c.Settings.LocalBenchmarkScore)
	}
}

func (w *WorkerNode) refreshSpeedFactor(localScore float64) {
	if !finiteNonnegative(w.SpeedFactor) {
		return // 設定の検証でエラーにする。
	}
	var measured float64
	if localScore > 0 && w.BenchmarkScore > 0 {
		measured = w.BenchmarkScore / localScore
	}
	if w.SpeedFactorMode == "" {
		// 旧版は手動値と計測比を同じ欄に保存した。実測比と異なる既存値を引き継ぐ。
		w.SpeedFactorMode = SpeedFactorAuto
		if w.SpeedFactor > 0 && w.SpeedFactor != measured {
			w.SpeedFactorMode = SpeedFactorManual
		}
	}
	if w.SpeedFactorMode == SpeedFactorAuto {
		w.SpeedFactor = measured
	}
}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}
