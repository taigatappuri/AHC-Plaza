//go:build worker_bundle

package distributed

import "embed"

//go:embed workerbin/ahc-plaza-linux-amd64
var workerBundle embed.FS
