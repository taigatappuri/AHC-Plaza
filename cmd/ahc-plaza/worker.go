package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/taigatappuri/AHC-Plaza/internal/distributed"
)

func executeWorker(args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Println(`Usage:
  ahc-plaza worker serve [--listen 0.0.0.0:9090] [--token <TOKEN>] [--data-dir <DIR>] [--threads 0] [--max-cache-mb 5120]
  ahc-plaza worker clean [--data-dir <DIR>]`)
		return nil
	}
	switch args[0] {
	case "serve":
		return executeWorkerServe(args[1:])
	case "clean":
		return executeWorkerClean(args[1:])
	default:
		return &commandError{Code: 2, Err: fmt.Errorf("unknown worker subcommand: %s", args[0])}
	}
}

func defaultWorkerDataDir() string {
	if env := strings.TrimSpace(os.Getenv("AHC_PLAZA_WORKER_DATA_DIR")); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(os.TempDir(), "ahc-plaza-worker")
	}
	return filepath.Join(home, ".cache", "ahc-plaza-worker")
}

func executeWorkerServe(args []string) error {
	defaultListen := strings.TrimSpace(os.Getenv("AHC_PLAZA_WORKER_LISTEN"))
	if defaultListen == "" {
		defaultListen = fmt.Sprintf("0.0.0.0:%d", distributed.DefaultWorkerPort)
	}
	defaultToken := strings.TrimSpace(os.Getenv("AHC_PLAZA_WORKER_TOKEN"))
	defaultThreads := 0
	if envThr := strings.TrimSpace(os.Getenv("AHC_PLAZA_WORKER_THREADS")); envThr != "" {
		if parsed, err := strconv.Atoi(envThr); err == nil && parsed >= 0 {
			defaultThreads = parsed
		}
	}

	flags := flag.NewFlagSet("worker serve", flag.ContinueOnError)
	listenAddr := flags.String("listen", defaultListen, "listen address")
	token := flags.String("token", defaultToken, "bearer auth token (auto-generated if empty)")
	dataDir := flags.String("data-dir", defaultWorkerDataDir(), "worker data/cache directory")
	threads := flags.Int("threads", defaultThreads, "default worker threads (0 = CPU count)")
	maxCacheMB := flags.Int64("max-cache-mb", 5120, "maximum cache size in MiB")
	pahcerBinary := flags.String("pahcer", "pahcer", "pahcer executable")
	if err := flags.Parse(args); err != nil {
		return &commandError{Code: 2, Err: err}
	}

	ws, err := distributed.NewWorkerServer(distributed.WorkerServerOptions{
		DataDir:        *dataDir,
		Token:          *token,
		DefaultThreads: *threads,
		MaxCacheBytes:  *maxCacheMB << 20,
		PahcerBinary:   *pahcerBinary,
		Version:        version,
	})
	if err != nil {
		return err
	}
	defer ws.Close()

	listener, err := net.Listen("tcp", *listenAddr)
	if err != nil {
		return fmt.Errorf("ワーカーサーバーを起動できません: %w", err)
	}
	defer listener.Close()

	_, portStr, _ := net.SplitHostPort(listener.Addr().String())
	portNum, _ := strconv.Atoi(portStr)
	hostname, _ := os.Hostname()
	fmt.Printf("AHC Plaza Worker listening on %s (threads=%d, data=%s)\n", listener.Addr().String(), ws.DefaultThreads, *dataDir)
	if *token == "" {
		fmt.Printf("Auth token persisted to: %s\n", ws.TokenFilePath)
	}
	endpoints := distributed.DetectEndpointAddresses(portNum)
	if len(endpoints) > 0 {
		fmt.Println("\nQuick connect (copy & paste into AHC Plaza GUI or CLI):")
		for _, ep := range endpoints {
			fmt.Printf("  [%s] %s\n", ep.Label, distributed.BuildConnectURI(ep.URL, ws.Token, hostname))
		}
		fmt.Println()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Handler: ws.Handler()}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(listener)
	}()
	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return nil
	}
}

func executeWorkerClean(args []string) error {
	flags := flag.NewFlagSet("worker clean", flag.ContinueOnError)
	dataDir := flags.String("data-dir", defaultWorkerDataDir(), "worker data/cache directory")
	if err := flags.Parse(args); err != nil {
		return &commandError{Code: 2, Err: err}
	}
	cache, err := distributed.NewWorkerCache(*dataDir, 0)
	if err != nil {
		return err
	}
	if err := cache.CleanAll(); err != nil {
		return err
	}
	fmt.Printf("Cleaned worker cache: %s\n", *dataDir)
	return nil
}

func executeWorkers(args []string) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Println(`Usage:
  ahc-plaza workers list
  ahc-plaza workers add <ahc-worker://...> | [--name <NAME> --url <URL> --token <TOKEN> --threads 0]
  ahc-plaza workers setup <user@host> [--name <NAME>] [--worker-port 9090] [--mode auto|docker|native] [--threads 0]
  ahc-plaza workers test [worker-id]
  ahc-plaza workers benchmark [--local | worker-id]
  ahc-plaza workers remove <worker-id>
  ahc-plaza workers uninstall <worker-id> [--remove-data]`)
		return nil
	}
	switch args[0] {
	case "list":
		return executeWorkersList()
	case "add":
		return executeWorkersAdd(args[1:])
	case "setup":
		return executeWorkersSetup(args[1:])
	case "test":
		return executeWorkersTest(args[1:])
	case "benchmark":
		return executeWorkersBenchmark(args[1:])
	case "remove":
		return executeWorkersRemove(args[1:])
	case "uninstall":
		return executeWorkersUninstall(args[1:])
	default:
		return &commandError{Code: 2, Err: fmt.Errorf("unknown workers subcommand: %s", args[0])}
	}
}

func executeWorkersList() error {
	cfg, err := distributed.LoadWorkersConfig("")
	if err != nil {
		return err
	}
	fmt.Printf("Mode: %s | IncludeLocal: %t | TimeScaling: %t | LocalBench: %.1f\n",
		cfg.Settings.DefaultScheduleMode, cfg.Settings.IncludeLocal, cfg.Settings.TimeScaling, cfg.Settings.LocalBenchmarkScore)
	if len(cfg.Workers) == 0 {
		fmt.Println("No remote workers configured.")
		return nil
	}
	for _, w := range cfg.Workers {
		state := "disabled"
		if w.Enabled {
			state = "enabled"
		}
		fmt.Printf("- %s (%s) [%s] url=%s threads=%d speed=%.2fx deploy=%s\n",
			w.Name, w.ID, state, w.URL, w.Threads, w.EffectiveSpeedFactor(cfg.Settings.LocalBenchmarkScore), w.DeployMode)
	}
	return nil
}

// Go の flag は最初の位置引数で解析を止めるので、接続先の前後のオプションを受け取る。
func parseWorkerTarget(flags *flag.FlagSet, args []string) (string, error) {
	if err := flags.Parse(args); err != nil {
		return "", &commandError{Code: 2, Err: err}
	}
	if flags.NArg() == 0 {
		return "", nil
	}
	target := flags.Arg(0)
	if err := flags.Parse(flags.Args()[1:]); err != nil {
		return "", &commandError{Code: 2, Err: err}
	}
	if flags.NArg() != 0 {
		return "", &commandError{Code: 2, Err: errors.New("接続先は1つだけ指定してください")}
	}
	return target, nil
}

func executeWorkersAdd(args []string) error {
	flags := flag.NewFlagSet("workers add", flag.ContinueOnError)
	name := flags.String("name", "", "worker display name")
	endpointURL := flags.String("url", "", "worker HTTP URL")
	token := flags.String("token", "", "bearer auth token")
	threads := flags.Int("threads", 0, "worker threads (0=auto)")
	group := flags.String("group", "", "optional group label")
	skipTest := flags.Bool("no-test", false, "skip connectivity test")
	target, err := parseWorkerTarget(flags, args)
	if err != nil {
		return err
	}
	var node distributed.WorkerNode
	if target != "" {
		node, err = distributed.ParseConnectURI(target)
		if err != nil {
			return &commandError{Code: 2, Err: err}
		}
		if *name != "" {
			node.Name = *name
		}
		if *threads > 0 {
			node.Threads = *threads
		}
		if *group != "" {
			node.Group = *group
		}
	} else {
		if *endpointURL == "" {
			return &commandError{Code: 2, Err: errors.New("ahc-worker://... または --url を指定してください")}
		}
		n := *name
		if n == "" {
			n = *endpointURL
		}
		node = distributed.WorkerNode{
			ID:      distributed.GenerateNodeID(n),
			Name:    n,
			URL:     *endpointURL,
			Token:   *token,
			Threads: *threads,
			Group:   *group,
			Enabled: true,
		}
	}
	if !*skipTest {
		client := distributed.NewWorkerClient(node, 1.0)
		health, err := client.Health(context.Background())
		if err != nil {
			return fmt.Errorf("接続テストに失敗しました: %w", err)
		}
		fmt.Printf("Connected: %s (%s/%s, %d cores, pahcer=%t, g++=%t, cargo=%t)\n",
			node.Name, health.OS, health.Arch, health.NumCPU, health.HasPahcer, health.HasGXX, health.HasCargo)
	}
	if _, err := distributed.UpdateWorkersConfig("", func(cfg *distributed.WorkersConfig) error { return cfg.AddWorker(node) }); err != nil {
		return err
	}
	fmt.Printf("Added worker %s (%s)\n", node.Name, node.ID)
	return nil
}

func executeWorkersSetup(args []string) error {
	flags := flag.NewFlagSet("workers setup", flag.ContinueOnError)
	name := flags.String("name", "", "worker display name")
	sshPort := flags.Int("ssh-port", 0, "SSH port")
	sshUser := flags.String("ssh-user", "", "SSH username")
	sshKey := flags.String("ssh-key", "", "SSH private key path")
	publicHost := flags.String("public-host", "", "public host/IP reachable over HTTP")
	workerPort := flags.Int("worker-port", distributed.DefaultWorkerPort, "worker HTTP port")
	mode := flags.String("mode", "auto", "auto, docker, or native")
	dockerImage := flags.String("docker-image", "", "optional Docker image to pull")
	containerName := flags.String("container-name", distributed.DefaultContainerName, "Docker container name")
	threads := flags.Int("threads", 0, "worker threads (0=auto)")
	group := flags.String("group", "", "optional group label")
	noBench := flags.Bool("no-benchmark", false, "skip initial benchmark")
	target, err := parseWorkerTarget(flags, args)
	if err != nil {
		return err
	}
	if target == "" {
		return &commandError{Code: 2, Err: errors.New("接続先（例: user@host）を指定してください")}
	}
	runBench := !*noBench
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	res, err := distributed.ProvisionRemoteWorker(ctx, distributed.ProvisionRequest{
		Target:        target,
		Name:          *name,
		SSHPort:       *sshPort,
		SSHUser:       *sshUser,
		SSHKeyPath:    *sshKey,
		PublicHost:    *publicHost,
		WorkerPort:    *workerPort,
		Mode:          *mode,
		DockerImage:   *dockerImage,
		ContainerName: *containerName,
		Threads:       *threads,
		Group:         *group,
		RunBenchmark:  &runBench,
	}, ttyCredentialProvider{}, func(line string) {
		fmt.Println("  " + line)
	})
	if err != nil {
		return err
	}
	node, err := distributed.SaveProvisionedWorker(ctx, "", res)
	if err != nil {
		return err
	}
	fmt.Printf("Setup complete! Registered worker %s (%s) at %s\n", node.Name, node.ID, node.URL)
	return nil
}

func executeWorkersTest(args []string) error {
	if len(args) > 1 {
		return &commandError{Code: 2, Err: errors.New("ワーカーは1つだけ指定してください")}
	}
	cfg, err := distributed.LoadWorkersConfig("")
	if err != nil {
		return err
	}
	targetID := ""
	if len(args) > 0 {
		targetID = args[0]
	}
	var failures []error
	matched := false
	for _, w := range cfg.Workers {
		if targetID != "" && w.ID != targetID && w.Name != targetID {
			continue
		}
		matched = true
		client := distributed.NewWorkerClient(w, 1.0)
		health, err := client.Health(context.Background())
		if err != nil {
			failures = append(failures, fmt.Errorf("%s (%s): %w", w.Name, w.URL, err))
			continue
		}
		fmt.Printf("OK   %s (%s): %s/%s %d cores (pahcer=%t g++=%t cargo=%t)\n",
			w.Name, w.URL, health.OS, health.Arch, health.NumCPU, health.HasPahcer, health.HasGXX, health.HasCargo)
	}
	if targetID != "" && !matched {
		return fmt.Errorf("%w: %s", distributed.ErrWorkerNotFound, targetID)
	}
	return errors.Join(failures...)
}

func executeWorkersBenchmark(args []string) error {
	flags := flag.NewFlagSet("workers benchmark", flag.ContinueOnError)
	localOnly := flags.Bool("local", false, "benchmark local machine only")
	targetID, err := parseWorkerTarget(flags, args)
	if err != nil {
		return err
	}
	cfg, err := distributed.LoadWorkersConfig("")
	if err != nil {
		return err
	}
	var failures []error
	matched := false
	var localScore float64
	measured := make(map[string]distributed.BenchmarkResponse)
	if *localOnly || targetID == "" || targetID == "local" {
		fmt.Println("Running local parallel benchmark...")
		res, err := distributed.RunParallelBenchmark(context.Background(), cfg.Settings.LocalThreads)
		if err != nil {
			return err
		}
		localScore = res.Score
		matched = true
		fmt.Printf("Local: score=%.1f threads=%d (%s, %dms)\n", res.Score, res.Threads, res.Method, res.DurationMS)
	}
	if !*localOnly && targetID != "local" {
		for i := range cfg.Workers {
			w := &cfg.Workers[i]
			if targetID != "" && w.ID != targetID && w.Name != targetID {
				continue
			}
			if !w.Enabled && targetID == "" {
				continue
			}
			matched = true
			fmt.Printf("Running benchmark on %s (%s)...\n", w.Name, w.URL)
			client := distributed.NewWorkerClient(*w, 1.0)
			res, err := client.Benchmark(context.Background(), w.Threads)
			if err != nil {
				failures = append(failures, fmt.Errorf("%s: %w", w.Name, err))
				continue
			}
			measured[w.ID] = res
			fmt.Printf("OK   %s: score=%.1f threads=%d (%s, %dms)\n", w.Name, res.Score, res.Threads, res.Method, res.DurationMS)
		}
	}
	if !matched && targetID != "" {
		return fmt.Errorf("%w: %s", distributed.ErrWorkerNotFound, targetID)
	}
	_, err = distributed.UpdateWorkersConfig("", func(current *distributed.WorkersConfig) error {
		at := time.Now().UTC().Format(time.RFC3339)
		if localScore > 0 && cfg.Settings.LocalThreads == current.Settings.LocalThreads {
			current.Settings.LocalBenchmarkScore, current.Settings.LocalBenchmarkAt = localScore, at
		}
		for i := range current.Workers {
			w := &current.Workers[i]
			if res, ok := measured[w.ID]; ok {
				original, _, _ := cfg.FindNode(w.ID)
				if w.URL == original.URL && w.Threads == original.Threads {
					w.BenchmarkScore, w.BenchmarkThreads, w.BenchmarkAt = res.Score, res.Threads, at
				}
			}
		}
		current.RecalculateSpeedFactors()
		return nil
	})
	return errors.Join(append(failures, err)...)
}

func executeWorkersRemove(args []string) error {
	if len(args) != 1 {
		return &commandError{Code: 2, Err: errors.New("worker-id を指定してください")}
	}
	if _, err := distributed.UpdateWorkersConfig("", func(cfg *distributed.WorkersConfig) error { return cfg.RemoveWorker(args[0]) }); err != nil {
		return err
	}
	fmt.Printf("Removed worker %s from local config.\n", args[0])
	return nil
}

func executeWorkersUninstall(args []string) error {
	flags := flag.NewFlagSet("workers uninstall", flag.ContinueOnError)
	removeData := flags.Bool("remove-data", false, "also remove worker cache volume/directory")
	target, err := parseWorkerTarget(flags, args)
	if err != nil {
		return err
	}
	if target == "" {
		return &commandError{Code: 2, Err: errors.New("worker-id を指定してください")}
	}
	cfg, err := distributed.LoadWorkersConfig("")
	if err != nil {
		return err
	}
	node, _, ok := cfg.FindNode(target)
	if !ok {
		return fmt.Errorf("ワーカーが見つかりません: %s", target)
	}
	if err := distributed.UninstallRemoteWorker(context.Background(), node, distributed.UninstallRequest{RemoveData: *removeData}, ttyCredentialProvider{}, func(line string) {
		fmt.Println("  " + line)
	}); err != nil {
		return err
	}
	if _, err := distributed.UpdateWorkersConfig("", func(cfg *distributed.WorkersConfig) error { return cfg.RemoveDeployment(node) }); err != nil {
		return err
	}
	fmt.Printf("Uninstalled and removed worker %s (%s).\n", node.Name, node.ID)
	return nil
}

type ttyCredentialProvider struct{}

func (ttyCredentialProvider) RequestSSHPassword(ctx context.Context, prompt string) (string, error) {
	return promptSecret(prompt)
}

func (ttyCredentialProvider) RequestSudoPassword(ctx context.Context, prompt string) (string, error) {
	return promptSecret(prompt)
}

func promptSecret(prompt string) (string, error) {
	tty, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: ", prompt)
		reader := bufio.NewReader(os.Stdin)
		line, readErr := reader.ReadString('\n')
		if readErr != nil {
			return "", readErr
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	defer tty.Close()
	fmt.Fprintf(tty, "%s: ", prompt)
	_ = setTTYEcho(tty, false)
	defer func() {
		_ = setTTYEcho(tty, true)
		fmt.Fprintln(tty)
	}()
	reader := bufio.NewReader(tty)
	line, readErr := reader.ReadString('\n')
	if readErr != nil {
		return "", readErr
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func setTTYEcho(tty *os.File, enable bool) error {
	arg := "-echo"
	if enable {
		arg = "echo"
	}
	cmd := exec.Command("stty", arg)
	cmd.Stdin = tty
	return cmd.Run()
}
