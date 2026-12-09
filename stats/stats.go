package stats

import (
	"sort"
	"sync"
	"sync/atomic"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/gumi/v2"
)

type Stats struct {
	commands map[string]*atomic.Int64
	artworks map[string]*atomic.Int64

	mut sync.RWMutex
}

type Item struct {
	Name  string
	Count int64
}

func providerName(provider artworks.Provider) string {
	if provider == nil {
		return "unknown"
	}

	info := provider.Info()
	if info.Label != "" {
		return info.Label
	}

	if info.Key != "" {
		return info.Key
	}

	return "unknown"
}

func New(r *gumi.Router, providers []artworks.Provider) *Stats {
	s := &Stats{
		commands: make(map[string]*atomic.Int64),
		artworks: make(map[string]*atomic.Int64),
	}

	if r != nil {
		for _, cmd := range r.Commands() {
			cmd.Walk(func(c *gumi.Command) {
				if c.IsGroup() {
					return
				}

				s.commands[c.QualifiedName()] = &atomic.Int64{}
			})
		}
	}

	for _, provider := range providers {
		s.artworks[providerName(provider)] = &atomic.Int64{}
	}

	return s
}

func (s *Stats) increment(m map[string]*atomic.Int64, key string) {
	s.mut.RLock()
	count, ok := m[key]
	s.mut.RUnlock()

	if ok {
		count.Add(1)
		return
	}

	s.mut.Lock()
	count, ok = m[key]
	if !ok {
		count = &atomic.Int64{}
		m[key] = count
	}
	s.mut.Unlock()

	count.Add(1)
}

func (s *Stats) IncrementCommand(cmd string) {
	s.increment(s.commands, cmd)
}

func (s *Stats) IncrementArtwork(provider artworks.Provider) {
	s.increment(s.artworks, providerName(provider))
}

func (s *Stats) CommandStats() ([]Item, int64) {
	s.mut.RLock()
	defer s.mut.RUnlock()

	return stats(s.commands)
}

func (s *Stats) ArtworkStats() ([]Item, int64) {
	s.mut.RLock()
	defer s.mut.RUnlock()

	return stats(s.artworks)
}

func stats(m map[string]*atomic.Int64) ([]Item, int64) {
	var (
		items = make([]Item, 0, len(m))
		total int64
	)

	for name, count := range m {
		c := count.Load()
		items = append(items, Item{
			Name:  name,
			Count: c,
		})

		total += c
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Count != items[j].Count {
			return items[i].Count > items[j].Count
		}

		return items[i].Name < items[j].Name
	})

	return items, total
}
