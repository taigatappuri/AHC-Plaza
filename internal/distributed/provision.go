package distributed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	AskpassEnvMode   = "AHC_PLAZA_ASKPASS_MODE"
	AskpassEnvSocket = "AHC_PLAZA_ASKPASS_SOCKET"

	DefaultWorkerPort    = 9090
	DefaultContainerName = "ahc-plaza-worker"
	DefaultVolumeName    = "ahc-plaza-worker-data"
)

var validContainerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]*$`)

// HandleAskpassIfInvoked は OpenSSH の SSH_ASKPASS として自身が開かれた場合にパスワードを出力します。
// main() の先頭で呼び出します。
func HandleAskpassIfInvoked() bool {
	if os.Getenv(AskpassEnvMode) != "1" {
		return false
	}
	conn, err := net.DialTimeout("unix", os.Getenv(AskpassEnvSocket), 5*time.Second)
	if err != nil {
		os.Exit(1)
	}
	defer conn.Close()
	if _, err := io.Copy(os.Stdout, conn); err != nil {
		os.Exit(1)
	}
	return true
}

// CredentialProvider は SSH / sudo でパスワードが必要になったときに呼び出されます。
type CredentialProvider interface {
	RequestSSHPassword(ctx context.Context, prompt string) (string, error)
	RequestSudoPassword(ctx context.Context, prompt string) (string, error)
}

// ProvisionRequest は SSH 経由での自動セットアップ要求です。
type ProvisionRequest struct {
	Target        string `json:"target"`                   // user@host または ~/.ssh/config エイリアス
	Name          string `json:"name,omitempty"`           // 表示名（省略時はホスト名）
	SSHPort       int    `json:"ssh_port,omitempty"`       // 省略時は ssh 設定既定
	SSHUser       string `json:"ssh_user,omitempty"`       // 省略時は target または ssh 設定既定
	SSHKeyPath    string `json:"ssh_key_path,omitempty"`   // 任意
	PublicHost    string `json:"public_host,omitempty"`    // HTTP 接続先ホスト（省略時は自動解決）
	WorkerPort    int    `json:"worker_port,omitempty"`    // デフォルト 9090
	Mode          string `json:"mode,omitempty"`           // "auto", "docker", "native"
	DockerImage   string `json:"docker_image,omitempty"`   // 任意（例: ghcr.io/...）
	ContainerName string `json:"container_name,omitempty"` // デフォルト ahc-plaza-worker
	Threads       int    `json:"threads,omitempty"`        // 0 = ワーカー自動
	Group         string `json:"group,omitempty"`
	Token         string `json:"token,omitempty"`         // 空なら自動生成
	BinaryPath    string `json:"binary_path,omitempty"`   // 転送バイナリ上書き
	RunBenchmark  *bool  `json:"run_benchmark,omitempty"` // デフォルト true
}

// ProvisionResult は自動セットアップの結果です。
type ProvisionResult struct {
	Node      WorkerNode         `json:"node"`
	Health    HealthResponse     `json:"health"`
	Benchmark *BenchmarkResponse `json:"benchmark,omitempty"`
}

// UninstallRequest はリモートワーカーの停止・削除要求です。
type UninstallRequest struct {
	RemoveData bool `json:"remove_data"`
}

type remoteProbe struct {
	OS            string
	Arch          string
	GoArch        string
	NumCPU        int
	HasDocker     bool
	DockerNoSudo  bool
	DockerSudoNoP bool
	HasSudo       bool
	HasGXX        bool
	HasCargo      bool
	HasPahcer     bool
	HasSystemdUsr bool
}

type sshSession struct {
	target      string
	port        int
	user        string
	keyPath     string
	selfBinary  string
	sshPassword string
	sudoPass    string
	creds       CredentialProvider
	log         func(string)
}

func (s *sshSession) baseArgs(batchMode bool) []string {
	args := []string{
		"-o", "ConnectTimeout=12",
		"-o", "ServerAliveInterval=15",
		"-o", "StrictHostKeyChecking=accept-new",
	}
	if batchMode {
		args = append(args, "-o", "BatchMode=yes")
	} else {
		args = append(args, "-o", "NumberOfPasswordPrompts=1")
	}
	if s.port > 0 {
		args = append(args, "-p", strconv.Itoa(s.port))
	}
	if s.user != "" && !strings.Contains(s.target, "@") {
		args = append(args, "-l", s.user)
	}
	if s.keyPath != "" {
		args = append(args, "-i", s.keyPath)
	}
	return args
}

// resolvePublicHost は ssh -G を使って ~/.ssh/config の HostName を解決します。
func (s *sshSession) resolvePublicHost() string {
	host := s.target
	if idx := strings.LastIndex(host, "@"); idx >= 0 {
		host = host[idx+1:]
	}
	args := append([]string{"-G"}, s.baseArgs(true)...)
	args = append(args, "--", s.target)
	out, err := exec.Command("ssh", args...).Output()
	if err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			if strings.HasPrefix(line, "hostname ") {
				resolved := strings.TrimSpace(strings.TrimPrefix(line, "hostname "))
				if resolved != "" {
					return resolved
				}
			}
		}
	}
	return host
}

func (s *sshSession) run(ctx context.Context, remoteCmd string, stdin io.Reader) (string, string, error) {
	// まず現在の認証情報（最初は BatchMode=yes）で試行
	stdout, stderr, err := s.runOnce(ctx, remoteCmd, stdin, s.sshPassword == "")
	if err == nil {
		return stdout, stderr, nil
	}
	if ctx.Err() != nil || !isSSHAuthError(err, stderr) || s.creds == nil || stdin != nil {
		return stdout, stderr, err
	}
	for attempt := 0; attempt < 3; attempt++ {
		prompt := fmt.Sprintf("SSH パスワード（または鍵パスフレーズ）を入力してください (%s)", s.target)
		if attempt > 0 {
			prompt = fmt.Sprintf("認証に失敗しました。SSH パスワードを再入力してください (%s)", s.target)
		}
		pw, credErr := s.creds.RequestSSHPassword(ctx, prompt)
		if credErr != nil {
			return stdout, stderr, credErr
		}
		s.sshPassword = pw
		stdout, stderr, err = s.runOnce(ctx, remoteCmd, nil, false)
		if err == nil {
			return stdout, stderr, nil
		}
		if ctx.Err() != nil || !isSSHAuthError(err, stderr) {
			return stdout, stderr, err
		}
		s.sshPassword = ""
	}
	return stdout, stderr, err
}

func (s *sshSession) runOnce(ctx context.Context, remoteCmd string, stdin io.Reader, batchMode bool) (string, string, error) {
	args := s.baseArgs(batchMode)
	args = append(args, "--", s.target, remoteCmd)
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Stdin = stdin

	if !batchMode && s.sshPassword != "" {
		tmpDir, err := os.MkdirTemp("", "ahc-askpass-*")
		if err != nil {
			return "", "", err
		}
		defer os.RemoveAll(tmpDir)
		// パスワードは 0700 の一時ディレクトリ内のソケットで askpass に直接渡す。
		socket := filepath.Join(tmpDir, "askpass.sock")
		listener, err := net.Listen("unix", socket)
		if err != nil {
			return "", "", err
		}
		done := make(chan struct{})
		go func(password string) {
			defer close(done)
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				_, _ = io.WriteString(conn, password)
				_ = conn.Close()
			}
		}(s.sshPassword)
		defer func() { listener.Close(); <-done }()
		env := filterEnv(os.Environ(), "SSH_ASKPASS", "SSH_ASKPASS_REQUIRE", "DISPLAY", AskpassEnvMode, AskpassEnvSocket)
		env = append(env,
			"DISPLAY=none",
			"SSH_ASKPASS="+s.selfBinary,
			"SSH_ASKPASS_REQUIRE=force",
			AskpassEnvMode+"=1",
			AskpassEnvSocket+"="+socket,
		)
		cmd.Env = env
	}

	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

// runSudo は sudo 経由でリモートコマンドを実行します（必要なら sudo パスワードを要求）。
func (s *sshSession) runSudo(ctx context.Context, cmdBody string) (string, string, error) {
	// sudo の認証エラーを接続先の表示言語によらず判定する。
	remote := "LC_ALL=C sudo -S -p '' sh -c " + shellQuote(cmdBody)
	if s.sudoPass != "" {
		stdout, stderr, err := s.runOnce(ctx, remote, strings.NewReader(s.sudoPass+"\n"), s.sshPassword == "")
		if err == nil || !isSudoPasswordError(stderr) {
			return stdout, stderr, err
		}
		s.sudoPass = ""
	} else {
		stdout, stderr, err := s.run(ctx, "LC_ALL=C sudo -n sh -c "+shellQuote(cmdBody), nil)
		if err == nil || !isSudoPasswordError(stderr) || s.creds == nil {
			return stdout, stderr, err
		}
	}
	var stdout, stderr string
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		prompt := fmt.Sprintf("リモート側 (%s) の sudo パスワードを入力してください", s.target)
		if attempt > 0 {
			prompt = fmt.Sprintf("sudo パスワードが正しくありません。再入力してください (%s)", s.target)
		}
		pw, credErr := s.creds.RequestSudoPassword(ctx, prompt)
		if credErr != nil {
			return stdout, stderr, credErr
		}
		s.sudoPass = pw
		stdout, stderr, err = s.runOnce(ctx, remote, strings.NewReader(s.sudoPass+"\n"), s.sshPassword == "")
		if err == nil {
			return stdout, stderr, nil
		}
		if !isSudoPasswordError(stderr) {
			return stdout, stderr, err
		}
		s.sudoPass = ""
	}
	return stdout, stderr, err
}

func (s *sshSession) uploadFile(ctx context.Context, localPath, remotePath string, mode string) error {
	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()
	return s.upload(ctx, f, remotePath, mode)
}

func (s *sshSession) uploadBytes(ctx context.Context, data []byte, remotePath, mode string) error {
	return s.upload(ctx, bytes.NewReader(data), remotePath, mode)
}

func (s *sshSession) upload(ctx context.Context, reader io.Reader, remotePath, mode string) error {
	// 実行中のバイナリも置換できるよう、転送完了後に同じディレクトリ内で rename する。
	remoteDir := filepath.ToSlash(filepath.Dir(remotePath))
	remoteCmd := fmt.Sprintf(`set -e
umask 077
mkdir -p %s
tmp=$(mktemp %s)
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
chmod %s "$tmp"
mv -f "$tmp" %s`, shellQuote(remoteDir), shellQuote(remoteDir+"/.upload-XXXXXXXX"), mode, shellQuote(remotePath))
	_, stderr, err := s.runOnce(ctx, "sh -c "+shellQuote(remoteCmd), reader, s.sshPassword == "")
	if err != nil {
		return fmt.Errorf("データ転送失敗 (%s): %w (%s)", remotePath, err, strings.TrimSpace(stderr))
	}
	return nil
}

func isSSHAuthError(err error, stderr string) bool {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 255 {
		return false
	}
	low := strings.ToLower(stderr)
	return strings.Contains(low, "permission denied") ||
		strings.Contains(low, "authentication failed") ||
		strings.Contains(low, "passphrase") ||
		strings.Contains(low, "password")
}

func isSudoPasswordError(stderr string) bool {
	low := strings.ToLower(stderr)
	return strings.Contains(low, "password is required") ||
		strings.Contains(low, "a terminal is required") ||
		strings.Contains(low, "sorry, try again") ||
		strings.Contains(low, "incorrect password")
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func filterEnv(env []string, dropKeys ...string) []string {
	drop := make(map[string]bool, len(dropKeys))
	for _, k := range dropKeys {
		drop[k] = true
	}
	out := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		if !drop[key] {
			out = append(out, kv)
		}
	}
	return out
}

// ProvisionRemoteWorker は SSH 経由でリモート計算資源を診断・セットアップ・疎通確認・ベンチマークします。
func ProvisionRemoteWorker(ctx context.Context, req ProvisionRequest, creds CredentialProvider, onLog func(string)) (ProvisionResult, error) {
	logf := func(format string, args ...any) {
		if onLog != nil {
			onLog(fmt.Sprintf(format, args...))
		}
	}
	target := strings.TrimSpace(req.Target)
	if err := validateSSHToken("接続先（target）", target, true); err != nil {
		return ProvisionResult{}, err
	}
	if err := validateSSHToken("SSHユーザー（ssh_user）", strings.TrimSpace(req.SSHUser), false); err != nil {
		return ProvisionResult{}, err
	}
	if err := validateSSHToken("公開ホスト（public_host）", strings.TrimSpace(req.PublicHost), false); err != nil {
		return ProvisionResult{}, err
	}
	if req.SSHPort < 0 || req.SSHPort > 65535 || req.WorkerPort < 0 || req.Threads < 0 {
		return ProvisionResult{}, errors.New("SSH ポート・ワーカーポート・並列数を確認してください")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		return ProvisionResult{}, errors.New("ssh コマンドが見つかりません")
	}
	selfBin, err := os.Executable()
	if err != nil {
		return ProvisionResult{}, fmt.Errorf("実行バイナリパスを取得できません: %w", err)
	}

	workerPort := req.WorkerPort
	if workerPort <= 0 {
		workerPort = DefaultWorkerPort
	}
	if workerPort < 1 || workerPort > 65535 {
		return ProvisionResult{}, fmt.Errorf("worker_port が不正です: %d", workerPort)
	}
	containerName := strings.TrimSpace(req.ContainerName)
	if containerName == "" {
		containerName = DefaultContainerName
	}
	if !validContainerName.MatchString(containerName) {
		return ProvisionResult{}, fmt.Errorf("container_name が不正です: %q", containerName)
	}
	mode := strings.TrimSpace(req.Mode)
	if mode == "" {
		mode = "auto"
	}
	if mode != "auto" && mode != DeployModeDocker && mode != DeployModeNative {
		return ProvisionResult{}, fmt.Errorf("mode は auto / docker / native のいずれかにしてください: %q", mode)
	}

	sess := &sshSession{
		target:     target,
		port:       req.SSHPort,
		user:       strings.TrimSpace(req.SSHUser),
		keyPath:    strings.TrimSpace(req.SSHKeyPath),
		selfBinary: selfBin,
		creds:      creds,
		log:        onLog,
	}

	// 1. SSH 接続＆リモート環境診断
	logf("SSH 接続してリモート環境を診断しています (%s)...", target)
	probe, err := probeRemoteHost(ctx, sess)
	if err != nil {
		return ProvisionResult{}, err
	}
	logf("診断完了: %s/%s (%d cores), docker=%v, g++=%v, cargo=%v, pahcer=%v",
		probe.OS, probe.GoArch, probe.NumCPU, probe.HasDocker, probe.HasGXX, probe.HasCargo, probe.HasPahcer)

	if probe.OS != "linux" {
		return ProvisionResult{}, fmt.Errorf("現在は Linux リモートホストのみ自動セットアップに対応しています (検出: %s)", probe.OS)
	}
	if probe.GoArch != "amd64" && probe.GoArch != "arm64" {
		return ProvisionResult{}, fmt.Errorf("未対応の CPU アーキテクチャです: %s", probe.Arch)
	}

	// 2. デプロイ方式決定
	deployMode := mode
	if deployMode == "auto" {
		if probe.HasDocker {
			deployMode = DeployModeDocker
		} else {
			deployMode = DeployModeNative
		}
	}
	if deployMode == DeployModeDocker && !probe.HasDocker {
		return ProvisionResult{}, errors.New("リモートに docker が見つかりません（ネイティブモードを選ぶか docker をインストールしてください）")
	}
	if deployMode == DeployModeNative && (!probe.HasGXX || !probe.HasPahcer) {
		return ProvisionResult{}, fmt.Errorf("ネイティブモードにはリモート側の g++ と pahcer が必要です (g++=%v, pahcer=%v, cargo=%v)",
			probe.HasGXX, probe.HasPahcer, probe.HasCargo)
	}

	// 3. 認証トークン準備
	token := strings.TrimSpace(req.Token)
	if token == "" {
		token, err = GenerateToken()
		if err != nil {
			return ProvisionResult{}, err
		}
	}

	// 4. セットアップ実行
	switch deployMode {
	case DeployModeDocker:
		if err := deployDockerWorker(ctx, sess, probe, req, containerName, workerPort, token, logf); err != nil {
			return ProvisionResult{}, err
		}
	case DeployModeNative:
		if err := deployNativeWorker(ctx, sess, probe, req, workerPort, token, logf); err != nil {
			return ProvisionResult{}, err
		}
	}

	// 5. HTTP 疎通テスト
	publicHost := strings.TrimSpace(req.PublicHost)
	if publicHost == "" {
		publicHost = sess.resolvePublicHost()
	}
	endpointURL := "http://" + net.JoinHostPort(publicHost, strconv.Itoa(workerPort))
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = publicHost
	}

	node := WorkerNode{
		ID:            GenerateNodeID(name),
		Name:          name,
		URL:           endpointURL,
		Token:         token,
		Threads:       req.Threads,
		Enabled:       true,
		Group:         strings.TrimSpace(req.Group),
		SSHHost:       target,
		SSHPort:       req.SSHPort,
		SSHUser:       strings.TrimSpace(req.SSHUser),
		SSHKeyPath:    strings.TrimSpace(req.SSHKeyPath),
		DeployMode:    deployMode,
		ContainerName: containerName,
	}
	if deployMode == DeployModeNative {
		node.ContainerName = ""
	}

	logf("ワーカーへの HTTP 接続を確認しています (%s)...", endpointURL)
	client := NewWorkerClient(node, 1.0)
	var health HealthResponse
	var lastErr error
	for attempt := 0; attempt < 15; attempt++ {
		if ctx.Err() != nil {
			return ProvisionResult{}, ctx.Err()
		}
		health, lastErr = client.Health(ctx)
		if lastErr == nil {
			break
		}
		select {
		case <-ctx.Done():
			return ProvisionResult{}, ctx.Err()
		case <-time.After(1 * time.Second):
		}
	}
	if lastErr != nil {
		return ProvisionResult{}, fmt.Errorf("ワーカー起動後の HTTP 疎通確認に失敗しました (%s): %w（ファイアウォールでポート %d が閉じている可能性があります）", endpointURL, lastErr, workerPort)
	}
	logf("HTTP 疎通確認 OK: %s/%s, %d cores, pahcer=%v, g++=%v, cargo=%v",
		health.OS, health.Arch, health.NumCPU, health.HasPahcer, health.HasGXX, health.HasCargo)

	res := ProvisionResult{Node: node, Health: health}

	// 6. 並列ベンチマーク計測（デフォルト ON）
	runBench := true
	if req.RunBenchmark != nil {
		runBench = *req.RunBenchmark
	}
	if runBench {
		benchThreads := node.Threads
		if benchThreads <= 0 {
			benchThreads = health.DefaultThreads
		}
		logf("並列実効ベンチマークを実行しています (threads=%d)...", benchThreads)
		if bench, err := client.Benchmark(ctx, benchThreads); err == nil {
			res.Benchmark = &bench
			res.Node.BenchmarkScore = bench.Score
			res.Node.BenchmarkThreads = bench.Threads
			res.Node.BenchmarkAt = nowRFC3339()
			logf("ベンチマーク完了: score=%.1f (%s, %dms)", bench.Score, bench.Method, bench.DurationMS)
		} else {
			logf("ベンチマークをスキップしました: %v", err)
		}
	}
	return res, nil
}

// SaveProvisionedWorker は初回のローカル基準値を実測し、同じ接続先の再セットアップでは ID を引き継ぐ。
func SaveProvisionedWorker(ctx context.Context, path string, res ProvisionResult) (WorkerNode, error) {
	cfg, err := LoadWorkersConfig(path)
	if err != nil {
		return WorkerNode{}, err
	}
	var local BenchmarkResponse
	if res.Benchmark != nil && cfg.Settings.LocalBenchmarkScore == 0 {
		local, err = RunParallelBenchmark(ctx, cfg.Settings.LocalThreads)
		if err != nil {
			return WorkerNode{}, err
		}
	}
	var node WorkerNode
	saved, err := UpdateWorkersConfig(path, func(current *WorkersConfig) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if local.Score > 0 && current.Settings.LocalBenchmarkScore == 0 && current.Settings.LocalThreads == cfg.Settings.LocalThreads {
			current.Settings.LocalBenchmarkScore = local.Score
			current.Settings.LocalBenchmarkAt = nowRFC3339()
		}
		node = current.RegisterWorker(res.Node)
		current.RecalculateSpeedFactors()
		return nil
	})
	if err != nil {
		return WorkerNode{}, err
	}
	node, _, _ = saved.FindNode(node.ID)
	return node, nil
}

func probeRemoteHost(ctx context.Context, sess *sshSession) (remoteProbe, error) {
	script := `
export PATH="$HOME/.cargo/bin:$HOME/.local/bin:$PATH"
printf 'OS=%s\n' "$(uname -s | tr '[:upper:]' '[:lower:]')"
printf 'ARCH=%s\n' "$(uname -m)"
printf 'CPU=%s\n' "$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || echo 1)"
printf 'HAS_DOCKER=%s\n' "$(command -v docker >/dev/null 2>&1 && echo 1 || echo 0)"
printf 'DOCKER_NOSUDO=%s\n' "$(docker info >/dev/null 2>&1 && echo 1 || echo 0)"
printf 'HAS_SUDO=%s\n' "$(command -v sudo >/dev/null 2>&1 && echo 1 || echo 0)"
printf 'DOCKER_SUDONOP=%s\n' "$(sudo -n docker info >/dev/null 2>&1 && echo 1 || echo 0)"
printf 'HAS_GXX=%s\n' "$(command -v g++ >/dev/null 2>&1 && echo 1 || echo 0)"
printf 'HAS_CARGO=%s\n' "$(command -v cargo >/dev/null 2>&1 && echo 1 || echo 0)"
printf 'HAS_PAHCER=%s\n' "$(command -v pahcer >/dev/null 2>&1 && echo 1 || echo 0)"
printf 'HAS_SYSTEMD=%s\n' "$(systemctl --user status >/dev/null 2>&1 && echo 1 || echo 0)"
`
	stdout, stderr, err := sess.run(ctx, "sh -c "+shellQuote(script), nil)
	if err != nil {
		return remoteProbe{}, fmt.Errorf("SSH 診断に失敗しました: %w (%s)", err, strings.TrimSpace(stderr))
	}
	kv := map[string]string{}
	for _, line := range strings.Split(stdout, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			kv[k] = v
		}
	}
	cpu, _ := strconv.Atoi(kv["CPU"])
	if cpu < 1 {
		cpu = 1
	}
	return remoteProbe{
		OS:            kv["OS"],
		Arch:          kv["ARCH"],
		GoArch:        normalizeArch(kv["ARCH"]),
		NumCPU:        cpu,
		HasDocker:     kv["HAS_DOCKER"] == "1",
		DockerNoSudo:  kv["DOCKER_NOSUDO"] == "1",
		DockerSudoNoP: kv["DOCKER_SUDONOP"] == "1",
		HasSudo:       kv["HAS_SUDO"] == "1",
		HasGXX:        kv["HAS_GXX"] == "1",
		HasCargo:      kv["HAS_CARGO"] == "1",
		HasPahcer:     kv["HAS_PAHCER"] == "1",
		HasSystemdUsr: kv["HAS_SYSTEMD"] == "1",
	}, nil
}

func normalizeArch(arch string) string {
	switch strings.ToLower(strings.TrimSpace(arch)) {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64":
		return "arm64"
	default:
		return arch
	}
}

func (s *sshSession) uploadWorkerBinary(ctx context.Context, explicitPath, targetGoArch, remotePath string, logf func(string, ...any)) error {
	if explicitPath == "" {
		if worker, err := workerBundle.Open("workerbin/ahc-plaza-linux-" + targetGoArch); err == nil {
			defer worker.Close()
			logf("同梱の linux/%s 用ワーカーを使用します", targetGoArch)
			return s.upload(ctx, worker, remotePath, "0755")
		}
	}
	binPath, cleanup, err := resolveTransferBinary(ctx, explicitPath, targetGoArch, logf)
	if err != nil {
		return err
	}
	defer cleanup()
	return s.uploadFile(ctx, binPath, remotePath, "0755")
}

func resolveTransferBinary(ctx context.Context, explicitPath, targetGoArch string, logf func(string, ...any)) (string, func(), error) {
	if explicitPath != "" {
		if _, err := os.Stat(explicitPath); err != nil {
			return "", func() {}, fmt.Errorf("指定バイナリが見つかりません: %w", err)
		}
		return explicitPath, func() {}, nil
	}
	if runtime.GOOS == "linux" && runtime.GOARCH == targetGoArch {
		self, err := os.Executable()
		if err != nil {
			return "", func() {}, err
		}
		return self, func() {}, nil
	}
	// 異アーキテクチャ時: まずソースツリーと go があれば最新ソースから自動クロスビルド
	if self, err := os.Executable(); err == nil {
		selfDir := filepath.Dir(self)
		if _, goErr := exec.LookPath("go"); goErr == nil {
			searchDirs := []string{selfDir}
			if wd, wdErr := os.Getwd(); wdErr == nil && wd != selfDir {
				searchDirs = append([]string{wd}, searchDirs...)
			}
			for _, dir := range searchDirs {
				if _, statErr := os.Stat(filepath.Join(dir, "cmd", "ahc-plaza", "main.go")); statErr == nil {
					tmpDir, err := os.MkdirTemp("", "ahc-plaza-xbuild-*")
					if err != nil {
						return "", func() {}, err
					}
					outBin := filepath.Join(tmpDir, "ahc-plaza")
					logf("リモート向け (linux/%s) にバイナリを自動クロスビルドしています...", targetGoArch)
					cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-o", outBin, "./cmd/ahc-plaza")
					cmd.Dir = dir
					cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+targetGoArch)
					if out, buildErr := cmd.CombinedOutput(); buildErr == nil {
						return outBin, func() { _ = os.RemoveAll(tmpDir) }, nil
					} else {
						_ = os.RemoveAll(tmpDir)
						return "", func() {}, fmt.Errorf("クロスビルドに失敗しました: %w (%s)", buildErr, strings.TrimSpace(string(out)))
					}
				}
			}
		}
		// ソースが無い配布環境では同一ディレクトリの事前ビルド済みバイナリを探す
		candidate := filepath.Join(selfDir, "ahc-plaza-linux-"+targetGoArch)
		if info, statErr := os.Stat(candidate); statErr == nil && info.Mode().IsRegular() {
			logf("事前ビルド済みバイナリを使用します: %s", candidate)
			return candidate, func() {}, nil
		}
	}
	return "", func() {}, fmt.Errorf("ローカル(%s/%s)とリモート(linux/%s)のアーキテクチャが異なります。binary_path で linux/%s 用バイナリを指定してください",
		runtime.GOOS, runtime.GOARCH, targetGoArch, targetGoArch)
}

func runDockerCommand(ctx context.Context, sess *sshSession, probe remoteProbe, cmd string) (string, string, error) {
	if probe.DockerNoSudo {
		return sess.run(ctx, cmd, nil)
	}
	if probe.HasSudo {
		return sess.runSudo(ctx, cmd)
	}
	return sess.run(ctx, cmd, nil)
}

// 旧版のコンテナはエントリーポイントとデータボリュームでも識別できる。
func removeWorkerContainerCommand(name string) string {
	return fmt.Sprintf(`set -e
names=$(docker container ls -a --format '{{.Names}}')
if printf '%%s\n' "$names" | grep -Fxq -- %[1]s; then
  owner=$(docker container inspect --format '{{index .Config.Labels "io.ahc-plaza.worker"}}' %[1]s)
  if [ "$owner" != "1" ]; then
    entry=$(docker container inspect --format '{{json .Config.Entrypoint}}' %[1]s)
    volume=$(docker container inspect --format '{{range .Mounts}}{{if eq .Destination "/data"}}{{.Name}}{{end}}{{end}}' %[1]s)
    if [ "$entry" != '["/usr/local/bin/ahc-plaza","worker","serve"]' ] || [ "$volume" != %[2]s ]; then
      echo '同名の別コンテナが存在するため削除できません' >&2
      exit 1
    fi
  fi
  docker container rm -f %[1]s >/dev/null
fi
`, shellQuote(name), shellQuote(containerVolumeName(name)))
}

func deployDockerWorker(ctx context.Context, sess *sshSession, probe remoteProbe, req ProvisionRequest, containerName string, workerPort int, token string, logf func(string, ...any)) error {
	image := strings.TrimSpace(req.DockerImage)
	if image != "" {
		logf("Docker イメージを取得しています: %s", image)
		if _, stderr, err := runDockerCommand(ctx, sess, probe, "docker pull "+shellQuote(image)); err != nil {
			return fmt.Errorf("docker pull に失敗しました: %w (%s)", err, strings.TrimSpace(stderr))
		}
	} else {
		image = strings.ToLower(containerName) + ":local"

		buildDir := "/tmp/ahc-plaza-worker-build-" + strconv.FormatInt(time.Now().UnixNano(), 10)
		defer func() {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_, _, _ = sess.runOnce(cleanupCtx, "rm -rf "+shellQuote(buildDir), nil, sess.sshPassword == "")
		}()
		logf("リモートへ Dockerfile とバイナリを転送しています...")
		if err := sess.uploadBytes(ctx, []byte(EmbeddedWorkerDockerfile), buildDir+"/Dockerfile", "0644"); err != nil {
			return err
		}
		if err := sess.uploadWorkerBinary(ctx, req.BinaryPath, probe.GoArch, buildDir+"/ahc-plaza", logf); err != nil {
			return err
		}
		logf("リモートで Docker イメージをビルドしています（初回は数分かかります）...")
		buildCmd := fmt.Sprintf("docker build -t %s %s", shellQuote(image), shellQuote(buildDir))
		if _, stderr, err := runDockerCommand(ctx, sess, probe, buildCmd); err != nil {
			return fmt.Errorf("docker build に失敗しました: %w (%s)", err, strings.TrimSpace(stderr))
		}
	}

	logf("ワーカーコンテナを起動しています (%s, port=%d)...", containerName, workerPort)
	listenAddr := fmt.Sprintf("0.0.0.0:%d", workerPort)
	volumeName := containerVolumeName(containerName)
	startCmd := fmt.Sprintf(
		"docker run -d --label io.ahc-plaza.worker=1 --name %s --restart unless-stopped --network host -v %s:/data -e AHC_PLAZA_WORKER_LISTEN=%s -e AHC_PLAZA_WORKER_TOKEN=%s -e AHC_PLAZA_WORKER_THREADS=%d %s",
		shellQuote(containerName),
		shellQuote(volumeName),
		shellQuote(listenAddr),
		shellQuote(token),
		req.Threads,
		shellQuote(image),
	)
	if _, stderr, err := runDockerCommand(ctx, sess, probe, "sh -c "+shellQuote(removeWorkerContainerCommand(containerName)+startCmd)); err != nil {
		return fmt.Errorf("docker run に失敗しました: %w (%s)", err, strings.TrimSpace(stderr))
	}
	return nil
}

func deployNativeWorker(ctx context.Context, sess *sshSession, probe remoteProbe, req ProvisionRequest, workerPort int, token string, logf func(string, ...any)) error {
	stdout, stderr, homeErr := sess.run(ctx, "printf '%s' \"$HOME\"", nil)
	home := strings.TrimSpace(stdout)
	if homeErr != nil || home == "" {
		return fmt.Errorf("リモートの HOME ディレクトリを取得できません: %w (%s)", homeErr, strings.TrimSpace(stderr))
	}
	workerBin := home + "/.local/share/ahc-plaza-worker/bin/ahc-plaza"
	logf("リモートへワーカー専用バイナリを転送しています (%s)...", workerBin)
	if err := sess.uploadWorkerBinary(ctx, req.BinaryPath, probe.GoArch, workerBin, logf); err != nil {
		return err
	}
	return startNativeService(ctx, sess, probe, home, workerPort, req.Threads, token, logf)
}

// 異常終了後の PID が別プロセスに再利用されていた場合は、そのプロセスを停止しない。
const stopNativeProcess = `set -e
data="$HOME/.local/share/ahc-plaza-worker"
pidfile="$data/worker.pid"
if [ -f "$pidfile" ]; then
  pid=$(cat "$pidfile")
  case "$pid" in ''|*[!0-9]*) pid=0;; esac
  if [ "$pid" -gt 1 ] && [ -r "/proc/$pid/cmdline" ]; then
    exe=$(readlink "/proc/$pid/exe" || true)
    case "${exe% (deleted)}" in "$data/bin/ahc-plaza"|"$HOME/.local/bin/ahc-plaza")
      if tr '\0' '\n' < "/proc/$pid/cmdline" | grep -Fxq -- "$data"; then
        kill "$pid"
        i=0
        while [ -e "/proc/$pid/exe" ]; do
          i=$((i+1))
          [ "$i" -lt 100 ] || { echo 'ワーカーの停止を確認できません' >&2; exit 1; }
          sleep 0.1
        done
      fi
    ;; esac
  fi
  rm -f "$pidfile"
fi
`

func startNativeService(ctx context.Context, sess *sshSession, probe remoteProbe, home string, workerPort, threads int, token string, logf func(string, ...any)) error {
	dataDir := home + "/.local/share/ahc-plaza-worker"
	if err := sess.uploadBytes(ctx, []byte(token+"\n"), dataDir+"/token", "0600"); err != nil {
		return err
	}
	listenAddr := fmt.Sprintf("0.0.0.0:%d", workerPort)
	if _, stderr, err := sess.run(ctx, "sh -c "+shellQuote(stopNativeProcess), nil); err != nil {
		return fmt.Errorf("既存ワーカーを停止できません: %w (%s)", err, strings.TrimSpace(stderr))
	}
	if probe.HasSystemdUsr {
		logf("systemd --user サービスとしてワーカーを登録・起動しています...")
		unit := fmt.Sprintf(`[Unit]
Description=AHC Plaza Distributed Worker
After=network-online.target

[Service]
Type=simple
Environment="PATH=%%h/.cargo/bin:%%h/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
ExecStart="%%h/.local/share/ahc-plaza-worker/bin/ahc-plaza" worker serve --listen %s --data-dir "%%h/.local/share/ahc-plaza-worker" --threads %d
Restart=on-failure
RestartSec=3

[Install]
WantedBy=default.target
`, listenAddr, threads)
		unitPath := home + "/.config/systemd/user/ahc-plaza-worker.service"
		if err := sess.uploadBytes(ctx, []byte(unit), unitPath, "0644"); err != nil {
			return err
		}
		if _, stderr, err := sess.run(ctx, "systemctl --user daemon-reload && systemctl --user enable ahc-plaza-worker.service && systemctl --user restart ahc-plaza-worker.service", nil); err != nil {
			return fmt.Errorf("systemd サービス起動に失敗しました: %w (%s)", err, strings.TrimSpace(stderr))
		}
		return nil
	}
	logf("バックグラウンドプロセスとしてワーカーを起動しています...")
	pidFile := dataDir + "/worker.pid"
	logFile := dataDir + "/worker.log"
	cmd := fmt.Sprintf(
		"export PATH=\"$HOME/.cargo/bin:$HOME/.local/bin:$PATH\"; nohup %s worker serve --listen %s --data-dir %s --threads %d >%s 2>&1 </dev/null & echo $! > %s",
		shellQuote(dataDir+"/bin/ahc-plaza"), shellQuote(listenAddr), shellQuote(dataDir), threads,
		shellQuote(logFile), shellQuote(pidFile),
	)
	if _, stderr, err := sess.run(ctx, "sh -c "+shellQuote(cmd), nil); err != nil {
		return fmt.Errorf("ネイティブワーカー起動に失敗しました: %w (%s)", err, strings.TrimSpace(stderr))
	}
	return nil
}

// UninstallRemoteWorker は SSH 経由でリモートワーカーを停止・削除します。
func UninstallRemoteWorker(ctx context.Context, node WorkerNode, req UninstallRequest, creds CredentialProvider, onLog func(string)) error {
	logf := func(format string, args ...any) {
		if onLog != nil {
			onLog(fmt.Sprintf(format, args...))
		}
	}
	target := strings.TrimSpace(node.SSHHost)
	if err := validateSSHToken("SSH接続先", target, true); err != nil {
		return errors.New("このノードには有効な SSH 接続先が記録されていないため自動アンインストールできません")
	}
	selfBin, err := os.Executable()
	if err != nil {
		return err
	}
	sess := &sshSession{
		target:     target,
		port:       node.SSHPort,
		user:       node.SSHUser,
		keyPath:    node.SSHKeyPath,
		selfBinary: selfBin,
		creds:      creds,
		log:        onLog,
	}
	logf("リモートホスト (%s) に接続しています...", target)
	probe, err := probeRemoteHost(ctx, sess)
	if err != nil {
		return err
	}

	if node.DeployMode == DeployModeDocker || node.ContainerName != "" {
		containerName := node.ContainerName
		if containerName == "" {
			containerName = DefaultContainerName
		}
		if !validContainerName.MatchString(containerName) {
			return fmt.Errorf("container_name が不正です: %q", containerName)
		}
		logf("Docker コンテナ (%s) を停止・削除しています...", containerName)
		volumeName := containerVolumeName(containerName)
		cmd := removeWorkerContainerCommand(containerName)
		if req.RemoveData {
			logf("キャッシュボリューム (%s) も削除します...", volumeName)
			cmd += fmt.Sprintf(`volumes=$(docker volume ls --format '{{.Name}}')
if printf '%%s\n' "$volumes" | grep -Fxq -- %[1]s; then
  docker volume rm %[1]s >/dev/null
fi`, shellQuote(volumeName))
		}
		if _, stderr, err := runDockerCommand(ctx, sess, probe, "sh -c "+shellQuote(cmd)); err != nil {
			return fmt.Errorf("Docker アンインストールに失敗しました: %w (%s)", err, strings.TrimSpace(stderr))
		}
		logf("Docker ワーカーを削除しました。")
		return nil
	}

	logf("ネイティブワーカーを停止・削除しています...")
	script := stopNativeProcess + `
unit="$HOME/.config/systemd/user/ahc-plaza-worker.service"
if [ -f "$unit" ]; then
  systemctl --user disable --now ahc-plaza-worker.service
  rm -f "$unit"
  systemctl --user daemon-reload
fi
rm -f "$data/bin/ahc-plaza"
`
	if req.RemoveData {
		script += `rm -rf "$HOME/.local/share/ahc-plaza-worker"` + "\n"
	}
	if _, stderr, err := sess.run(ctx, "sh -c "+shellQuote(script), nil); err != nil {
		return fmt.Errorf("ネイティブワーカーの削除に失敗しました: %w (%s)", err, strings.TrimSpace(stderr))
	}
	logf("ネイティブワーカーを削除しました。")
	return nil
}

func containerVolumeName(containerName string) string {
	if containerName == "" || containerName == DefaultContainerName {
		return DefaultVolumeName
	}
	return containerName + "-data"
}

func validateSSHToken(label, value string, required bool) error {
	if value == "" {
		if required {
			return fmt.Errorf("%sは必須です", label)
		}
		return nil
	}
	if strings.HasPrefix(value, "-") {
		return fmt.Errorf("%sは '-' で始められません", label)
	}
	if strings.ContainsAny(value, "\r\n\t \x00") {
		return fmt.Errorf("%sに空白や制御文字は使用できません", label)
	}
	return nil
}

// DiscoveredPeer は Tailscale 等から検出された接続候補です。
type DiscoveredPeer struct {
	Source  string `json:"source"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	IP      string `json:"ip"`
	OS      string `json:"os"`
	Online  bool   `json:"online"`
	DNSName string `json:"dns_name,omitempty"`
}

// DiscoverTailscalePeers はローカルに tailscale CLI がある場合のみオンライン端末を候補として返します。
func DiscoverTailscalePeers(ctx context.Context) []DiscoveredPeer {
	path, err := exec.LookPath("tailscale")
	if err != nil {
		return []DiscoveredPeer{}
	}
	cmdCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cmdCtx, path, "status", "--json").Output()
	if err != nil {
		return []DiscoveredPeer{}
	}
	var parsed struct {
		Peer map[string]struct {
			HostName     string   `json:"HostName"`
			DNSName      string   `json:"DNSName"`
			OS           string   `json:"OS"`
			Online       bool     `json:"Online"`
			TailscaleIPs []string `json:"TailscaleIPs"`
		} `json:"Peer"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return []DiscoveredPeer{}
	}
	peers := make([]DiscoveredPeer, 0, len(parsed.Peer))
	for _, p := range parsed.Peer {
		if !p.Online || len(p.TailscaleIPs) == 0 {
			continue
		}
		ipv4 := p.TailscaleIPs[0]
		for _, ip := range p.TailscaleIPs {
			if parsedIP := net.ParseIP(ip); parsedIP != nil && parsedIP.To4() != nil {
				ipv4 = ip
				break
			}
		}
		dns := strings.TrimSuffix(p.DNSName, ".")
		host := ipv4
		if dns != "" {
			host = dns
		}
		name := p.HostName
		if name == "" {
			name = host
		}
		peers = append(peers, DiscoveredPeer{
			Source:  "tailscale",
			Name:    name,
			Host:    host,
			IP:      ipv4,
			OS:      p.OS,
			Online:  p.Online,
			DNSName: dns,
		})
	}
	return peers
}
