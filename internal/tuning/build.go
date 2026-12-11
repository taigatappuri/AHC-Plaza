package tuning

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/taigatappuri/AHC-Plaza/internal/pahcer"
)

type buildStep = pahcer.BuildStep

type BuildInspection struct {
	SourceTarget string            `json:"source_target"`
	Tools        map[string]string `json:"tools"`
}

func inspectBuild(ctx context.Context, setting, projectRoot, selectedSolver, explicitTarget string, localTools bool) (BuildInspection, error) {
	compile, tools, err := pahcer.InspectBuildTools(setting, projectRoot, "pahcer", localTools)
	if err != nil {
		return BuildInspection{}, err
	}
	target, err := inferSourceTarget(projectRoot, selectedSolver, explicitTarget, compile)
	if err != nil {
		return BuildInspection{}, err
	}
	return BuildInspection{SourceTarget: target, Tools: tools}, nil
}

func inferSourceTarget(root, selected, explicit string, steps []buildStep) (string, error) {
	validate := func(value string) (string, error) {
		v := filepath.Clean(filepath.FromSlash(value))
		if filepath.IsAbs(v) || !filepath.IsLocal(v) {
			return "", fmt.Errorf("tuning.source_targetはworkspace内の相対pathにしてください")
		}
		info, err := os.Lstat(filepath.Join(root, v))
		if err != nil {
			if !os.IsNotExist(err) {
				return "", fmt.Errorf("source target %q: %w", value, err)
			}
			for parent := filepath.Dir(v); parent != "."; parent = filepath.Dir(parent) {
				parentInfo, parentErr := os.Lstat(filepath.Join(root, parent))
				if os.IsNotExist(parentErr) {
					continue
				}
				if parentErr != nil {
					return "", fmt.Errorf("source target %q: %w", value, parentErr)
				}
				if parentInfo.Mode()&os.ModeSymlink != 0 || !parentInfo.IsDir() {
					return "", fmt.Errorf("source target %qの親pathがディレクトリではありません", value)
				}
			}
			return filepath.ToSlash(v), nil
		}
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("source target %qは通常ファイルにしてください", value)
		}
		return filepath.ToSlash(v), nil
	}
	if explicit != "" {
		return validate(explicit)
	}
	selectedClean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(selected)))
	candidates := map[string]bool{}
	for _, step := range steps {
		cwd, _ := pahcer.WorkspaceRelativeDir(step.CurrentDir)
		for _, arg := range step.Args {
			if strings.EqualFold(filepath.Ext(arg), ".cpp") {
				v := filepath.ToSlash(filepath.Clean(filepath.Join(cwd, filepath.FromSlash(arg))))
				if filepath.IsLocal(v) {
					candidates[v] = true
				}
			}
		}
	}
	if candidates[selectedClean] {
		return validate(selectedClean)
	}
	basenameMatches := []string{}
	for candidate := range candidates {
		if filepath.Base(candidate) == filepath.Base(selectedClean) {
			basenameMatches = append(basenameMatches, candidate)
		}
	}
	if len(basenameMatches) == 1 {
		return validate(basenameMatches[0])
	}
	if len(candidates) == 1 {
		for candidate := range candidates {
			return validate(candidate)
		}
	}
	if len(candidates) > 1 {
		return "", fmt.Errorf("compile_stepsにC++ソースが複数あります。tuning.source_targetを指定してください")
	}
	if selectedClean != "" {
		if v, err := validate(selectedClean); err == nil && filepath.Base(v) == "main.cpp" {
			return v, nil
		}
	}
	if _, err := os.Stat(filepath.Join(root, "main.cpp")); err == nil {
		return validate("main.cpp")
	}
	return "", fmt.Errorf("調整対象ソースを推定できません。tuning.source_targetを指定してください")
}
