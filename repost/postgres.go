package repost

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const defaultSweepInterval = 10 * time.Minute

type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type Postgres struct {
	pool     *pgxpool.Pool
	now      func() time.Time
	cancel   context.CancelFunc
	done     chan struct{}
	stopOnce sync.Once
}

func NewPostgres(ctx context.Context, pool *pgxpool.Pool) *Postgres {
	sweepCtx, cancel := context.WithCancel(ctx)
	p := &Postgres{
		pool:   pool,
		now:    func() time.Time { return time.Now().UTC() },
		cancel: cancel,
		done:   make(chan struct{}),
	}

	go p.sweepLoop(sweepCtx, defaultSweepInterval)

	return p
}

func (p *Postgres) Find(ctx context.Context, q Lookup) (*Record, error) {
	return findActive(ctx, p.pool, q, p.now())
}

func (p *Postgres) Record(ctx context.Context, r Record, scope Scope, ttl time.Duration) (*Record, bool, error) {
	if ttl <= 0 {
		return nil, false, nil
	}

	scope = normalizeScope(scope)
	now := p.now()
	if r.PostedAt.IsZero() {
		r.PostedAt = now
	}

	r.ExpiresAt = r.PostedAt.Add(ttl)

	lockKey := r.ChannelID + ":" + r.SourceKey
	if scope == ScopeServer {
		lockKey = r.GuildID + ":" + r.SourceKey
	}

	var (
		existing *Record
		recorded bool
	)

	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, lockKey); err != nil {
			return err
		}

		found, err := findActive(ctx, tx, Lookup{
			GuildID:   r.GuildID,
			ChannelID: r.ChannelID,
			SourceKey: r.SourceKey,
			Scope:     scope,
			TTL:       ttl,
		}, now)
		if err == nil {
			existing = found

			return nil
		}

		if !errors.Is(err, ErrNotFound) {
			return err
		}

		_, err = tx.Exec(ctx, `INSERT INTO reposts (guild_id, channel_id, source_key, url, message_id, posted_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (channel_id, source_key) DO UPDATE SET
				guild_id = EXCLUDED.guild_id,
				url = EXCLUDED.url,
				message_id = EXCLUDED.message_id,
				posted_at = EXCLUDED.posted_at,
				expires_at = EXCLUDED.expires_at`,
			r.GuildID, r.ChannelID, r.SourceKey, r.URL, r.MessageID, r.PostedAt, r.ExpiresAt,
		)
		if err != nil {
			return err
		}

		recorded = true

		return nil
	})
	if err != nil {
		return nil, false, err
	}

	return existing, recorded, nil
}

func (p *Postgres) DeleteByMessages(ctx context.Context, channelID string, messageIDs ...string) error {
	if len(messageIDs) == 0 {
		return nil
	}

	_, err := p.pool.Exec(ctx, `DELETE FROM reposts WHERE channel_id = $1 AND message_id = ANY($2)`, channelID, messageIDs)

	return err
}

func (p *Postgres) DeleteByChannel(ctx context.Context, channelID string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM reposts WHERE channel_id = $1`, channelID)

	return err
}

func (p *Postgres) DeleteByGuild(ctx context.Context, guildID string) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM reposts WHERE guild_id = $1`, guildID)

	return err
}

func (p *Postgres) DeleteExpired(ctx context.Context) error {
	_, err := p.pool.Exec(ctx, `DELETE FROM reposts WHERE expires_at <= $1`, p.now())

	return err
}

func (p *Postgres) Close() error {
	p.stopOnce.Do(func() {
		p.cancel()
		<-p.done
	})

	return nil
}

func (p *Postgres) sweepLoop(ctx context.Context, interval time.Duration) {
	defer close(p.done)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			_ = p.DeleteExpired(sweepCtx)
			cancel()
		}
	}
}

func findActive(ctx context.Context, q rowQuerier, lookup Lookup, now time.Time) (*Record, error) {
	var cutoff *time.Time
	if lookup.TTL > 0 {
		t := now.Add(-lookup.TTL)
		cutoff = &t
	}

	var row pgx.Row
	if normalizeScope(lookup.Scope) == ScopeServer {
		row = q.QueryRow(ctx, `SELECT guild_id, channel_id, source_key, url, message_id, posted_at, expires_at
			FROM reposts
			WHERE guild_id = $1 AND source_key = $2 AND expires_at > $3
				AND ($4::timestamptz IS NULL OR posted_at > $4)
			ORDER BY posted_at ASC
			LIMIT 1`,
			lookup.GuildID, lookup.SourceKey, now, cutoff,
		)
	} else {
		row = q.QueryRow(ctx, `SELECT guild_id, channel_id, source_key, url, message_id, posted_at, expires_at
			FROM reposts
			WHERE channel_id = $1 AND source_key = $2 AND expires_at > $3
				AND ($4::timestamptz IS NULL OR posted_at > $4)`,
			lookup.ChannelID, lookup.SourceKey, now, cutoff,
		)
	}

	var rec Record
	if err := row.Scan(
		&rec.GuildID, &rec.ChannelID, &rec.SourceKey, &rec.URL,
		&rec.MessageID, &rec.PostedAt, &rec.ExpiresAt,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}

		return nil, err
	}

	rec.ExpiresAt = effectiveExpiry(rec, lookup.TTL)

	return &rec, nil
}
