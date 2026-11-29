//go:build js

package core

import (
	"context"
	"log/slog"
)

type LocalWorkerConfig struct {
	APIURL      string
	Token       string
	WorkerDir   string
	WorkerName  string
	Concurrency int
}

func RunLocalWorker(_ context.Context, _ LocalWorkerConfig, _ *slog.Logger) {}
