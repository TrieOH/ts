package config

import libconfig "github.com/TrieOH/ts/kit/config"

type Config struct {
	libconfig.Server
	libconfig.CORS

	Postgres libconfig.Postgres `envPrefix:"SHOPD_"`
}
