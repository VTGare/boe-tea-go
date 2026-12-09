package postgres

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/VTGare/boe-tea-go/store"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// fakeRow implements artworkRow/guildRow by assigning canned values in order.
type fakeRow struct {
	vals []any
	err  error
}

func (f *fakeRow) Scan(dest ...any) error {
	if f.err != nil {
		return f.err
	}

	if len(dest) != len(f.vals) {
		return fmt.Errorf("fakeRow: %d dests for %d vals", len(dest), len(f.vals))
	}

	for i, d := range dest {
		rv := reflect.ValueOf(d)
		Expect(rv.Kind()).To(Equal(reflect.Ptr))

		v := reflect.ValueOf(f.vals[i])
		if v.IsValid() && v.Type().AssignableTo(rv.Elem().Type()) {
			rv.Elem().Set(v)
		} else if !v.IsValid() {
			rv.Elem().Set(reflect.Zero(rv.Elem().Type()))
		} else {
			return fmt.Errorf("fakeRow: val %d (%v) not assignable to %v", i, v.Type(), rv.Elem().Type())
		}
	}

	return nil
}

var _ = Describe("escapeILIKE", func() {
	DescribeTable(
		"escapes LIKE wildcards",
		func(in, expected string) {
			Expect(escapeILIKE(in)).To(Equal(expected))
		},
		Entry("plain text", "hello world", "hello world"),
		Entry("percent", "100%", `100\%`),
		Entry("underscore", "a_b", `a\_b`),
		Entry("backslash", `a\b`, `a\\b`),
		Entry("all combined", `%_\`, `\%\_\\`),
		Entry("empty", "", ""),
	)
})

var _ = Describe("artworkWhere", func() {
	It("filters by IDs alone", func() {
		where, args := artworkWhere(store.ArtworkFilter{IDs: []int{1, 2}})

		Expect(where).To(Equal("WHERE id = ANY($1)"))
		Expect(args).To(HaveLen(1))
	})

	It("filters by URL alone", func() {
		where, args := artworkWhere(store.ArtworkFilter{URL: "https://x/y"})

		Expect(where).To(Equal("WHERE url = $1"))
		Expect(args).To(Equal([]any{"https://x/y"}))
	})

	It("searches title and author with a parenthesized literal substring", func() {
		where, args := artworkWhere(store.ArtworkFilter{Query: "100%_x"})

		Expect(where).To(Equal(`WHERE (author ILIKE $1 ESCAPE '\' OR title ILIKE $1 ESCAPE '\')`))
		Expect(args).To(Equal([]any{`%100\%\_x%`}))
	})

	It("combines Query and Time with AND", func() {
		where, args := artworkWhere(store.ArtworkFilter{Query: "cat", Time: time.Hour})

		Expect(where).To(Equal(`WHERE (author ILIKE $1 ESCAPE '\' OR title ILIKE $1 ESCAPE '\') AND created_at >= $2`))
		Expect(args).To(HaveLen(2))
		Expect(args[0]).To(Equal("%cat%"))
	})

	It("combines IDs and Time with AND", func() {
		where, args := artworkWhere(store.ArtworkFilter{IDs: []int{1, 2}, Time: time.Hour})

		Expect(where).To(Equal(`WHERE id = ANY($1) AND created_at >= $2`))
		Expect(args).To(HaveLen(2))
	})

	It("combines IDs, URL and Query with AND", func() {
		where, args := artworkWhere(store.ArtworkFilter{IDs: []int{1, 2}, URL: "https://x/y", Query: "q"})

		Expect(where).To(Equal(`WHERE id = ANY($1) AND url = $2 AND (author ILIKE $3 ESCAPE '\' OR title ILIKE $3 ESCAPE '\')`))
		Expect(args).To(HaveLen(3))
	})

	It("combines author, title and time with AND", func() {
		where, args := artworkWhere(store.ArtworkFilter{Author: "a", Title: "t", Time: time.Hour})

		Expect(where).To(MatchRegexp(`^WHERE .* AND .* AND .*$`))
		Expect(where).To(ContainSubstring("author ILIKE $1"))
		Expect(where).To(ContainSubstring("title ILIKE $2"))
		Expect(where).To(ContainSubstring("created_at >="))
		Expect(args).To(HaveLen(3))
	})

	It("returns no filter for an empty filter", func() {
		where, args := artworkWhere(store.ArtworkFilter{})

		Expect(where).To(BeEmpty())
		Expect(args).To(BeNil())
	})
})

var _ = Describe("listBookmarksQuery", func() {
	It("joins artworks and defaults to descending created_at order", func() {
		query, args := listBookmarksQuery("u1", store.BookmarkFilterAll, store.Descending)

		Expect(query).To(Equal(
			`SELECT b.user_id, b.artwork_id, b.nsfw, b.created_at FROM bookmarks b INNER JOIN artworks a ON a.id = b.artwork_id WHERE b.user_id = $1 ORDER BY b.created_at DESC, b.artwork_id DESC`,
		))
		Expect(args).To(Equal([]any{"u1"}))
	})

	It("applies NSFW filter, time cutoff, popularity sort, and pagination", func() {
		before := time.Now().Add(-24 * time.Hour)
		query, args := listBookmarksQuery("u1", store.BookmarkFilterSafe, store.Ascending, store.BookmarkListOptions{
			Sort:  store.ByPopularity,
			Time:  24 * time.Hour,
			Limit: 10,
			Skip:  20,
		})
		after := time.Now().Add(-24 * time.Hour)

		Expect(query).To(Equal(
			`SELECT b.user_id, b.artwork_id, b.nsfw, b.created_at FROM bookmarks b INNER JOIN artworks a ON a.id = b.artwork_id WHERE b.user_id = $1 AND b.nsfw = $2 AND b.created_at >= $3 ORDER BY a.favourites ASC, b.artwork_id ASC LIMIT $4 OFFSET $5`,
		))
		Expect(args).To(HaveLen(5))
		Expect(args[0]).To(Equal("u1"))
		Expect(args[1]).To(BeFalse())
		cutoff, ok := args[2].(time.Time)
		Expect(ok).To(BeTrue())
		Expect(cutoff).To(BeTemporally(">=", before))
		Expect(cutoff).To(BeTemporally("<=", after))
		Expect(args[3]).To(Equal(int64(10)))
		Expect(args[4]).To(Equal(int64(20)))
	})

	It("filters unsafe bookmarks and ignores non-positive time", func() {
		query, args := listBookmarksQuery("u1", store.BookmarkFilterUnsafe, store.Descending, store.BookmarkListOptions{
			Time: -time.Hour,
		})

		Expect(query).To(Equal(
			`SELECT b.user_id, b.artwork_id, b.nsfw, b.created_at FROM bookmarks b INNER JOIN artworks a ON a.id = b.artwork_id WHERE b.user_id = $1 AND b.nsfw = $2 ORDER BY b.created_at DESC, b.artwork_id DESC`,
		))
		Expect(args).To(Equal([]any{"u1", true}))
	})
})

var _ = Describe("parsePoolConfig", func() {
	It("defaults MaxConns to 25 when pool_max_conns is not set", func() {
		urlCfg, err := parsePoolConfig("postgres://user:pass@localhost:5432/db?sslmode=disable")
		Expect(err).NotTo(HaveOccurred())
		Expect(urlCfg.MaxConns).To(Equal(int32(25)))

		kvCfg, err := parsePoolConfig("host=localhost port=5432 dbname=db sslmode=disable")
		Expect(err).NotTo(HaveOccurred())
		Expect(kvCfg.MaxConns).To(Equal(int32(25)))
	})

	It("preserves explicit pool_max_conns from URL and keyword/value DSNs", func() {
		urlCfg, err := parsePoolConfig("postgres://user:pass@localhost:5432/db?sslmode=disable&pool_max_conns=40")
		Expect(err).NotTo(HaveOccurred())
		Expect(urlCfg.MaxConns).To(Equal(int32(40)))

		kvCfg, err := parsePoolConfig("host=localhost port=5432 dbname=db pool_max_conns=40")
		Expect(err).NotTo(HaveOccurred())
		Expect(kvCfg.MaxConns).To(Equal(int32(40)))
	})
})

var _ = Describe("empty ID guards", func() {
	ctx := context.Background()

	It("guards guild writes against empty IDs while keeping Guild empty-ID DM fallback", func() {
		gs := &guildStore{}

		dm, err := gs.Guild(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(dm.Posting.Limit).To(Equal(100))

		_, err = gs.CreateGuild(ctx, "")
		Expect(err).To(MatchError(store.ErrGuildNotFound))

		_, err = gs.UpdateGuild(ctx, nil)
		Expect(err).To(MatchError(store.ErrGuildNotFound))

		_, err = gs.UpdateGuild(ctx, &store.Guild{})
		Expect(err).To(MatchError(store.ErrGuildNotFound))
	})

	It("guards user operations against empty IDs", func() {
		us := &userStore{}

		_, err := us.User(ctx, "")
		Expect(err).To(MatchError(store.ErrUserNotFound))

		_, err = us.CreateUser(ctx, "")
		Expect(err).To(MatchError(store.ErrUserNotFound))

		_, err = us.UpdateUser(ctx, nil)
		Expect(err).To(MatchError(store.ErrUserNotFound))

		_, err = us.UpdateUser(ctx, &store.User{})
		Expect(err).To(MatchError(store.ErrUserNotFound))

		_, err = us.CreateCrosspostGroup(ctx, "u1", nil)
		Expect(err).To(MatchError(errNilGroup))

		_, err = us.CreateCrosspostPair(ctx, "u1", nil)
		Expect(err).To(MatchError(errNilGroup))
	})

	It("guards artwork creation against nil input", func() {
		as := &artworkStore{}

		_, err := as.CreateArtwork(ctx, nil)
		Expect(err).To(MatchError(errNilArtwork))
	})

	It("guards bookmark writes against missing user or artwork IDs", func() {
		bs := &bookmarkStore{}

		_, err := bs.AddBookmark(ctx, nil)
		Expect(err).To(HaveOccurred())

		_, err = bs.AddBookmark(ctx, &store.Bookmark{UserID: "", ArtworkID: 1})
		Expect(err).To(HaveOccurred())

		_, err = bs.AddBookmark(ctx, &store.Bookmark{UserID: "u1", ArtworkID: 0})
		Expect(err).To(HaveOccurred())

		_, err = bs.DeleteBookmark(ctx, &store.Bookmark{UserID: "", ArtworkID: 1})
		Expect(err).To(HaveOccurred())
	})
})

var _ = Describe("isUniqueViolation", func() {
	It("detects unique violations", func() {
		Expect(isUniqueViolation(&pgconn.PgError{Code: "23505"})).To(BeTrue())
	})

	It("detects wrapped unique violations", func() {
		err := fmt.Errorf("insert: %w", &pgconn.PgError{Code: "23505"})

		Expect(isUniqueViolation(err)).To(BeTrue())
	})

	It("returns false for other errors", func() {
		Expect(isUniqueViolation(&pgconn.PgError{Code: "23503"})).To(BeFalse())
		Expect(isUniqueViolation(errors.New("boom"))).To(BeFalse())
		Expect(isUniqueViolation(nil)).To(BeFalse())
	})
})

var _ = Describe("scanArtwork", func() {
	now := time.Now().UTC()

	It("scans a full row", func() {
		a := &store.Artwork{}

		err := scanArtwork(&fakeRow{vals: []any{7, "t", "a", "u", "twitter:1", []string{"i"}, 3, now, now}}, a)

		Expect(err).NotTo(HaveOccurred())
		Expect(a.ID).To(Equal(7))
		Expect(a.SourceKey).To(Equal("twitter:1"))
		Expect(a.Images).To(Equal([]string{"i"}))
		Expect(a.Favorites).To(Equal(3))
	})

	It("maps no rows to ErrArtworkNotFound", func() {
		err := scanArtwork(&fakeRow{err: pgx.ErrNoRows}, &store.Artwork{})

		Expect(err).To(MatchError(store.ErrArtworkNotFound))
	})

	It("treats missing images as empty", func() {
		a := &store.Artwork{}

		err := scanArtwork(&fakeRow{vals: []any{7, "t", "a", "u", "", []string(nil), 0, now, now}}, a)

		Expect(err).NotTo(HaveOccurred())
		Expect(a.Images).ToNot(BeNil())
		Expect(a.Images).To(BeEmpty())
	})
})

var _ = Describe("scanGuild", func() {
	now := time.Now().UTC()
	vals := []any{
		"g", "bt!", 10, true, false, true, true, true, false,
		[]string{"pixiv"},
		"strict", "server", 72 * time.Hour,
		[]string{"c"},
		now, now,
	}

	It("scans a full row into grouped settings", func() {
		g := &store.Guild{}

		Expect(scanGuild(&fakeRow{vals: vals}, g)).To(Succeed())
		Expect(g.ID).To(Equal("g"))
		Expect(g.Posting).To(Equal(store.Posting{
			Limit: 10, Tags: true, Crosspost: true, SkipFirstTweet: true, Quotes: true,
		}))
		Expect(g.Repost).To(Equal(store.Repost{Mode: store.RepostStrict, Scope: store.RepostScopeServer, TTL: 72 * time.Hour}))
		Expect(g.ProviderEnabled("pixiv")).To(BeFalse())
		Expect(g.ProviderEnabled("twitter")).To(BeTrue())
		Expect(g.ArtChannels).To(Equal([]string{"c"}))
	})

	It("lists settings in column order for writes", func() {
		g := &store.Guild{}
		Expect(scanGuild(&fakeRow{vals: vals}, g)).To(Succeed())

		// settingValues mirrors scanGuild minus id, art_channels, and timestamps.
		values := settingValues(g)
		Expect(values).To(HaveLen(len(vals) - 4))
		Expect(values[0]).To(Equal("bt!"))
		Expect(values[8]).To(Equal([]string{"pixiv"}))
		Expect(values[9]).To(Equal("strict"))
		Expect(values[10]).To(Equal("server"))
		Expect(values[11]).To(Equal(72 * time.Hour))
	})

	It("maps no rows to ErrGuildNotFound", func() {
		err := scanGuild(&fakeRow{err: pgx.ErrNoRows}, &store.Guild{})

		Expect(err).To(MatchError(store.ErrGuildNotFound))
	})
})
