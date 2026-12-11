package main

import (
	"flag"
	"strconv"
	"strings"
)

type distributionFlags struct {
	distributed               bool
	workers                   []string
	schedule                  string
	includeLocal, timeScaling *bool
}

// registerDistributionFlags は run と tune start の分散オプションを同じ形式で読む。
func registerDistributionFlags(f *flag.FlagSet) *distributionFlags {
	opts := &distributionFlags{}
	f.BoolVar(&opts.distributed, "distributed", false, "distribute test cases across configured workers")
	f.StringVar(&opts.schedule, "schedule-mode", "", "deterministic or dynamic")
	f.Func("workers", "comma-separated worker IDs to use", func(value string) error {
		opts.workers = nil
		for _, id := range strings.Split(value, ",") {
			if id = strings.TrimSpace(id); id != "" {
				opts.workers = append(opts.workers, id)
			}
		}
		return nil
	})
	f.BoolFunc("no-local", "exclude local machine during distributed run", func(value string) error {
		noLocal, err := strconv.ParseBool(value)
		includeLocal := !noLocal
		opts.includeLocal = &includeLocal
		return err
	})
	f.BoolFunc("time-scaling", "enable speed-factor based time scaling", func(value string) error {
		enabled, err := strconv.ParseBool(value)
		opts.timeScaling = &enabled
		return err
	})
	return opts
}
