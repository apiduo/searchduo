package config

import (
	"strings"
	"testing"
)

func baseValid() *Config {
	return &Config{
		Strategy: "fallback",
		Providers: []ProviderConfig{
			{Name: "bocha", Type: "bocha", Enabled: true, APIKey: "sk-real-key"},
		},
	}
}

func TestValidateOK(t *testing.T) {
	if err := baseValid().Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestValidateRejectsPlaceholderKey(t *testing.T) {
	c := baseValid()
	c.Providers[0].APIKey = "sk-change-me"
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "placeholder") {
		t.Fatalf("placeholder key must be rejected, got %v", err)
	}
}

func TestValidateRejectsBadStrategy(t *testing.T) {
	c := baseValid()
	c.Strategy = "singel" // 拼写错误
	if err := c.Validate(); err == nil {
		t.Fatal("typo strategy must be rejected")
	}
}

func TestValidateRejectsDuplicateName(t *testing.T) {
	c := baseValid()
	c.Providers = append(c.Providers, ProviderConfig{Name: "bocha", Type: "exa", Enabled: true, APIKey: "sk-x"})
	if err := c.Validate(); err == nil {
		t.Fatal("duplicate provider name must be rejected")
	}
}

func TestValidateRejectsNoProvider(t *testing.T) {
	c := baseValid()
	c.Providers[0].Enabled = false
	if err := c.Validate(); err == nil {
		t.Fatal("no enabled provider must be rejected")
	}
}

func TestValidateRejectsExampleKey(t *testing.T) {
	c := baseValid()
	c.Providers[0].APIKey = "sk-search" // 公开示例值
	if err := c.Validate(); err == nil {
		t.Fatal("example key must be rejected")
	}
}

func TestValidateAllowsJinaAnonymous(t *testing.T) {
	c := &Config{
		Strategy: "fallback",
		Providers: []ProviderConfig{
			{Name: "jina", Type: "jina", Enabled: true, APIKey: ""},
		},
	}
	if err := c.Validate(); err != nil {
		t.Fatalf("jina anonymous should be allowed: %v", err)
	}
}

func TestValidateNameCaseCollision(t *testing.T) {
	c := baseValid()
	c.Providers = append(c.Providers, ProviderConfig{Name: "BOCHA", Type: "exa", Enabled: true, APIKey: "sk-x"})
	if err := c.Validate(); err == nil {
		t.Fatal("names differing only by case must collide (env var namespace)")
	}
}
