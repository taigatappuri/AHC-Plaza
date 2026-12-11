package pahcer

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/BurntSushi/toml"
	"github.com/taigatappuri/AHC-Plaza/internal/domain"
)

type Workspace struct {
	Dir         string
	SettingFile string
}

type WorkspaceOptions struct {
	Threads                 int
	CaseTimeoutMilliseconds int
	CaseRunner              string
	ProjectDir              string
	SourceTarget            string
	StartSeed               int
	EndSeed                 int
	OutDir                  string
	Env                     []string
}

func PrepareWorkspace(runDir, sourceSnapshot, toolsDir, settingFile string, inputCases []domain.InputCase, options WorkspaceOptions) (Workspace, error) {
	if len(inputCases) == 0 {
		return Workspace{}, fmt.Errorf("no input cases found")
	}
	workspaceDir := filepath.Join(runDir, "workspace")
	if err := os.MkdirAll(workspaceDir, 0o755); err != nil {
		return Workspace{}, fmt.Errorf("could not create pahcer workspace: %w", err)
	}

	if options.ProjectDir != "" {
		if err := copyTree(options.ProjectDir, workspaceDir); err != nil {
			return Workspace{}, fmt.Errorf("could not copy fixed project: %w", err)
		}
	}
	target := options.SourceTarget
	if target == "" {
		target = "main.cpp"
	}
	if filepath.IsAbs(target) || !filepath.IsLocal(target) {
		return Workspace{}, fmt.Errorf("source target must be inside workspace: %q", target)
	}
	if info, err := os.Stat(toolsDir); err == nil && info.IsDir() {
		if err := copyTree(toolsDir, filepath.Join(workspaceDir, "tools")); err != nil {
			return Workspace{}, fmt.Errorf("could not copy tools to workspace: %w", err)
		}
	}
	if err := copyFile(sourceSnapshot, filepath.Join(workspaceDir, filepath.FromSlash(target)), 0o644); err != nil {
		return Workspace{}, fmt.Errorf("could not copy solver to workspace: %w", err)
	}

	inputDir := filepath.Join(workspaceDir, "tools", "in")
	for _, directory := range []string{"out", "err"} {
		if err := os.MkdirAll(filepath.Join(workspaceDir, "tools", directory), 0o755); err != nil {
			return Workspace{}, fmt.Errorf("could not create tools/%s: %w", directory, err)
		}
	}
	if _, err := StageInputCases(inputDir, inputCases); err != nil {
		return Workspace{}, err
	}

	startSeed := options.StartSeed
	endSeed := options.EndSeed
	if endSeed <= 0 {
		endSeed = len(inputCases)
	}
	outDir := options.OutDir
	if outDir == "" {
		outDir = "pahcer"
	}
	settingDestination := filepath.Join(workspaceDir, filepath.Base(settingFile))
	if err := RewriteSettingFile(settingFile, settingDestination, startSeed, endSeed, outDir, options); err != nil {
		return Workspace{}, err
	}
	return Workspace{Dir: workspaceDir, SettingFile: filepath.Base(settingDestination)}, nil
}

// StageInputCases は今回の入力を seed 順に固定し、列挙後に書き換わった入力を検出する。
func StageInputCases(dir string, cases []domain.InputCase) ([]domain.InputCase, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	staged := append([]domain.InputCase(nil), cases...)
	for i, c := range cases {
		dst := filepath.Join(dir, fmt.Sprintf("%04d.txt", i))
		hash := sha256.New()
		if err := copyFileAndHash(c.Path, dst, 0o644, hash); err != nil {
			return nil, fmt.Errorf("入力ケース %s を配置できません: %w", c.ID, err)
		}
		if c.SHA256 != "" && fmt.Sprintf("%x", hash.Sum(nil)) != c.SHA256 {
			return nil, fmt.Errorf("準備中に入力ケース %s が変更されました", c.ID)
		}
		staged[i].Path = dst
	}
	return staged, nil
}

func copyTree(source, destination string) error {
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(destination, 0755)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink is not allowed: %s", rel)
		}
		dst := filepath.Join(destination, rel)
		if entry.IsDir() {
			return os.MkdirAll(dst, info.Mode().Perm())
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("only regular files are allowed: %s", rel)
		}
		return copyFile(path, dst, info.Mode().Perm())
	})
}

func RewriteSettingFile(source, destination string, startSeed, endSeed int, outDir string, options WorkspaceOptions) error {
	if options.CaseTimeoutMilliseconds < 1 {
		return errors.New("case timeout must be at least 1 millisecond")
	}
	if options.CaseRunner == "" {
		return errors.New("case runner is required")
	}
	if startSeed < 0 || endSeed <= startSeed {
		return fmt.Errorf("invalid seed range [%d, %d)", startSeed, endSeed)
	}
	if outDir == "" {
		outDir = "pahcer"
	}
	var raw map[string]interface{}
	if _, err := toml.DecodeFile(source, &raw); err != nil {
		return fmt.Errorf("could not read pahcer settings: %w", err)
	}

	test, ok := raw["test"].(map[string]interface{})
	if !ok {
		return fmt.Errorf("pahcer settings do not contain [test]")
	}
	test["start_seed"] = startSeed
	test["end_seed"] = endSeed
	test["threads"] = options.Threads
	test["out_dir"] = outDir

	steps, ok := asSlice(test["test_steps"])
	if !ok {
		steps, ok = asSlice(raw["test_steps"])
	}
	if !ok || len(steps) == 0 {
		return fmt.Errorf("pahcer settings do not contain [[test_steps]]")
	}
	stdinCount := 0
	for _, value := range steps {
		step, ok := value.(map[string]interface{})
		if !ok {
			return fmt.Errorf("pahcer test_steps are invalid")
		}
		if _, exists := step["stdin"]; exists {
			step["stdin"] = "./tools/in/{SEED04}.txt"
			program, ok := step["program"].(string)
			if !ok || program == "" {
				return errors.New("test_steps program is invalid")
			}
			arguments, err := commandArguments(step["args"])
			if err != nil {
				return err
			}
			step["program"] = options.CaseRunner
			wrappedArgs := []string{"case-exec", "--timeout-ms", strconv.Itoa(options.CaseTimeoutMilliseconds)}
			for _, env := range options.Env {
				wrappedArgs = append(wrappedArgs, "--env", env)
			}
			wrappedArgs = append(wrappedArgs, "--", program)
			step["args"] = append(wrappedArgs, arguments...)
			stdinCount++
		}
	}
	if stdinCount == 0 {
		return fmt.Errorf("test_steps.stdin for receiving input is missing")
	}
	if _, exists := test["test_steps"]; exists {
		test["test_steps"] = steps
	} else {
		raw["test_steps"] = steps
	}

	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return fmt.Errorf("could not create Run pahcer settings: %w", err)
	}
	defer file.Close()
	if err := toml.NewEncoder(file).Encode(raw); err != nil {
		return fmt.Errorf("could not write Run pahcer settings: %w", err)
	}
	return nil
}

func commandArguments(value interface{}) ([]string, error) {
	if value == nil {
		return nil, nil
	}
	switch arguments := value.(type) {
	case []string:
		return append([]string(nil), arguments...), nil
	case []interface{}:
		result := make([]string, len(arguments))
		for index, argument := range arguments {
			text, ok := argument.(string)
			if !ok {
				return nil, errors.New("test_steps args are invalid")
			}
			result[index] = text
		}
		return result, nil
	default:
		return nil, errors.New("test_steps args are invalid")
	}
}

func asSlice(value interface{}) ([]interface{}, bool) {
	switch values := value.(type) {
	case []interface{}:
		return values, true
	case []map[string]interface{}:
		result := make([]interface{}, len(values))
		for index := range values {
			result[index] = values[index]
		}
		return result, true
	default:
		return nil, false
	}
}

func copyFile(source, destination string, mode os.FileMode) error {
	return copyFileAndHash(source, destination, mode, nil)
}

func copyFileAndHash(source, destination string, mode os.FileMode, hash io.Writer) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	if filepath.Clean(source) == filepath.Clean(destination) {
		if hash != nil {
			_, err = io.Copy(hash, input)
		}
		return err
	}
	output, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	var dst io.Writer = output
	if hash != nil {
		dst = io.MultiWriter(output, hash)
	}
	if _, err := io.Copy(dst, input); err != nil {
		output.Close()
		return err
	}
	return output.Close()
}
