package main

import (
	"flag"
	"slices"
	"strings"
	"testing"
)

func TestDistributionFlagsPreserveRegistryDefaults(t *testing.T) {
	flags := flag.NewFlagSet("tune", flag.ContinueOnError)
	targets := registerDistributionFlags(flags)
	if err := flags.Parse([]string{"--distributed"}); err != nil {
		t.Fatal(err)
	}
	if !targets.distributed || targets.includeLocal != nil || targets.timeScaling != nil || len(targets.workers) != 0 || targets.schedule != "" {
		t.Fatalf("省略した条件が指定済みとして扱われました: %+v", targets)
	}
	if err := flags.Parse([]string{"--workers", "worker-a, worker-b", "--no-local", "--time-scaling=false", "--schedule-mode", "dynamic"}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(targets.workers, []string{"worker-a", "worker-b"}) || *targets.includeLocal || *targets.timeScaling || targets.schedule != "dynamic" {
		t.Fatalf("指定した分散条件が一致しません: %+v", targets)
	}
}

func TestTuneRequiresDistributedFlagForRemoteTargets(t *testing.T) {
	for _, options := range [][]string{{"--workers", "alpha"}, {"--no-local"}} {
		err := executeTune(append([]string{"start"}, options...))
		if err == nil || !strings.Contains(err.Error(), "--distributed") {
			t.Fatalf("リモート指定 %v に必要なフラグを案内しませんでした: %v", options, err)
		}
	}
}
