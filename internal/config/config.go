// Package config 加载网关配置。
//
// 安全约定：配置文件中的 api_key 一律为占位符（sk-change-me）。
// 真实凭据通过环境变量 SEARCH_<PROVIDER>_API_KEY 与 SEARCH_AUTH_KEY 注入，
// 绝不进入版本控制。
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

type ProviderConfig struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Enabled  bool   `json:"enabled"`
	APIKey   string `json:"api_key"`
	BaseURL  string `json:"base_url"`
	Priority int    `json:"priority"`
}

type ServerConfig struct {
	Addr    string `json:"addr"`
	AuthKey string `json:"auth_key"`
}

type Config struct {
	Server    ServerConfig     `json:"server"`
	Strategy  string           `json:"strategy"`
	TimeoutMS int              `json:"timeout_ms"`
	Providers []ProviderConfig `json:"providers"`
}

// Validate 集中校验：策略枚举、实例名唯一、启用实例凭据有效（H1/M8）。
// 返回第一个错误即失败，避免带病启动。
func (c *Config) Validate() error {
	validStrategy := map[string]bool{"single": true, "fallback": true, "all": true}
	if !validStrategy[c.Strategy] {
		return fmt.Errorf("invalid strategy %q (want single/fallback/all)", c.Strategy)
	}
	seen := map[string]bool{}
	enabled := 0
	for _, p := range c.Providers {
		if !p.Enabled {
			continue
		}
		enabled++
		// M8：用与环境变量生成一致的大写名判重，避免 search/SEARCH 碰撞串用凭据。
		norm := strings.ToUpper(p.Name)
		if p.Name == "" || seen[norm] {
			return fmt.Errorf("duplicate or empty provider name %q", p.Name)
		}
		seen[norm] = true
		if p.Type == "" {
			return fmt.Errorf("provider %s: empty type", p.Name)
		}
		// N2：Jina 支持匿名调用，允许空 key；其余 provider 必须有有效凭据。
		key := strings.TrimSpace(p.APIKey)
		if p.Type == "jina" && key == "" {
			continue // 匿名模式放行
		}
		// H1：占位符与公开示例 key 不得进入启用状态。
		if key == "" || strings.HasPrefix(key, "sk-change-me") || key == "sk-search" {
			return fmt.Errorf("provider %s: api_key is empty/placeholder/example; set SEARCH_%s_API_KEY", p.Name, norm)
		}
	}
	if enabled == 0 {
		return fmt.Errorf("no enabled provider")
	}
	return nil
}

func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	if c.Server.Addr == "" {
		c.Server.Addr = ":8080"
	}
	if c.Strategy == "" {
		c.Strategy = "fallback"
	}
	if c.TimeoutMS <= 0 {
		c.TimeoutMS = 8000
	}

	// 环境变量覆盖：北向鉴权 key
	if v := os.Getenv("SEARCH_AUTH_KEY"); v != "" {
		c.Server.AuthKey = v
	}
	// 环境变量覆盖：每个 provider 的 key。用 LookupEnv 使显式空值也能覆盖
	// （Jina 匿名模式需在 .env 里把 key 置空，即使 config 里是占位符）。
	for i := range c.Providers {
		env := "SEARCH_" + strings.ToUpper(c.Providers[i].Name) + "_API_KEY"
		if v, ok := os.LookupEnv(env); ok {
			c.Providers[i].APIKey = v
		}
	}
	return &c, nil
}
