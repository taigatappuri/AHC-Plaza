package pahcer

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

type BuildStep struct {
	Program    string   `toml:"program"`
	Args       []string `toml:"args"`
	CurrentDir string   `toml:"current_dir"`
	Stdin      string   `toml:"stdin"`
}

// InspectBuildTools は設定中のコマンドを検証し、実行先で解決したパスとハッシュを返す。
func InspectBuildTools(setting, projectRoot, pahcerBinary string, inspectExecutables bool) ([]BuildStep, map[string]string, error) {
	var raw struct {
		Test struct {
			Compile []BuildStep `toml:"compile_steps"`
			Test    []BuildStep `toml:"test_steps"`
		} `toml:"test"`
		Compile   []BuildStep `toml:"compile_steps"`
		TestSteps []BuildStep `toml:"test_steps"`
	}
	if _, err := toml.DecodeFile(setting, &raw); err != nil {
		return nil, nil, err
	}
	compile := raw.Test.Compile
	if len(compile) == 0 {
		compile = raw.Compile
	}
	tests := raw.Test.Test
	if len(tests) == 0 {
		tests = raw.TestSteps
	}
	if len(compile) == 0 {
		return nil, nil, fmt.Errorf("compile_stepsがありません")
	}
	if len(tests) == 0 {
		return nil, nil, fmt.Errorf("test_stepsがありません")
	}
	hasStdin := false
	for _, step := range tests {
		if strings.TrimSpace(step.Stdin) != "" {
			hasStdin = true
		}
	}
	if !hasStdin {
		return nil, nil, fmt.Errorf("test_stepsにstdinを受け取るstepがありません")
	}
	all := []struct {
		kind  string
		steps []BuildStep
	}{{"compile_steps", compile}, {"test_steps", tests}}
	tools := map[string]string{}
	for _, group := range all {
		for i, step := range group.steps {
			if strings.TrimSpace(step.Program) == "" {
				return nil, nil, fmt.Errorf("%s[%d].programが空です", group.kind, i)
			}
			cwd, err := WorkspaceRelativeDir(step.CurrentDir)
			if err != nil {
				return nil, nil, fmt.Errorf("%s[%d].current_dir: %w", group.kind, i, err)
			}
			if !inspectExecutables {
				// リモート専用の実行ではコマンドをワーカー上で解決する。
				if !filepath.IsAbs(step.Program) && !filepath.IsLocal(filepath.Join(cwd, filepath.FromSlash(step.Program))) {
					return nil, nil, fmt.Errorf("%s[%d].program %q: workspace外を参照しています", group.kind, i, step.Program)
				}
				continue
			}
			resolved, exists, err := resolveProgram(projectRoot, cwd, step.Program)
			if err != nil {
				return nil, nil, fmt.Errorf("%s[%d].program %q: %w", group.kind, i, step.Program, err)
			}
			if exists {
				entry, err := buildToolIdentity(resolved)
				if err != nil {
					return nil, nil, err
				}
				tools[fmt.Sprintf("%s[%d]:%s", group.kind, i, step.Program)] = entry
			} else if !strings.ContainsAny(step.Program, "/\\") || group.kind == "compile_steps" && i == 0 {
				return nil, nil, fmt.Errorf("%s[%d].program %qを解決できません", group.kind, i, step.Program)
			}
		}
	}
	// pahcer本体も再開時に同一性を確認します。
	if inspectExecutables {
		path, err := exec.LookPath(pahcerBinary)
		if err != nil {
			return nil, nil, err
		}
		entry, err := buildToolIdentity(path)
		if err != nil {
			return nil, nil, err
		}
		tools["runner:pahcer"] = entry
	}
	return compile, tools, nil
}

func buildToolIdentity(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s\n%x", path, h.Sum(nil)), nil
}

// WorkspaceRelativeDir は設定中の作業ディレクトリをworkspace相対のパスに揃える。
func WorkspaceRelativeDir(value string) (string, error) {
	if value == "" {
		return ".", nil
	}
	v := filepath.Clean(filepath.FromSlash(value))
	if filepath.IsAbs(v) || !filepath.IsLocal(v) {
		return "", fmt.Errorf("workspace内の相対pathを指定してください")
	}
	return v, nil
}

func resolveProgram(root, cwd, program string) (string, bool, error) {
	if filepath.IsAbs(program) {
		info, err := os.Stat(program)
		if err != nil {
			return "", false, err
		}
		if !info.Mode().IsRegular() {
			return "", false, fmt.Errorf("通常ファイルではありません")
		}
		if info.Mode().Perm()&0111 == 0 {
			return "", false, fmt.Errorf("実行可能ファイルではありません")
		}
		return filepath.Clean(program), true, nil
	}
	if !strings.ContainsAny(program, "/\\") {
		path, err := exec.LookPath(program)
		if err != nil {
			return "", false, nil
		}
		info, err := os.Stat(path)
		if err != nil {
			return "", false, err
		}
		if !info.Mode().IsRegular() {
			return "", false, fmt.Errorf("通常ファイルではありません")
		}
		if info.Mode().Perm()&0111 == 0 {
			return "", false, fmt.Errorf("実行可能ファイルではありません")
		}
		abs, _ := filepath.Abs(path)
		return abs, true, nil
	}
	rel := filepath.Clean(filepath.Join(cwd, filepath.FromSlash(program)))
	if !filepath.IsLocal(rel) {
		return "", false, fmt.Errorf("workspace外を参照しています")
	}
	path := filepath.Join(root, rel)
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return path, false, nil
	}
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, fmt.Errorf("通常ファイルではありません")
	}
	if info.Mode().Perm()&0111 == 0 {
		return "", false, fmt.Errorf("実行可能ファイルではありません")
	}
	return path, true, nil
}
