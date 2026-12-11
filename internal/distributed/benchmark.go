package distributed

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AHC ソルバー（焼きなまし・探索・配列アクセス・乱数・数値演算）を模擬した軽量 C++ ベンチマーク。
// 指定スレッド数で同時に実行し、並列負荷（ターボ低下・キャッシュ競合）込みの実効シングルスレッド速度を測ります。
const cppBenchmarkSource = `#include <chrono>
#include <cmath>
#include <cstdint>
#include <iostream>
#include <vector>

int main() {
    constexpr int N = 4096;
    std::vector<int32_t> arr(N);
    uint64_t rng = 88172645463325252ULL;
    auto next_u64 = [&]() -> uint64_t {
        rng ^= rng << 7;
        rng ^= rng >> 9;
        return rng;
    };
    for (int i = 0; i < N; ++i) arr[i] = static_cast<int32_t>(next_u64() & 0xFFFF);

    auto start = std::chrono::steady_clock::now();
    constexpr int64_t target_ms = 600;
    int64_t iters = 0;
    double acc = 0.0;
    uint64_t sink = 0;
    while (true) {
        for (int batch = 0; batch < 10000; ++batch) {
            int i = static_cast<int>(next_u64() & (N - 1));
            int j = static_cast<int>(next_u64() & (N - 1));
            int32_t diff = arr[i] - arr[j];
            if (diff > 0 || (static_cast<double>(next_u64() & 0xFFFFFF) / 16777216.0) < std::exp(static_cast<double>(diff) * 1e-4)) {
                int32_t tmp = arr[i];
                arr[i] = arr[j];
                arr[j] = tmp;
            }
            sink += static_cast<uint64_t>(arr[i]);
            acc += static_cast<double>(diff) * 1e-6;
        }
        iters += 10000;
        auto elapsed = std::chrono::duration_cast<std::chrono::milliseconds>(std::chrono::steady_clock::now() - start).count();
        if (elapsed >= target_ms) {
            double sec = std::chrono::duration<double>(std::chrono::steady_clock::now() - start).count();
            if (sink == 1 && acc == 1.0) std::cerr << sink;
            std::cout << (static_cast<double>(iters) / sec) << "\n";
            return 0;
        }
    }
}
`

// RunParallelBenchmark は指定並列数（0 の場合は CPU 数）で同時にベンチマークを実行し、
// 1スレッドあたりの平均実効スループット（score）を返します。
func RunParallelBenchmark(ctx context.Context, threads int) (BenchmarkResponse, error) {
	if err := ctx.Err(); err != nil {
		return BenchmarkResponse{}, err
	}
	if threads <= 0 {
		threads = runtime.NumCPU()
		if threads < 1 {
			threads = 1
		}
	}
	started := time.Now()
	if _, err := exec.LookPath("g++"); err == nil {
		score, err := runCPPParallelBenchmark(ctx, threads)
		if ctx.Err() != nil {
			return BenchmarkResponse{}, ctx.Err()
		}
		if err == nil && score > 0 && !math.IsNaN(score) && !math.IsInf(score, 0) {
			return BenchmarkResponse{
				Score:      math.Round(score*100) / 100,
				Threads:    threads,
				Method:     "cpp-parallel",
				DurationMS: time.Since(started).Milliseconds(),
			}, nil
		}
	}
	score := runGoParallelBenchmark(ctx, threads)
	if err := ctx.Err(); err != nil {
		return BenchmarkResponse{}, err
	}
	return BenchmarkResponse{
		Score:      math.Round(score*100) / 100,
		Threads:    threads,
		Method:     "go-parallel",
		DurationMS: time.Since(started).Milliseconds(),
	}, nil
}

func runCPPParallelBenchmark(ctx context.Context, threads int) (float64, error) {
	tmpDir, err := os.MkdirTemp("", "ahc-plaza-bench-*")
	if err != nil {
		return 0, err
	}
	defer os.RemoveAll(tmpDir)
	srcPath := filepath.Join(tmpDir, "bench.cpp")
	binPath := filepath.Join(tmpDir, "bench")
	if err := os.WriteFile(srcPath, []byte(cppBenchmarkSource), 0o644); err != nil {
		return 0, err
	}
	buildCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(buildCtx, "g++", "-std=c++20", "-O2", srcPath, "-o", binPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return 0, fmt.Errorf("benchmark compile failed: %w (%s)", err, strings.TrimSpace(string(out)))
	}

	var wg sync.WaitGroup
	scores := make([]float64, threads)
	errs := make([]error, threads)
	barrier := make(chan struct{})
	for i := 0; i < threads; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-barrier
			runCtx, runCancel := context.WithTimeout(ctx, 15*time.Second)
			defer runCancel()
			out, err := exec.CommandContext(runCtx, binPath).Output()
			if err != nil {
				errs[idx] = err
				return
			}
			val, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
			if err != nil {
				errs[idx] = err
				return
			}
			scores[idx] = val
		}(i)
	}
	close(barrier)
	wg.Wait()

	sum := 0.0
	valid := 0
	for i := range scores {
		if errs[i] == nil && scores[i] > 0 {
			sum += scores[i]
			valid++
		}
	}
	if valid == 0 {
		return 0, fmt.Errorf("all benchmark workers failed: %v", errs[0])
	}
	return sum / float64(valid), nil
}

func runGoParallelBenchmark(ctx context.Context, threads int) float64 {
	var wg sync.WaitGroup
	scores := make([]float64, threads)
	barrier := make(chan struct{})
	for i := 0; i < threads; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-barrier
			const n = 4096
			arr := make([]int32, n)
			rng := uint64(88172645463325252 + idx)
			next := func() uint64 {
				rng ^= rng << 7
				rng ^= rng >> 9
				return rng
			}
			for k := 0; k < n; k++ {
				arr[k] = int32(next() & 0xFFFF)
			}
			start := time.Now()
			var iters int64
			for {
				if ctx.Err() != nil {
					break
				}
				for b := 0; b < 5000; b++ {
					a := int(next() & (n - 1))
					c := int(next() & (n - 1))
					diff := arr[a] - arr[c]
					if diff > 0 || float64(next()&0xFFFFFF)/16777216.0 < math.Exp(float64(diff)*1e-4) {
						arr[a], arr[c] = arr[c], arr[a]
					}
				}
				iters += 5000
				if time.Since(start) >= 350*time.Millisecond {
					break
				}
			}
			sec := time.Since(start).Seconds()
			if sec > 0 {
				scores[idx] = float64(iters) / sec
			}
		}(i)
	}
	close(barrier)
	wg.Wait()
	sum := 0.0
	for _, s := range scores {
		sum += s
	}
	return sum / float64(threads)
}
