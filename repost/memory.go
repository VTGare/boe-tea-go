package repost

import (
	"context"
	"slices"
	"sync"
	"time"
)

type memKey struct {
	channelID string
	sourceKey string
}

type Memory struct {
	mu      sync.Mutex
	records map[memKey]Record
	now     func() time.Time
}

func NewMemory() *Memory {
	return &Memory{
		records: make(map[memKey]Record),
		now:     func() time.Time { return time.Now().UTC() },
	}
}

func (m *Memory) Find(_ context.Context, q Lookup) (*Record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	rec, ok := m.findLocked(q, m.now())
	if !ok {
		return nil, ErrNotFound
	}

	return &rec, nil
}

func (m *Memory) Record(_ context.Context, r Record, scope Scope, ttl time.Duration) (*Record, bool, error) {
	if ttl <= 0 {
		return nil, false, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.now()
	if r.PostedAt.IsZero() {
		r.PostedAt = now
	}

	r.ExpiresAt = r.PostedAt.Add(ttl)

	if existing, ok := m.findLocked(Lookup{
		GuildID:   r.GuildID,
		ChannelID: r.ChannelID,
		SourceKey: r.SourceKey,
		Scope:     scope,
		TTL:       ttl,
	}, now); ok {
		return &existing, false, nil
	}

	m.records[memKey{channelID: r.ChannelID, sourceKey: r.SourceKey}] = r

	return nil, true, nil
}

func (m *Memory) DeleteByMessages(_ context.Context, channelID string, messageIDs ...string) error {
	if len(messageIDs) == 0 {
		return nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	for k, rec := range m.records {
		if k.channelID == channelID && slices.Contains(messageIDs, rec.MessageID) {
			delete(m.records, k)
		}
	}

	return nil
}

func (m *Memory) DeleteByChannel(_ context.Context, channelID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k := range m.records {
		if k.channelID == channelID {
			delete(m.records, k)
		}
	}

	return nil
}

func (m *Memory) DeleteByGuild(_ context.Context, guildID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	for k, rec := range m.records {
		if rec.GuildID == guildID {
			delete(m.records, k)
		}
	}

	return nil
}

func (*Memory) Close() error {
	return nil
}

func (m *Memory) findLocked(q Lookup, now time.Time) (Record, bool) {
	if normalizeScope(q.Scope) == ScopeChannel {
		key := memKey{channelID: q.ChannelID, sourceKey: q.SourceKey}
		rec, ok := m.records[key]
		if !ok {
			return Record{}, false
		}

		if !isActive(rec, now, q.TTL) {
			if !rec.ExpiresAt.After(now) {
				delete(m.records, key)
			}

			return Record{}, false
		}

		rec.ExpiresAt = effectiveExpiry(rec, q.TTL)

		return rec, true
	}

	var (
		best  Record
		found bool
	)

	for key, rec := range m.records {
		if rec.GuildID != q.GuildID || rec.SourceKey != q.SourceKey {
			continue
		}

		if !isActive(rec, now, q.TTL) {
			if !rec.ExpiresAt.After(now) {
				delete(m.records, key)
			}

			continue
		}

		if !found || rec.PostedAt.Before(best.PostedAt) {
			best = rec
			found = true
		}
	}

	if !found {
		return Record{}, false
	}

	best.ExpiresAt = effectiveExpiry(best, q.TTL)

	return best, true
}
