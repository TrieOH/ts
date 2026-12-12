package main

import (
	spec "Shopd"
	"Shopd/internal/app"
	"Shopd/internal/config"
	"Shopd/internal/problems"

	"github.com/TrieOH/ts/kit/backend"
	"github.com/TrieOH/ts/kit/backend/postgres"
	libconfig "github.com/TrieOH/ts/kit/config"
	"github.com/TrieOH/ts/kit/errx"
)

func main() {
	cfg := libconfig.Load[config.Config]()
	errx.Exit(backend.Run(backend.App{
		Name:   cfg.AppName,
		Spec:   spec.OpenAPISpec,
		Server: cfg.Server,
		CORS:   cfg.CORS,
		Modules: []backend.Module{
			postgres.Module(cfg.Postgres, problems.Constraints()),
		},
		Build:    app.Build,
		Errors:   problems.Mapper(nil),
		Problems: problems.Docs,
	}), "shopd exited with error")
}
