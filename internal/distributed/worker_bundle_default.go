//go:build !worker_bundle || !linux || (!amd64 && !arm64)

package distributed

import "embed"

var workerBundle embed.FS
