package repost

import (
	"context"
	"errors"
	"time"
)

var ErrNotFound = errors.New("repost not found")

type Scope string

const (
	ScopeChannel Scope = "channel"
	ScopeServer  Scope = "server"
)

type Record struct {
	GuildID   string
	ChannelID string
	SourceKey string
	URL       string
	MessageID string
	PostedAt  time.Time
	ExpiresAt time.Time
}

type Lookup struct {
	GuildID   string
	ChannelID string
	SourceKey string
	Scope     Scope
	TTL       time.Duration
}

type Store interface {
	Find(ctx context.Context, q Lookup) (*Record, error)
	Record(ctx context.Context, r Record, scope Scope, ttl time.Duration) (*Record, bool, error)
	DeleteByMessages(ctx context.Context, channelID string, messageIDs ...string) error
	DeleteByChannel(ctx context.Context, channelID string) error
	DeleteByGuild(ctx context.Context, guildID string) error
	Close() error
}

func normalizeScope(s Scope) Scope {
	if s == ScopeServer {
		return ScopeServer
	}

	return ScopeChannel
}

func effectiveExpiry(rec Record, ttl time.Duration) time.Time {
	if ttl <= 0 {
		return rec.ExpiresAt
	}

	limit := rec.PostedAt.Add(ttl)
	if limit.Before(rec.ExpiresAt) {
		return limit
	}

	return rec.ExpiresAt
}

func isActive(rec Record, now time.Time, ttl time.Duration) bool {
	return effectiveExpiry(rec, ttl).After(now)
}
