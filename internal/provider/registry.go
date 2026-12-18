package provider

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"search-aggregator/internal/config"
)

// Factory 按配置构造一个 Provider。
type Factory func(cfg config.ProviderConfig, timeout time.Duration) (Provider, error)

var (
	factoriesMu sync.RWMutex
	factories   = map[string]Factory{}
)

// Register 注册一个 provider 类型。新增适配器时在 init() 里调用即可。
func Register(typeName string, f Factory) {
	factoriesMu.Lock()
	defer factoriesMu.Unlock()
	factories[typeName] = f
}

// Entry 把配置与实例绑在一起，priority 决定路由顺序。
type Entry struct {
	Provider Provider
	Priority int
	Enabled  bool
	Type     string
}

// Build 按配置构造全部 provider，并按 priority 升序排序。
func Build(cfgs []config.ProviderConfig, timeout time.Duration) ([]*Entry, error) {
	factoriesMu.RLock()
	defer factoriesMu.RUnlock()
	entries := make([]*Entry, 0, len(cfgs))
	for _, cfg := range cfgs {
		f, ok := factories[cfg.Type]
		if !ok {
			return nil, fmt.Errorf("unknown provider type %q (name=%s)", cfg.Type, cfg.Name)
		}
		p, err := f(cfg, timeout)
		if err != nil {
			return nil, fmt.Errorf("build provider %s: %w", cfg.Name, err)
		}
		entries = append(entries, &Entry{
			Provider: p,
			Priority: cfg.Priority,
			Enabled:  cfg.Enabled,
			Type:     cfg.Type,
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].Priority < entries[j].Priority
	})
	return entries, nil
}
