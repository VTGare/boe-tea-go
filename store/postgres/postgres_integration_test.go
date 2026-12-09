//go:build integration

package postgres

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/VTGare/boe-tea-go/store"
	"github.com/VTGare/boe-tea-go/store/conformance"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var (
	testStore     store.Store
	statefulStore store.Store
)

var _ = Describe("Postgres", func() {
	conformance.Specs(func() store.Store { return testStore })
})

var _ = Describe("StatefulStore over Postgres", func() {
	conformance.Specs(func() store.Store { return statefulStore })
})

func dsn() string {
	if dsn := os.Getenv("POSTGRES_DSN"); dsn != "" {
		return dsn
	}

	return "postgres://boetea:test@127.0.0.1:5433/boetea_test?sslmode=disable"
}

var _ = BeforeSuite(func() {
	var err error

	testStore, err = New(context.Background(), dsn())
	Expect(err).NotTo(HaveOccurred())
	Expect(testStore.Init(context.Background())).To(Succeed())
})

var _ = AfterSuite(func() {
	Expect(testStore.Close(context.Background())).To(Succeed())
})

var _ = BeforeEach(func() {
	ps, ok := testStore.(*Store)
	Expect(ok).To(BeTrue())

	_, err := ps.pool.Exec(context.Background(),
		`TRUNCATE reposts, bookmarks, user_groups, users, artworks, guilds RESTART IDENTITY CASCADE`)
	Expect(err).NotTo(HaveOccurred())

	statefulStore = store.NewStatefulStore(testStore)
})

var _ = Describe("Guilds", func() {
	ctx := context.Background()

	It("creates, reads, updates and changes art channels", func() {
		g, err := testStore.CreateGuild(ctx, "g-it")
		Expect(err).NotTo(HaveOccurred())
		Expect(g.ID).To(Equal("g-it"))

		afterAdd, err := testStore.AddArtChannels(ctx, g.ID, []string{"c1", "c2"})
		Expect(err).NotTo(HaveOccurred())
		Expect(afterAdd.ArtChannels).To(HaveLen(2))

		afterDup, err := testStore.AddArtChannels(ctx, g.ID, []string{"c2", "c3"})
		Expect(err).NotTo(HaveOccurred())
		Expect(afterDup.ArtChannels).To(HaveLen(3))

		afterDel, err := testStore.DeleteArtChannels(ctx, g.ID, []string{"c1"})
		Expect(err).NotTo(HaveOccurred())
		Expect(afterDel.ArtChannels).To(HaveLen(2))

		g.Prefix = "zz!"
		updated, err := testStore.UpdateGuild(ctx, g)
		Expect(err).NotTo(HaveOccurred())
		Expect(updated.Prefix).To(Equal("zz!"))
		Expect(updated.ArtChannels).To(Equal([]string{"c2", "c3"}))
	})

	It("preserves art channels when UpdateGuild is called with a stale guild", func() {
		stale, err := testStore.CreateGuild(ctx, "g-stale-ch")
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.AddArtChannels(ctx, stale.ID, []string{"c1", "c2"})
		Expect(err).NotTo(HaveOccurred())

		stale.Prefix = "!!"
		stale.ArtChannels = []string{"stale-only"}

		updated, err := testStore.UpdateGuild(ctx, stale)
		Expect(err).NotTo(HaveOccurred())
		Expect(updated.Prefix).To(Equal("!!"))
		Expect(updated.ArtChannels).To(Equal([]string{"c1", "c2"}))

		loaded, err := testStore.Guild(ctx, stale.ID)
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.Prefix).To(Equal("!!"))
		Expect(loaded.ArtChannels).To(Equal([]string{"c1", "c2"}))
	})

	It("accepts an empty art channel add on a guild with no channels", func() {
		_, err := testStore.CreateGuild(ctx, "g-empty")
		Expect(err).NotTo(HaveOccurred())

		g, err := testStore.AddArtChannels(ctx, "g-empty", []string{})
		Expect(err).NotTo(HaveOccurred())
		Expect(g.ArtChannels).To(BeEmpty())
	})

	It("keeps art channels in insertion order", func() {
		_, err := testStore.CreateGuild(ctx, "g-order")
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.AddArtChannels(ctx, "g-order", []string{"c9", "c1", "c5"})
		Expect(err).NotTo(HaveOccurred())

		g, err := testStore.AddArtChannels(ctx, "g-order", []string{"c1", "c3"})
		Expect(err).NotTo(HaveOccurred())
		Expect(g.ArtChannels).To(Equal([]string{"c9", "c1", "c5", "c3"}))

		g, err = testStore.DeleteArtChannels(ctx, "g-order", []string{"c1"})
		Expect(err).NotTo(HaveOccurred())
		Expect(g.ArtChannels).To(Equal([]string{"c9", "c5", "c3"}))

		g, err = testStore.DeleteArtChannels(ctx, "g-order", nil)
		Expect(err).NotTo(HaveOccurred())
		Expect(g.ArtChannels).To(Equal([]string{"c9", "c5", "c3"}))
	})

	It("returns the DM guild for empty IDs and errors on missing or empty-ID guild writes", func() {
		dm, err := testStore.Guild(ctx, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(dm.Posting.Limit).To(Equal(100))

		_, err = testStore.CreateGuild(ctx, "")
		Expect(err).To(MatchError(store.ErrGuildNotFound))

		_, err = testStore.UpdateGuild(ctx, store.DefaultGuild("missing-it"))
		Expect(err).To(MatchError(store.ErrGuildNotFound))
	})
})

var _ = Describe("Users and crossposts", func() {
	ctx := context.Background()

	It("auto-creates users, rejects duplicates and reports missing updates", func() {
		u, err := testStore.User(ctx, "u-it")
		Expect(err).NotTo(HaveOccurred())
		Expect(u.ID).To(Equal("u-it"))

		_, err = testStore.CreateUser(ctx, "u-dup")
		Expect(err).NotTo(HaveOccurred())
		_, err = testStore.CreateUser(ctx, "u-dup")
		Expect(err).To(HaveOccurred())

		_, err = testStore.UpdateUser(ctx, store.DefaultUser("u-missing"))
		Expect(err).To(MatchError(store.ErrUserNotFound))

		_, err = testStore.User(ctx, "")
		Expect(err).To(MatchError(store.ErrUserNotFound))

		_, err = testStore.CreateUser(ctx, "")
		Expect(err).To(MatchError(store.ErrUserNotFound))
	})

	It("adds crosspost channels once, in order, and removes them", func() {
		_, err := testStore.User(ctx, "u-ch")
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.CreateCrosspostGroup(ctx, "u-ch", &store.Group{Name: "g", Parent: "p"})
		Expect(err).NotTo(HaveOccurred())

		for _, ch := range []string{"c2", "c1", "c2"} {
			_, err = testStore.AddCrosspostChannel(ctx, "u-ch", "g", ch)
			Expect(err).NotTo(HaveOccurred())
		}

		u, err := testStore.User(ctx, "u-ch")
		Expect(err).NotTo(HaveOccurred())
		Expect(u.Groups).To(HaveLen(1))
		Expect(u.Groups[0].Children).To(Equal([]string{"c2", "c1"}))

		u, err = testStore.DeleteCrosspostChannel(ctx, "u-ch", "g", "c2")
		Expect(err).NotTo(HaveOccurred())
		Expect(u.Groups[0].Children).To(Equal([]string{"c1"}))
	})

	It("manages crosspost groups from creation to deletion", func() {
		_, err := testStore.User(ctx, "u-it")
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.CreateCrosspostGroup(ctx, "u-it", &store.Group{Name: "g1", Parent: "p1"})
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.CreateCrosspostGroup(ctx, "u-it", &store.Group{Name: "g2", Parent: "p1"})
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.AddCrosspostChannel(ctx, "u-it", "g1", "c1")
		Expect(err).NotTo(HaveOccurred())

		loaded, err := testStore.User(ctx, "u-it")
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.Groups).To(HaveLen(2))

		_, err = testStore.DeleteCrosspostChannel(ctx, "u-it", "g1", "c1")
		Expect(err).NotTo(HaveOccurred())
		_, err = testStore.EditCrosspostParent(ctx, "u-it", "g1", "p2")
		Expect(err).NotTo(HaveOccurred())
		_, err = testStore.RenameCrosspostGroup(ctx, "u-it", "g1", "g1r")
		Expect(err).NotTo(HaveOccurred())
		_, err = testStore.DeleteCrosspostGroup(ctx, "u-it", "g1r")
		Expect(err).NotTo(HaveOccurred())
		_, err = testStore.DeleteCrosspostGroup(ctx, "u-it", "g2")
		Expect(err).NotTo(HaveOccurred())
	})

	It("returns fresh groups from UpdateUser even when caller omits them", func() {
		_, err := testStore.User(ctx, "u-groups")
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.CreateCrosspostGroup(ctx, "u-groups", &store.Group{
			Name:     "main",
			Parent:   "p1",
			Children: []string{"c1"},
		})
		Expect(err).NotTo(HaveOccurred())

		stale := store.DefaultUser("u-groups")
		stale.DM = false
		stale.Groups = nil

		updated, err := testStore.UpdateUser(ctx, stale)
		Expect(err).NotTo(HaveOccurred())
		Expect(updated.DM).To(BeFalse())
		Expect(updated.Groups).To(HaveLen(1))
		Expect(updated.Groups[0].Name).To(Equal("main"))
		Expect(updated.Groups[0].Children).To(Equal([]string{"c1"}))
	})

	It("reports ErrGroupAlreadyExists for duplicate groups, pairs, and renames", func() {
		_, err := testStore.User(ctx, "u-group-dup")
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.CreateCrosspostGroup(ctx, "u-group-dup", &store.Group{Name: "g1", Parent: "p1"})
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.CreateCrosspostGroup(ctx, "u-group-dup", &store.Group{Name: "g1", Parent: "p2"})
		Expect(err).To(MatchError(store.ErrGroupAlreadyExists))

		_, err = testStore.CreateCrosspostPair(ctx, "u-group-dup", &store.Group{Name: "g1", Children: []string{"c1", "c2"}})
		Expect(err).To(MatchError(store.ErrGroupAlreadyExists))

		_, err = testStore.CreateCrosspostPair(ctx, "u-group-dup", &store.Group{Name: "pair1", Children: []string{"c1", "c2"}})
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.CreateCrosspostPair(ctx, "u-group-dup", &store.Group{Name: "pair1", Children: []string{"c3", "c4"}})
		Expect(err).To(MatchError(store.ErrGroupAlreadyExists))

		_, err = testStore.RenameCrosspostGroup(ctx, "u-group-dup", "g1", "pair1")
		Expect(err).To(MatchError(store.ErrGroupAlreadyExists))
	})

	It("reports ErrGroupNotFound when deleting, renaming, or re-parenting a missing group", func() {
		_, err := testStore.User(ctx, "u-group-missing")
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.DeleteCrosspostGroup(ctx, "u-group-missing", "missing")
		Expect(err).To(MatchError(store.ErrGroupNotFound))

		_, err = testStore.RenameCrosspostGroup(ctx, "u-group-missing", "missing", "renamed")
		Expect(err).To(MatchError(store.ErrGroupNotFound))

		_, err = testStore.EditCrosspostParent(ctx, "u-group-missing", "missing", "p2")
		Expect(err).To(MatchError(store.ErrGroupNotFound))

		_, err = testStore.AddCrosspostChannel(ctx, "u-group-missing", "missing", "c1")
		Expect(err).To(MatchError(store.ErrGroupNotFound))

		_, err = testStore.DeleteCrosspostChannel(ctx, "u-group-missing", "missing", "c1")
		Expect(err).To(MatchError(store.ErrGroupNotFound))
	})

	It("adds an existing crosspost channel idempotently and rejects missing users on delete", func() {
		_, err := testStore.User(ctx, "u-ch-idem")
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.CreateCrosspostGroup(ctx, "u-ch-idem", &store.Group{Name: "g", Parent: "p"})
		Expect(err).NotTo(HaveOccurred())

		first, err := testStore.AddCrosspostChannel(ctx, "u-ch-idem", "g", "c1")
		Expect(err).NotTo(HaveOccurred())
		Expect(first.Groups[0].Children).To(Equal([]string{"c1"}))

		again, err := testStore.AddCrosspostChannel(ctx, "u-ch-idem", "g", "c1")
		Expect(err).NotTo(HaveOccurred())
		Expect(again.Groups[0].Children).To(Equal([]string{"c1"}))

		_, err = testStore.DeleteCrosspostChannel(ctx, "u-nobody", "g", "c1")
		Expect(err).To(MatchError(store.ErrUserNotFound))
	})
})

var _ = Describe("Artworks", func() {
	ctx := context.Background()

	It("creates and looks up by id and url", func() {
		created, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title: "Hello", Author: "World",
			URL:    fmt.Sprintf("https://example.com/%d", time.Now().UnixNano()),
			Images: []string{"https://example.com/a.jpg"},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(created.ID).NotTo(BeZero())

		_, err = testStore.Artwork(ctx, 0, "")
		Expect(err).To(MatchError(store.ErrArtworkNotFound))

		byID, err := testStore.Artwork(ctx, created.ID, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(byID.URL).To(Equal(created.URL))

		byURL, err := testStore.Artwork(ctx, 0, created.URL)
		Expect(err).NotTo(HaveOccurred())
		Expect(byURL.ID).To(Equal(created.ID))
	})

	It("creates artworks idempotently on duplicate URL, source key, and concurrent inserts", func() {
		first, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title:     "Hello",
			Author:    "World",
			URL:       "https://example.com/idem/1",
			SourceKey: "twitter:idem1",
		})
		Expect(err).NotTo(HaveOccurred())

		dupURL, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title:  "Duplicate URL",
			Author: "Other",
			URL:    first.URL,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(dupURL.ID).To(Equal(first.ID))

		dupKey, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title:     "Duplicate Key",
			Author:    "Other",
			URL:       "https://example.com/idem/renamed",
			SourceKey: first.SourceKey,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(dupKey.ID).To(Equal(first.ID))

		const workers = 8
		ids := make([]int, workers)
		errs := make([]error, workers)

		var wg sync.WaitGroup
		wg.Add(workers)
		for i := range workers {
			go func(idx int) {
				defer wg.Done()

				art, createErr := testStore.CreateArtwork(ctx, &store.Artwork{
					Title:     "Race",
					Author:    "Race",
					URL:       "https://example.com/idem/race",
					SourceKey: "twitter:idem-race",
				})
				if createErr != nil {
					errs[idx] = createErr
					return
				}

				ids[idx] = art.ID
			}(i)
		}
		wg.Wait()

		for i := range workers {
			Expect(errs[i]).NotTo(HaveOccurred())
			Expect(ids[i]).To(Equal(ids[0]))
		}
	})

	It("backfills an empty source_key on URL conflict without colliding with another row", func() {
		legacy, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title:  "Legacy",
			Author: "Artist",
			URL:    "https://example.com/backfill/1",
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(legacy.SourceKey).To(BeEmpty())

		backfilled, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title:     "Legacy",
			Author:    "Artist",
			URL:       legacy.URL,
			SourceKey: "twitter:backfill1",
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(backfilled.ID).To(Equal(legacy.ID))
		Expect(backfilled.SourceKey).To(Equal("twitter:backfill1"))

		byKey, err := testStore.ArtworkByKey(ctx, "twitter:backfill1")
		Expect(err).NotTo(HaveOccurred())
		Expect(byKey.ID).To(Equal(legacy.ID))

		// Conflicting source_key owned by another row is skipped instead of failing.
		other, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title:  "Other",
			Author: "Artist",
			URL:    "https://example.com/backfill/2",
		})
		Expect(err).NotTo(HaveOccurred())

		res, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title:     "Other",
			Author:    "Artist",
			URL:       other.URL,
			SourceKey: "twitter:backfill1",
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(res.ID).To(Equal(legacy.ID))
	})

	It("pages through tied popularity without overlap or gaps", func() {
		ids := make(map[int]struct{})
		for i := range 7 {
			a, err := testStore.CreateArtwork(ctx, &store.Artwork{
				Title: "tie", Author: "tie",
				URL: fmt.Sprintf("https://example.com/tie%d", i),
			})
			Expect(err).NotTo(HaveOccurred())
			ids[a.ID] = struct{}{}
		}

		seen := make(map[int]struct{})
		for skip := int64(0); skip < 7; skip += 3 {
			page, err := testStore.SearchArtworks(ctx, store.ArtworkFilter{}, store.ArtworkSearchOptions{
				Sort: store.ByPopularity, Order: store.Descending, Limit: 3, Skip: skip,
			})
			Expect(err).NotTo(HaveOccurred())

			for _, a := range page {
				Expect(seen).NotTo(HaveKey(a.ID))
				seen[a.ID] = struct{}{}
			}
		}

		Expect(seen).To(Equal(ids))
	})

	It("searches literal case-insensitive substrings", func() {
		_, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title:     "Hello World",
			Author:    "Some Author",
			URL:       fmt.Sprintf("https://example.com/s%d", time.Now().UnixNano()),
			CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
		})
		Expect(err).NotTo(HaveOccurred())

		results, err := testStore.SearchArtworks(ctx, store.ArtworkFilter{Query: "hello"})
		Expect(err).NotTo(HaveOccurred())
		Expect(results).NotTo(BeEmpty())

		// % must be literal, not a wildcard
		escaped, err := testStore.SearchArtworks(ctx, store.ArtworkFilter{Query: "%"})
		Expect(err).NotTo(HaveOccurred())
		Expect(escaped).To(BeEmpty())

		withTime, err := testStore.SearchArtworks(ctx, store.ArtworkFilter{Query: "hello", Time: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		Expect(withTime).To(HaveLen(1))
	})
})

var _ = Describe("Bookmarks", func() {
	ctx := context.Background()

	It("adds, lists, counts and deletes bookmarks and keeps favourite counts in sync", func() {
		art, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title: "BM", Author: "BM",
			URL: fmt.Sprintf("https://example.com/b%d", time.Now().UnixNano()),
		})
		Expect(err).NotTo(HaveOccurred())

		added, err := testStore.AddBookmark(ctx, &store.Bookmark{UserID: "bm-it", ArtworkID: art.ID})
		Expect(err).NotTo(HaveOccurred())
		Expect(added).To(BeTrue())

		dup, err := testStore.AddBookmark(ctx, &store.Bookmark{UserID: "bm-it", ArtworkID: art.ID})
		Expect(err).NotTo(HaveOccurred())
		Expect(dup).To(BeFalse())

		count, err := testStore.CountBookmarks(ctx, "bm-it")
		Expect(err).NotTo(HaveOccurred())
		Expect(count).To(BeEquivalentTo(1))

		reloaded, err := testStore.Artwork(ctx, art.ID, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(reloaded.Favorites).To(Equal(1))

		deleted, err := testStore.DeleteBookmark(ctx, &store.Bookmark{UserID: "bm-it", ArtworkID: art.ID})
		Expect(err).NotTo(HaveOccurred())
		Expect(deleted).To(BeTrue())

		floor, err := testStore.Artwork(ctx, art.ID, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(floor.Favorites).To(Equal(0))

		_, err = testStore.AddBookmark(ctx, &store.Bookmark{UserID: "", ArtworkID: art.ID})
		Expect(err).To(HaveOccurred())

		_, err = testStore.AddBookmark(ctx, &store.Bookmark{UserID: "bm-it", ArtworkID: 0})
		Expect(err).To(HaveOccurred())
	})

	It("breaks ListBookmarks ties deterministically by artwork_id", func() {
		ts := time.Now().UTC().Truncate(time.Microsecond)
		var artIDs []int
		for i := range 3 {
			art, err := testStore.CreateArtwork(ctx, &store.Artwork{
				Title: "Tie", Author: "Tie",
				URL: fmt.Sprintf("https://example.com/bm-tie-%d", i),
			})
			Expect(err).NotTo(HaveOccurred())
			artIDs = append(artIDs, art.ID)

			added, err := testStore.AddBookmark(ctx, &store.Bookmark{
				UserID:    "bm-tie",
				ArtworkID: art.ID,
				CreatedAt: ts,
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(added).To(BeTrue())
		}

		desc, err := testStore.ListBookmarks(ctx, "bm-tie", store.BookmarkFilterAll, store.Descending)
		Expect(err).NotTo(HaveOccurred())
		Expect(desc).To(HaveLen(3))
		Expect(desc[0].ArtworkID).To(Equal(artIDs[2]))
		Expect(desc[1].ArtworkID).To(Equal(artIDs[1]))
		Expect(desc[2].ArtworkID).To(Equal(artIDs[0]))

		asc, err := testStore.ListBookmarks(ctx, "bm-tie", store.BookmarkFilterAll, store.Ascending)
		Expect(err).NotTo(HaveOccurred())
		Expect(asc).To(HaveLen(3))
		Expect(asc[0].ArtworkID).To(Equal(artIDs[0]))
		Expect(asc[1].ArtworkID).To(Equal(artIDs[1]))
		Expect(asc[2].ArtworkID).To(Equal(artIDs[2]))
	})

	It("excludes orphaned bookmarks from ListBookmarks and CountBookmarks", func() {
		art, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title: "Alive", Author: "Artist",
			URL: "https://example.com/bm-alive",
		})
		Expect(err).NotTo(HaveOccurred())

		added, err := testStore.AddBookmark(ctx, &store.Bookmark{UserID: "bm-orphan", ArtworkID: art.ID})
		Expect(err).NotTo(HaveOccurred())
		Expect(added).To(BeTrue())

		orphanAdded, err := testStore.AddBookmark(ctx, &store.Bookmark{UserID: "bm-orphan", ArtworkID: 999999})
		Expect(err).NotTo(HaveOccurred())
		Expect(orphanAdded).To(BeTrue())

		count, err := testStore.CountBookmarks(ctx, "bm-orphan")
		Expect(err).NotTo(HaveOccurred())
		Expect(count).To(BeEquivalentTo(1))

		listed, err := testStore.ListBookmarks(ctx, "bm-orphan", store.BookmarkFilterAll, store.Descending)
		Expect(err).NotTo(HaveOccurred())
		Expect(listed).To(HaveLen(1))
		Expect(listed[0].ArtworkID).To(Equal(art.ID))
	})

	It("filters ListBookmarks by bookmark creation time and sorts by artwork popularity", func() {
		a1, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title: "One", Author: "A", URL: "https://example.com/bm-sort-1",
		})
		Expect(err).NotTo(HaveOccurred())

		a2, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title: "Two", Author: "A", URL: "https://example.com/bm-sort-2",
		})
		Expect(err).NotTo(HaveOccurred())

		a3, err := testStore.CreateArtwork(ctx, &store.Artwork{
			Title: "Three", Author: "A", URL: "https://example.com/bm-sort-3",
		})
		Expect(err).NotTo(HaveOccurred())

		now := time.Now().UTC().Truncate(time.Microsecond)

		// Give a1=1, a2=3, a3=2 favourites and distinct bookmark timestamps.
		_, err = testStore.AddBookmark(ctx, &store.Bookmark{
			UserID: "bm-sort", ArtworkID: a1.ID, NSFW: false, CreatedAt: now.Add(-48 * time.Hour),
		})
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.AddBookmark(ctx, &store.Bookmark{
			UserID: "bm-sort", ArtworkID: a2.ID, NSFW: true, CreatedAt: now.Add(-2 * time.Hour),
		})
		Expect(err).NotTo(HaveOccurred())

		_, err = testStore.AddBookmark(ctx, &store.Bookmark{
			UserID: "bm-sort", ArtworkID: a3.ID, NSFW: false, CreatedAt: now.Add(-1 * time.Hour),
		})
		Expect(err).NotTo(HaveOccurred())

		for _, u := range []string{"other-1", "other-2"} {
			_, err = testStore.AddBookmark(ctx, &store.Bookmark{UserID: u, ArtworkID: a2.ID})
			Expect(err).NotTo(HaveOccurred())
		}

		_, err = testStore.AddBookmark(ctx, &store.Bookmark{UserID: "other-1", ArtworkID: a3.ID})
		Expect(err).NotTo(HaveOccurred())

		byPopDesc, err := testStore.ListBookmarks(ctx, "bm-sort", store.BookmarkFilterAll, store.Descending, store.BookmarkListOptions{
			Sort: store.ByPopularity,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(byPopDesc).To(HaveLen(3))
		Expect([]int{byPopDesc[0].ArtworkID, byPopDesc[1].ArtworkID, byPopDesc[2].ArtworkID}).To(Equal([]int{a2.ID, a3.ID, a1.ID}))

		byPopAsc, err := testStore.ListBookmarks(ctx, "bm-sort", store.BookmarkFilterAll, store.Ascending, store.BookmarkListOptions{
			Sort: store.ByPopularity,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(byPopAsc).To(HaveLen(3))
		Expect([]int{byPopAsc[0].ArtworkID, byPopAsc[1].ArtworkID, byPopAsc[2].ArtworkID}).To(Equal([]int{a1.ID, a3.ID, a2.ID}))

		recent, err := testStore.ListBookmarks(ctx, "bm-sort", store.BookmarkFilterAll, store.Descending, store.BookmarkListOptions{
			Time: 24 * time.Hour,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(recent).To(HaveLen(2))
		Expect([]int{recent[0].ArtworkID, recent[1].ArtworkID}).To(Equal([]int{a3.ID, a2.ID}))

		recentSafe, err := testStore.ListBookmarks(ctx, "bm-sort", store.BookmarkFilterSafe, store.Descending, store.BookmarkListOptions{
			Time: 24 * time.Hour,
			Sort: store.ByPopularity,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(recentSafe).To(HaveLen(1))
		Expect(recentSafe[0].ArtworkID).To(Equal(a3.ID))
	})
})

var _ = Describe("Guild settings", func() {
	ctx := context.Background()

	It("round-trips grouped settings, providers and repost settings", func() {
		g, err := testStore.CreateGuild(ctx, "g-settings")
		Expect(err).NotTo(HaveOccurred())
		Expect(g.Posting.SkipFirstTweet).To(BeTrue())
		Expect(g.Repost).To(Equal(store.Repost{Mode: store.RepostNotify, Scope: store.RepostScopeChannel, TTL: 24 * time.Hour}))

		g.Posting.Limit = 25
		g.Posting.Quotes = false
		g.SetProvider("bluesky", false)
		g.Repost = store.Repost{Mode: store.RepostStrict, Scope: store.RepostScopeServer, TTL: 72 * time.Hour}

		updated, err := testStore.UpdateGuild(ctx, g)
		Expect(err).NotTo(HaveOccurred())
		Expect(updated.Posting.Limit).To(Equal(25))
		Expect(updated.Posting.Quotes).To(BeFalse())
		Expect(updated.ProviderEnabled("bluesky")).To(BeFalse())
		Expect(updated.Repost).To(Equal(store.Repost{Mode: store.RepostStrict, Scope: store.RepostScopeServer, TTL: 72 * time.Hour}))
	})

	It("rejects out-of-range settings at the database", func() {
		g, err := testStore.CreateGuild(ctx, "g-bounds")
		Expect(err).NotTo(HaveOccurred())

		g.Posting.Limit = 500
		_, err = testStore.UpdateGuild(ctx, g)
		Expect(err).To(MatchError(ContainSubstring("guilds_post_limit_check")))

		g.Posting.Limit = 10
		g.Repost.TTL = time.Second
		_, err = testStore.UpdateGuild(ctx, g)
		Expect(err).To(MatchError(ContainSubstring("guilds_repost_ttl_check")))

		g.Repost.TTL = time.Hour
		g.Repost.Scope = "global"
		_, err = testStore.UpdateGuild(ctx, g)
		Expect(err).To(MatchError(ContainSubstring("guilds_repost_scope_check")))
	})
})

var _ = Describe("Migrations", func() {
	ctx := context.Background()

	var pool *pgxpool.Pool

	BeforeEach(func() {
		admin := testStore.(*Store).pool
		_, err := admin.Exec(ctx, `DROP SCHEMA IF EXISTS mig_test CASCADE; CREATE SCHEMA mig_test`)
		Expect(err).NotTo(HaveOccurred())

		cfg, err := pgxpool.ParseConfig(dsn())
		Expect(err).NotTo(HaveOccurred())
		cfg.ConnConfig.RuntimeParams["search_path"] = "mig_test, public"

		pool, err = pgxpool.NewWithConfig(ctx, cfg)
		Expect(err).NotTo(HaveOccurred())

		DeferCleanup(func() {
			pool.Close()
			_, _ = admin.Exec(ctx, `DROP SCHEMA IF EXISTS mig_test CASCADE`)
		})
	})

	It("builds an empty database, records versions and is a no-op when run again", func() {
		Expect(migrate(ctx, pool)).To(Succeed())
		Expect(migrate(ctx, pool)).To(Succeed())

		rows, err := pool.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
		Expect(err).NotTo(HaveOccurred())
		versions, err := pgx.CollectRows(rows, pgx.RowTo[int])
		Expect(err).NotTo(HaveOccurred())
		Expect(versions).To(Equal([]int{1, 4}))

		_, err = pool.Exec(ctx, `INSERT INTO artworks (url, source_key, created_at, updated_at)
			VALUES ('https://x.com/a/status/1', 'twitter:1', now(), now())`)
		Expect(err).NotTo(HaveOccurred())
	})

	It("migrates existing guilds to channel repost scope and creates the reposts table", func() {
		baseline, err := migrationFiles.ReadFile("migrations/0001_baseline.sql")
		Expect(err).NotTo(HaveOccurred())

		_, err = pool.Exec(ctx, string(baseline))
		Expect(err).NotTo(HaveOccurred())

		_, err = pool.Exec(ctx, `CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`)
		Expect(err).NotTo(HaveOccurred())

		_, err = pool.Exec(ctx, `INSERT INTO schema_migrations (version, name) VALUES
			(1, 'baseline'), (2, 'guild_settings'), (3, 'artwork_source_keys')`)
		Expect(err).NotTo(HaveOccurred())

		_, err = pool.Exec(ctx, `INSERT INTO guilds (id, created_at, updated_at) VALUES ('g-old', now(), now())`)
		Expect(err).NotTo(HaveOccurred())

		Expect(migrate(ctx, pool)).To(Succeed())

		rows, err := pool.Query(ctx, `SELECT version FROM schema_migrations ORDER BY version`)
		Expect(err).NotTo(HaveOccurred())
		versions, err := pgx.CollectRows(rows, pgx.RowTo[int])
		Expect(err).NotTo(HaveOccurred())
		Expect(versions).To(Equal([]int{1, 2, 3, 4}))

		var scope string
		Expect(pool.QueryRow(ctx, `SELECT repost_scope FROM guilds WHERE id = 'g-old'`).Scan(&scope)).To(Succeed())
		Expect(scope).To(Equal("channel"))

		_, err = pool.Exec(ctx, `UPDATE guilds SET repost_scope = 'bad' WHERE id = 'g-old'`)
		Expect(err).To(MatchError(ContainSubstring("guilds_repost_scope_check")))

		_, err = pool.Exec(ctx, `INSERT INTO reposts (guild_id, channel_id, source_key, url, message_id, posted_at, expires_at)
			VALUES ('g-old', 'c1', 'twitter:1', 'https://x.com/a/status/1', 'm1', now(), now() + interval '1 day')`)
		Expect(err).NotTo(HaveOccurred())
	})

	It("refuses a migration whose version is recorded under another name", func() {
		Expect(migrate(ctx, pool)).To(Succeed())

		_, err := pool.Exec(ctx, `UPDATE schema_migrations SET name = 'squashed_away' WHERE version = 1`)
		Expect(err).NotTo(HaveOccurred())

		Expect(migrate(ctx, pool)).To(MatchError(ContainSubstring(`version 1 is already recorded as "squashed_away"`)))
	})
})
