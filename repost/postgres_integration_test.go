//go:build integration

package repost

import (
	"context"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/VTGare/boe-tea-go/store/postgres"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func testDSN() string {
	if dsn := os.Getenv("POSTGRES_DSN"); dsn != "" {
		return dsn
	}

	return "postgres://boetea:test@127.0.0.1:5433/boetea_test?sslmode=disable"
}

var _ = Describe("Postgres store", func() {
	var (
		ctx   context.Context
		pool  *pgxpool.Pool
		pg    *Postgres
		clock time.Time
	)

	BeforeEach(func() {
		ctx = context.Background()
		clock = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

		// Use an isolated schema so running alongside store/postgres integration
		// tests never races on TRUNCATE reposts.
		admin, err := pgxpool.New(ctx, testDSN())
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(admin.Close)

		// Share the migration advisory lock so parallel integration packages do
		// not race on pg_trgm creation.
		err = pgx.BeginFunc(ctx, admin, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7241503)`); err != nil {
				return err
			}

			_, err := tx.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS pg_trgm SCHEMA public`)

			return err
		})
		Expect(err).NotTo(HaveOccurred())

		_, err = admin.Exec(ctx, `DROP SCHEMA IF EXISTS repost_it CASCADE; CREATE SCHEMA repost_it`)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(func() { _, _ = admin.Exec(context.Background(), `DROP SCHEMA IF EXISTS repost_it CASCADE`) })

		cfg, err := pgxpool.ParseConfig(testDSN())
		Expect(err).NotTo(HaveOccurred())
		cfg.ConnConfig.RuntimeParams["search_path"] = "repost_it, public"

		pool, err = pgxpool.NewWithConfig(ctx, cfg)
		Expect(err).NotTo(HaveOccurred())
		DeferCleanup(pool.Close)

		// Apply migrations inside repost_it by connecting postgres.New with search_path.
		sep := "?"
		if strings.Contains(testDSN(), "?") {
			sep = "&"
		}

		st, err := postgres.New(ctx, testDSN()+sep+"search_path=repost_it,public")
		Expect(err).NotTo(HaveOccurred())
		Expect(st.Init(ctx)).To(Succeed())
		DeferCleanup(func() { _ = st.Close(context.Background()) })

		pg = NewPostgres(ctx, pool)
		pg.now = func() time.Time { return clock }
		DeferCleanup(func() { _ = pg.Close() })
	})

	It("records atomically under concurrent writes in server scope", func() {
		const workers = 12
		var (
			wg       sync.WaitGroup
			recorded atomic.Int32
			seenOrig atomic.Int32
		)

		wg.Add(workers)
		for i := range workers {
			go func(idx int) {
				defer wg.Done()

				rec := Record{
					GuildID:   "g-race",
					ChannelID: "c-" + string(rune('a'+idx)),
					SourceKey: "twitter:999",
					URL:       "https://x.com/a/status/999",
					MessageID: "m-" + string(rune('a'+idx)),
				}

				existing, ok, err := pg.Record(ctx, rec, ScopeServer, time.Hour)
				Expect(err).NotTo(HaveOccurred())

				if ok {
					recorded.Add(1)
				} else if existing != nil && existing.SourceKey == "twitter:999" {
					seenOrig.Add(1)
				}
			}(i)
		}

		wg.Wait()

		Expect(recorded.Load()).To(Equal(int32(1)))
		Expect(seenOrig.Load()).To(Equal(int32(workers - 1)))
	})

	It("supports switching between channel and server scope seamlessly", func() {
		rec := Record{
			GuildID: "g1", ChannelID: "c1", SourceKey: "pixiv:10",
			URL: "https://pixiv.net/artworks/10", MessageID: "m1",
		}

		_, ok, err := pg.Record(ctx, rec, ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())

		_, err = pg.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c2", SourceKey: "pixiv:10", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(ErrNotFound))

		found, err := pg.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c2", SourceKey: "pixiv:10", Scope: ScopeServer, TTL: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		Expect(found.ChannelID).To(Equal("c1"))
		Expect(found.MessageID).To(Equal("m1"))
	})

	It("honors shorter TTLs and sweeps expired rows", func() {
		rec := Record{
			GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:7",
			URL: "https://x.com/a/status/7", MessageID: "m1",
		}

		_, ok, err := pg.Record(ctx, rec, ScopeChannel, 24*time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())

		clock = clock.Add(2 * time.Hour)

		_, err = pg.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:7", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(ErrNotFound))

		found, err := pg.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:7", Scope: ScopeChannel, TTL: 24 * time.Hour})
		Expect(err).NotTo(HaveOccurred())
		Expect(found.MessageID).To(Equal("m1"))

		clock = clock.Add(23 * time.Hour)
		Expect(pg.DeleteExpired(ctx)).To(Succeed())

		var count int
		Expect(pool.QueryRow(ctx, `SELECT count(*) FROM reposts`).Scan(&count)).To(Succeed())
		Expect(count).To(Equal(0))
	})

	It("deletes by messages, channel and guild", func() {
		for _, rec := range []Record{
			{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:1", URL: "u1", MessageID: "m1"},
			{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:2", URL: "u2", MessageID: "m2"},
			{GuildID: "g1", ChannelID: "c2", SourceKey: "twitter:3", URL: "u3", MessageID: "m3"},
			{GuildID: "g2", ChannelID: "c3", SourceKey: "twitter:4", URL: "u4", MessageID: "m4"},
		} {
			_, ok, err := pg.Record(ctx, rec, ScopeChannel, time.Hour)
			Expect(err).NotTo(HaveOccurred())
			Expect(ok).To(BeTrue())
		}

		Expect(pg.DeleteByMessages(ctx, "c1", "m1")).To(Succeed())
		_, err := pg.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:1", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(ErrNotFound))

		found, err := pg.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:2", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		Expect(found.MessageID).To(Equal("m2"))

		Expect(pg.DeleteByChannel(ctx, "c1")).To(Succeed())
		_, err = pg.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:2", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(ErrNotFound))

		Expect(pg.DeleteByGuild(ctx, "g1")).To(Succeed())
		_, err = pg.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c2", SourceKey: "twitter:3", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(ErrNotFound))

		found, err = pg.Find(ctx, Lookup{GuildID: "g2", ChannelID: "c3", SourceKey: "twitter:4", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		Expect(found.MessageID).To(Equal("m4"))
	})
})
