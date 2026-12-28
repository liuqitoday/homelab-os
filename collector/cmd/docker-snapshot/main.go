// One socket activation produces one fixed, filtered snapshot. No request is read.
package main

import (
	"context"
	"encoding/json"
	"homelab-os/collector/internal/observe"
	"os"
	"time"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if json.NewEncoder(os.Stdout).Encode(observe.DockerSamples(ctx, "/run/docker.sock")) != nil {
		os.Exit(1)
	}
}
