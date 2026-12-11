//go:build worker_bundle

package distributed

import "embed"

//go:embed workerbin/ahc-plaza-linux-arm64
var workerBundle embed.FS
