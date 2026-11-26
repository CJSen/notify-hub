package config

import (
	"os"
	"path/filepath"
	"strconv"
)

// Config 只承载「需要重启」的启动期配置；其余全部走 DB（FR-16 / NFR-M-03）。
type Config struct {
	Listen     string
	DataDir    string
	MasterKey  string // base64 32 字节，空则用 data/master.key
	TrustProxy bool
}

func Load() Config {
	c := Config{
		Listen:    env("NH_LISTEN", "0.0.0.0:8080"),
		DataDir:   env("NH_DATA_DIR", "./data"),
		MasterKey: os.Getenv("NH_MASTER_KEY"),
	}
	if v, ok := os.LookupEnv("NH_TRUST_PROXY"); ok {
		if b, err := strconv.ParseBool(v); err == nil {
			c.TrustProxy = b
		}
	}
	return c
}

func (c Config) DBPath() string    { return filepath.Join(c.DataDir, "notify.db") }
func (c Config) LogDir() string    { return filepath.Join(c.DataDir, "logs") }
func (c Config) KeyPath() string   { return filepath.Join(c.DataDir, "master.key") }
func (c Config) TokenPath() string { return filepath.Join(c.DataDir, "initial_token.txt") }

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
