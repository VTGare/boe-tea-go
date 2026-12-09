package store

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type stubBackend struct {
	Store

	mu          sync.Mutex
	guilds      map[string]*Guild
	users       map[string]*User
	artworks    map[int]*Artwork
	sourceIndex map[string]int

	guildErr      error
	guildWriteErr error
	userErr       error
	userWriteErr  error
	artworkErr    error

	guildReads     int
	userReads      int
	artworkReads   int
	sourceKeyReads int
	searches       int
	lastFilter     ArtworkFilter
	lastOpts       []ArtworkSearchOptions

	bookmarkWon bool
	bookmarkErr error

	onGuildRead   func()
	onGuildWrite  func(*Guild)
	onArtworkRead func()
}

func newStubBackend() *stubBackend {
	return &stubBackend{
		guilds:      make(map[string]*Guild),
		users:       make(map[string]*User),
		artworks:    make(map[int]*Artwork),
		sourceIndex: make(map[string]int),
	}
}

func (s *stubBackend) putArtwork(a *Artwork) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.artworks[a.ID] = a
	if a.SourceKey != "" {
		s.sourceIndex[a.SourceKey] = a.ID
	}
}

func (s *stubBackend) Guild(_ context.Context, guildID string) (*Guild, error) {
	s.mu.Lock()
	s.guildReads++
	hook := s.onGuildRead
	err := s.guildErr
	guild, ok := s.guilds[guildID]
	if ok {
		guild = cloneGuild(guild)
	}
	s.mu.Unlock()

	if hook != nil {
		hook()
	}

	if err != nil {
		return nil, err
	}

	if !ok {
		return nil, ErrGuildNotFound
	}

	return guild, nil
}

func (s *stubBackend) CreateGuild(_ context.Context, guildID string) (*Guild, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	guild := DefaultGuild(guildID)
	s.guilds[guildID] = cloneGuild(guild)

	return guild, nil
}

func (s *stubBackend) UpdateGuild(_ context.Context, guild *Guild) (*Guild, error) {
	s.mu.Lock()
	hook := s.onGuildWrite
	err := s.guildWriteErr
	s.guilds[guild.ID] = cloneGuild(guild)
	out := cloneGuild(guild)
	s.mu.Unlock()

	if hook != nil {
		hook(out)
	}

	if err != nil {
		return nil, err
	}

	return out, nil
}

func (s *stubBackend) AddArtChannels(_ context.Context, guildID string, channels []string) (*Guild, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	guild := s.guilds[guildID]
	guild.ArtChannels = append(guild.ArtChannels, channels...)

	return cloneGuild(guild), nil
}

func (s *stubBackend) DeleteArtChannels(_ context.Context, guildID string, _ []string) (*Guild, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return cloneGuild(s.guilds[guildID]), nil
}

func (s *stubBackend) User(_ context.Context, userID string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.userReads++

	if s.userErr != nil {
		return nil, s.userErr
	}

	user, ok := s.users[userID]
	if !ok {
		return nil, ErrUserNotFound
	}

	return cloneUser(user), nil
}

func (s *stubBackend) CreateUser(_ context.Context, userID string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	user := DefaultUser(userID)
	s.users[userID] = cloneUser(user)

	return user, nil
}

func (s *stubBackend) UpdateUser(_ context.Context, user *User) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.users[user.ID] = cloneUser(user)
	if s.userWriteErr != nil {
		return nil, s.userWriteErr
	}

	return cloneUser(user), nil
}

func (s *stubBackend) CreateCrosspostGroup(_ context.Context, userID string, group *Group) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	u := s.users[userID]
	g := *group
	g.Children = slices.Clone(group.Children)
	u.Groups = append(u.Groups, &g)

	return cloneUser(u), nil
}

func (s *stubBackend) CreateCrosspostPair(_ context.Context, userID string, pair *Group) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	u := s.users[userID]
	g := *pair
	g.IsPair = true
	g.Children = slices.Clone(pair.Children)
	u.Groups = append(u.Groups, &g)

	return cloneUser(u), nil
}

func (s *stubBackend) DeleteCrosspostGroup(_ context.Context, userID, group string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	u := s.users[userID]
	u.Groups = slices.DeleteFunc(u.Groups, func(g *Group) bool { return g.Name == group })

	return cloneUser(u), nil
}

func (s *stubBackend) EditCrosspostParent(_ context.Context, userID, group, parent string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	u := s.users[userID]
	for _, g := range u.Groups {
		if g.Name == group {
			g.Parent = parent
		}
	}

	return cloneUser(u), nil
}

func (s *stubBackend) RenameCrosspostGroup(_ context.Context, userID, name, newName string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	u := s.users[userID]
	for _, g := range u.Groups {
		if g.Name == name {
			g.Name = newName
		}
	}

	return cloneUser(u), nil
}

func (s *stubBackend) AddCrosspostChannel(_ context.Context, userID, group, child string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	u := s.users[userID]
	for _, g := range u.Groups {
		if g.Name == group {
			g.Children = append(g.Children, child)
		}
	}

	return cloneUser(u), nil
}

func (s *stubBackend) DeleteCrosspostChannel(_ context.Context, userID, group, child string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	u := s.users[userID]
	for _, g := range u.Groups {
		if g.Name == group {
			g.Children = slices.DeleteFunc(g.Children, func(ch string) bool { return ch == child })
		}
	}

	return cloneUser(u), nil
}

func (s *stubBackend) Artwork(_ context.Context, id int, url string) (*Artwork, error) {
	s.mu.Lock()
	s.artworkReads++
	hook := s.onArtworkRead
	err := s.artworkErr
	artwork, ok := s.artworks[id]
	if ok && url != "" && artwork.URL != url {
		ok = false
	}

	if ok {
		artwork = cloneArtwork(artwork)
	}
	s.mu.Unlock()

	if hook != nil {
		hook()
	}

	if err != nil {
		return nil, err
	}

	if !ok {
		return nil, ErrArtworkNotFound
	}

	return artwork, nil
}

func (s *stubBackend) ArtworkByKey(_ context.Context, key string) (*Artwork, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.sourceKeyReads++

	if s.artworkErr != nil {
		return nil, s.artworkErr
	}

	id, ok := s.sourceIndex[key]
	if !ok {
		return nil, ErrArtworkNotFound
	}

	artwork, ok := s.artworks[id]
	if !ok {
		return nil, ErrArtworkNotFound
	}

	return cloneArtwork(artwork), nil
}

func (s *stubBackend) CreateArtwork(_ context.Context, a *Artwork) (*Artwork, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	created := cloneArtwork(a)
	s.artworks[created.ID] = cloneArtwork(created)
	if created.SourceKey != "" {
		s.sourceIndex[created.SourceKey] = created.ID
	}

	return created, nil
}

func (s *stubBackend) SearchArtworks(_ context.Context, filter ArtworkFilter, opts ...ArtworkSearchOptions) ([]*Artwork, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.searches++
	s.lastFilter = filter
	s.lastOpts = slices.Clone(opts)

	out := make([]*Artwork, 0, len(filter.IDs))
	for _, id := range filter.IDs {
		if artwork, ok := s.artworks[id]; ok {
			out = append(out, cloneArtwork(artwork))
		}
	}

	return out, nil
}

func (s *stubBackend) AddBookmark(_ context.Context, fav *Bookmark) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.bookmarkWon && fav != nil {
		if a, ok := s.artworks[fav.ArtworkID]; ok {
			a.Favorites++
		}
	}

	if s.bookmarkErr != nil {
		return false, s.bookmarkErr
	}

	return s.bookmarkWon, nil
}

func (s *stubBackend) DeleteBookmark(_ context.Context, fav *Bookmark) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.bookmarkWon && fav != nil {
		if a, ok := s.artworks[fav.ArtworkID]; ok && a.Favorites > 0 {
			a.Favorites--
		}
	}

	if s.bookmarkErr != nil {
		return false, s.bookmarkErr
	}

	return s.bookmarkWon, nil
}

var _ = Describe("StatefulStore caching", func() {
	var (
		ctx     = context.Background()
		backend *stubBackend
		cached  Store
	)

	BeforeEach(func() {
		backend = newStubBackend()
		cached = NewStatefulStore(backend)
	})

	It("serves repeated guild reads from cache", func() {
		backend.guilds["g"] = DefaultGuild("g")

		first, err := cached.Guild(ctx, "g")
		Expect(err).NotTo(HaveOccurred())

		second, err := cached.Guild(ctx, "g")
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.guildReads).To(Equal(1))
		Expect(second).NotTo(BeIdenticalTo(first))
		Expect(second).To(Equal(first))
	})

	It("keeps cached guilds separate from caller changes", func() {
		backend.guilds["g"] = DefaultGuild("g")

		read, err := cached.Guild(ctx, "g")
		Expect(err).NotTo(HaveOccurred())

		read.Prefix = "xx!"
		read.ArtChannels = append(read.ArtChannels, "polluted")

		fresh, err := cached.Guild(ctx, "g")
		Expect(err).NotTo(HaveOccurred())
		Expect(fresh.Prefix).To(Equal("bt!"))
		Expect(fresh.ArtChannels).To(BeEmpty())

		written, err := cached.UpdateGuild(ctx, DefaultGuild("g"))
		Expect(err).NotTo(HaveOccurred())

		written.Prefix = "yy!"

		reread, err := cached.Guild(ctx, "g")
		Expect(err).NotTo(HaveOccurred())
		Expect(reread.Prefix).To(Equal("bt!"))
	})

	It("invalidates the cache on writes", func() {
		backend.guilds["g"] = DefaultGuild("g")

		_, err := cached.Guild(ctx, "g")
		Expect(err).NotTo(HaveOccurred())

		updated := DefaultGuild("g")
		updated.Prefix = "zz!"

		_, err = cached.UpdateGuild(ctx, updated)
		Expect(err).NotTo(HaveOccurred())

		reread, err := cached.Guild(ctx, "g")
		Expect(err).NotTo(HaveOccurred())
		Expect(reread.Prefix).To(Equal("zz!"))
		Expect(backend.guildReads).To(Equal(2))
	})

	It("invalidates cached entries even when writes return an error", func() {
		backend.guilds["g"] = DefaultGuild("g")
		backend.users["u"] = DefaultUser("u")
		backend.putArtwork(&Artwork{ID: 5, URL: "https://x/5", Favorites: 1})

		_, err := cached.Guild(ctx, "g")
		Expect(err).NotTo(HaveOccurred())
		_, err = cached.User(ctx, "u")
		Expect(err).NotTo(HaveOccurred())
		_, err = cached.Artwork(ctx, 5, "")
		Expect(err).NotTo(HaveOccurred())

		// Simulate writes that committed in Postgres before returning an error.
		backend.guildWriteErr = errors.New("context canceled")
		g := DefaultGuild("g")
		g.Prefix = "err!"
		_, err = cached.UpdateGuild(ctx, g)
		Expect(err).To(HaveOccurred())

		gotGuild, err := cached.Guild(ctx, "g")
		Expect(err).NotTo(HaveOccurred())
		Expect(gotGuild.Prefix).To(Equal("err!"))
		Expect(backend.guildReads).To(Equal(2))

		backend.userWriteErr = errors.New("context canceled")
		u := DefaultUser("u")
		u.Ignore = true
		_, err = cached.UpdateUser(ctx, u)
		Expect(err).To(HaveOccurred())

		gotUser, err := cached.User(ctx, "u")
		Expect(err).NotTo(HaveOccurred())
		Expect(gotUser.Ignore).To(BeTrue())
		Expect(backend.userReads).To(Equal(2))

		backend.bookmarkWon = true
		backend.bookmarkErr = errors.New("context canceled")
		_, err = cached.AddBookmark(ctx, &Bookmark{UserID: "u", ArtworkID: 5})
		Expect(err).To(HaveOccurred())

		gotArt, err := cached.Artwork(ctx, 5, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(gotArt.Favorites).To(Equal(2))
		Expect(backend.artworkReads).To(Equal(2))

		_, err = cached.DeleteBookmark(ctx, &Bookmark{UserID: "u", ArtworkID: 5})
		Expect(err).To(HaveOccurred())

		gotArt, err = cached.Artwork(ctx, 5, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(gotArt.Favorites).To(Equal(1))
		Expect(backend.artworkReads).To(Equal(3))
	})

	It("does not cache stale state when concurrent writes complete out of order", func() {
		backend.guilds["g"] = DefaultGuild("g")

		firstCommitted := make(chan struct{})
		releaseFirst := make(chan struct{})
		backend.onGuildWrite = func(g *Guild) {
			if g.Prefix == "first!" {
				close(firstCommitted)
				<-releaseFirst
			}
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer GinkgoRecover()

			g1 := DefaultGuild("g")
			g1.Prefix = "first!"
			_, err := cached.UpdateGuild(ctx, g1)
			Expect(err).NotTo(HaveOccurred())
		}()

		<-firstCommitted

		g2 := DefaultGuild("g")
		g2.Prefix = "second!"
		_, err := cached.UpdateGuild(ctx, g2)
		Expect(err).NotTo(HaveOccurred())

		close(releaseFirst)
		wg.Wait()

		got, err := cached.Guild(ctx, "g")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Prefix).To(Equal("second!"))
	})

	It("does not cache lookup failures", func() {
		backend.guildErr = errors.New("boom")

		_, err := cached.Guild(ctx, "g")
		Expect(err).To(HaveOccurred())

		_, err = cached.Guild(ctx, "g")
		Expect(err).To(HaveOccurred())

		Expect(backend.guildReads).To(Equal(2))
	})

	It("drops cached artwork only after successful bookmark changes", func() {
		backend.putArtwork(&Artwork{ID: 1, URL: "https://x/1", SourceKey: "twitter:1", Favorites: 1})
		backend.bookmarkWon = true

		_, err := cached.Artwork(ctx, 1, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.artworkReads).To(Equal(1))

		backend.bookmarkWon = false

		_, err = cached.AddBookmark(ctx, &Bookmark{ArtworkID: 1})
		Expect(err).NotTo(HaveOccurred())

		_, err = cached.Artwork(ctx, 1, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.artworkReads).To(Equal(1))

		backend.bookmarkWon = true

		_, err = cached.DeleteBookmark(ctx, &Bookmark{ArtworkID: 1})
		Expect(err).NotTo(HaveOccurred())

		_, err = cached.Artwork(ctx, 1, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.artworkReads).To(Equal(2))
	})

	It("checks URL on artwork cache hit", func() {
		backend.putArtwork(&Artwork{ID: 1, URL: "https://x/correct"})

		first, err := cached.Artwork(ctx, 1, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(first.URL).To(Equal("https://x/correct"))

		matched, err := cached.Artwork(ctx, 1, "https://x/correct")
		Expect(err).NotTo(HaveOccurred())
		Expect(matched.ID).To(Equal(1))
		Expect(backend.artworkReads).To(Equal(1))

		_, err = cached.Artwork(ctx, 1, "https://x/other")
		Expect(err).To(MatchError(ErrArtworkNotFound))
		Expect(backend.artworkReads).To(Equal(1))
	})

	It("caches ArtworkByKey and invalidates it on bookmark changes", func() {
		backend.putArtwork(&Artwork{ID: 7, URL: "https://x/7", SourceKey: "twitter:7", Favorites: 1})
		backend.bookmarkWon = true

		first, err := cached.ArtworkByKey(ctx, "twitter:7")
		Expect(err).NotTo(HaveOccurred())
		Expect(first.Favorites).To(Equal(1))
		Expect(backend.sourceKeyReads).To(Equal(1))

		second, err := cached.ArtworkByKey(ctx, "twitter:7")
		Expect(err).NotTo(HaveOccurred())
		Expect(second.Favorites).To(Equal(1))
		Expect(backend.sourceKeyReads).To(Equal(1))

		won, err := cached.AddBookmark(ctx, &Bookmark{UserID: "u1", ArtworkID: 7})
		Expect(err).NotTo(HaveOccurred())
		Expect(won).To(BeTrue())

		third, err := cached.ArtworkByKey(ctx, "twitter:7")
		Expect(err).NotTo(HaveOccurred())
		Expect(third.Favorites).To(Equal(2))
		Expect(backend.sourceKeyReads).To(Equal(2))
	})

	It("populates sourceKey cache on CreateArtwork", func() {
		_, err := cached.CreateArtwork(ctx, &Artwork{ID: 9, URL: "https://x/9", SourceKey: "pixiv:9"})
		Expect(err).NotTo(HaveOccurred())

		found, err := cached.ArtworkByKey(ctx, "pixiv:9")
		Expect(err).NotTo(HaveOccurred())
		Expect(found.ID).To(Equal(9))
		Expect(backend.sourceKeyReads).To(Equal(0))
	})

	It("caches users, isolates clones, and refreshes on crosspost mutations", func() {
		u := DefaultUser("u1")
		u.Groups = []*Group{{Name: "art", Parent: "p1", Children: []string{"c1"}}}
		backend.users["u1"] = u

		first, err := cached.User(ctx, "u1")
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.userReads).To(Equal(1))

		first.DM = false
		first.Groups[0].Name = "mutated"
		first.Groups[0].Children[0] = "mutated-child"

		second, err := cached.User(ctx, "u1")
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.userReads).To(Equal(1))
		Expect(second.DM).To(BeTrue())
		Expect(second.Groups[0].Name).To(Equal("art"))
		Expect(second.Groups[0].Children).To(Equal([]string{"c1"}))

		_, err = cached.CreateCrosspostGroup(ctx, "u1", &Group{Name: "g2", Parent: "p2", Children: []string{"c2"}})
		Expect(err).NotTo(HaveOccurred())

		_, err = cached.CreateCrosspostPair(ctx, "u1", &Group{Name: "pair", Children: []string{"a", "b"}})
		Expect(err).NotTo(HaveOccurred())

		_, err = cached.EditCrosspostParent(ctx, "u1", "g2", "p3")
		Expect(err).NotTo(HaveOccurred())

		_, err = cached.RenameCrosspostGroup(ctx, "u1", "g2", "g2r")
		Expect(err).NotTo(HaveOccurred())

		_, err = cached.AddCrosspostChannel(ctx, "u1", "g2r", "c3")
		Expect(err).NotTo(HaveOccurred())

		_, err = cached.DeleteCrosspostChannel(ctx, "u1", "g2r", "c2")
		Expect(err).NotTo(HaveOccurred())

		_, err = cached.DeleteCrosspostGroup(ctx, "u1", "pair")
		Expect(err).NotTo(HaveOccurred())

		after, err := cached.User(ctx, "u1")
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.userReads).To(Equal(2))
		Expect(after.Groups).To(HaveLen(2))

		g2r, ok := after.FindGroupByName("g2r")
		Expect(ok).To(BeTrue())
		Expect(g2r.Parent).To(Equal("p3"))
		Expect(g2r.Children).To(Equal([]string{"c3"}))

		_, ok = after.FindGroupByName("pair")
		Expect(ok).To(BeFalse())

		after.Ignore = true
		_, err = cached.UpdateUser(ctx, after)
		Expect(err).NotTo(HaveOccurred())

		reread, err := cached.User(ctx, "u1")
		Expect(err).NotTo(HaveOccurred())
		Expect(reread.Ignore).To(BeTrue())
		Expect(backend.userReads).To(Equal(3))
	})

	It("does not cache stale guild data when a write finishes during a read miss", func() {
		backend.guilds["g"] = DefaultGuild("g")

		readEntered := make(chan struct{})
		releaseRead := make(chan struct{})
		backend.onGuildRead = func() {
			close(readEntered)
			<-releaseRead
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer GinkgoRecover()

			_, err := cached.Guild(ctx, "g")
			Expect(err).NotTo(HaveOccurred())
		}()

		<-readEntered
		backend.mu.Lock()
		backend.onGuildRead = nil
		backend.mu.Unlock()

		updated := DefaultGuild("g")
		updated.Prefix = "new!"
		_, err := cached.UpdateGuild(ctx, updated)
		Expect(err).NotTo(HaveOccurred())

		close(releaseRead)
		wg.Wait()

		got, err := cached.Guild(ctx, "g")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Prefix).To(Equal("new!"))
	})

	It("does not cache stale artwork data when a bookmark change finishes during a read miss", func() {
		backend.putArtwork(&Artwork{ID: 1, URL: "https://x/1", Favorites: 1})
		backend.bookmarkWon = true

		readEntered := make(chan struct{})
		releaseRead := make(chan struct{})
		backend.onArtworkRead = func() {
			close(readEntered)
			<-releaseRead
		}

		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer GinkgoRecover()

			_, err := cached.Artwork(ctx, 1, "")
			Expect(err).NotTo(HaveOccurred())
		}()

		<-readEntered
		backend.mu.Lock()
		backend.onArtworkRead = nil
		backend.mu.Unlock()

		won, err := cached.AddBookmark(ctx, &Bookmark{UserID: "u1", ArtworkID: 1})
		Expect(err).NotTo(HaveOccurred())
		Expect(won).To(BeTrue())

		close(releaseRead)
		wg.Wait()

		got, err := cached.Artwork(ctx, 1, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(got.Favorites).To(Equal(2))
	})
})

var _ = Describe("StatefulStore artwork search", func() {
	var (
		ctx     = context.Background()
		backend *stubBackend
		cached  Store
	)

	BeforeEach(func() {
		now := time.Now().UTC()
		backend = newStubBackend()
		backend.putArtwork(&Artwork{ID: 1, Title: "a", Favorites: 1, Images: []string{"1.png"}, CreatedAt: now.Add(-3 * time.Hour)})
		backend.putArtwork(&Artwork{ID: 2, Title: "b", Favorites: 3, Images: []string{"2.png"}, CreatedAt: now.Add(-2 * time.Hour)})
		backend.putArtwork(&Artwork{ID: 3, Title: "c", Favorites: 2, Images: []string{"3.png"}, CreatedAt: now.Add(-1 * time.Hour)})
		backend.putArtwork(&Artwork{ID: 4, Title: "d", Favorites: 2, Images: []string{"4.png"}, CreatedAt: now.Add(-1 * time.Hour)})

		cached = NewStatefulStore(backend)
	})

	It("fetches only missing artworks and leaves the filter alone", func() {
		_, err := cached.Artwork(ctx, 1, "")
		Expect(err).NotTo(HaveOccurred())

		filter := ArtworkFilter{IDs: []int{1, 2, 3, 2}}

		results, err := cached.SearchArtworks(ctx, filter, ArtworkSearchOptions{Sort: ByPopularity, Order: Descending, Limit: 10})
		Expect(err).NotTo(HaveOccurred())
		Expect(filter.IDs).To(Equal([]int{1, 2, 3, 2}))
		Expect(backend.lastFilter.IDs).To(Equal([]int{2, 3}))
		Expect(results).To(HaveLen(3))
		Expect(results[0].ID).To(Equal(2))
		Expect(results[1].ID).To(Equal(3))
		Expect(results[2].ID).To(Equal(1))
	})

	It("paginates partial cache hits without forwarding Skip/Limit to the miss query", func() {
		_, err := cached.Artwork(ctx, 2, "")
		Expect(err).NotTo(HaveOccurred())

		results, err := cached.SearchArtworks(ctx, ArtworkFilter{IDs: []int{1, 2, 3, 4}}, ArtworkSearchOptions{
			Sort:  ByPopularity,
			Order: Descending,
			Skip:  1,
			Limit: 2,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.lastFilter.IDs).To(Equal([]int{1, 3, 4}))
		Expect(backend.lastOpts).To(HaveLen(1))
		Expect(backend.lastOpts[0].Skip).To(Equal(int64(0)))
		Expect(backend.lastOpts[0].Limit).To(Equal(int64(3)))

		// Sorted order: ID 2 (fav 3), ID 4 (fav 2), ID 3 (fav 2), ID 1 (fav 1).
		Expect(results).To(HaveLen(2))
		Expect(results[0].ID).To(Equal(4))
		Expect(results[1].ID).To(Equal(3))
	})

	It("paginates full cache hits and breaks ties by ID", func() {
		for _, id := range []int{1, 2, 3, 4} {
			_, err := cached.Artwork(ctx, id, "")
			Expect(err).NotTo(HaveOccurred())
		}

		page1, err := cached.SearchArtworks(ctx, ArtworkFilter{IDs: []int{1, 2, 3, 4}}, ArtworkSearchOptions{
			Sort:  ByTime,
			Order: Descending,
			Limit: 2,
			Skip:  0,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.searches).To(Equal(0))
		Expect(page1).To(HaveLen(2))
		Expect(page1[0].ID).To(Equal(4))
		Expect(page1[1].ID).To(Equal(3))

		page2, err := cached.SearchArtworks(ctx, ArtworkFilter{IDs: []int{1, 2, 3, 4}}, ArtworkSearchOptions{
			Sort:  ByTime,
			Order: Descending,
			Limit: 2,
			Skip:  2,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(page2).To(HaveLen(2))
		Expect(page2[0].ID).To(Equal(2))
		Expect(page2[1].ID).To(Equal(1))

		empty, err := cached.SearchArtworks(ctx, ArtworkFilter{IDs: []int{1, 2, 3, 4}}, ArtworkSearchOptions{
			Sort:  ByTime,
			Order: Descending,
			Limit: 2,
			Skip:  10,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(empty).To(BeEmpty())
	})

	It("passes non-pure-ID filters straight through", func() {
		_, err := cached.Artwork(ctx, 1, "")
		Expect(err).NotTo(HaveOccurred())

		_, err = cached.SearchArtworks(ctx, ArtworkFilter{})
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.searches).To(Equal(1))

		_, err = cached.SearchArtworks(ctx, ArtworkFilter{IDs: []int{1}, Time: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.searches).To(Equal(2))

		_, err = cached.SearchArtworks(ctx, ArtworkFilter{IDs: []int{1}, Query: "a"})
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.searches).To(Equal(3))
	})

	It("returns an empty slice when Limit is zero", func() {
		results, err := cached.SearchArtworks(ctx, ArtworkFilter{IDs: []int{1, 2}}, ArtworkSearchOptions{Limit: 0})
		Expect(err).NotTo(HaveOccurred())
		Expect(results).NotTo(BeNil())
		Expect(results).To(BeEmpty())
		Expect(backend.searches).To(Equal(0))
	})

	It("delegates negative Limit or Skip to the backend", func() {
		_, err := cached.SearchArtworks(ctx, ArtworkFilter{IDs: []int{1}}, ArtworkSearchOptions{Limit: -1})
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.searches).To(Equal(1))
		Expect(backend.lastOpts).To(HaveLen(1))
		Expect(backend.lastOpts[0].Limit).To(Equal(int64(-1)))

		_, err = cached.SearchArtworks(ctx, ArtworkFilter{IDs: []int{1}}, ArtworkSearchOptions{Limit: 10, Skip: -2})
		Expect(err).NotTo(HaveOccurred())
		Expect(backend.searches).To(Equal(2))
		Expect(backend.lastOpts).To(HaveLen(1))
		Expect(backend.lastOpts[0].Skip).To(Equal(int64(-2)))
	})

	It("returns clones from SearchArtworks so callers cannot mutate cached entries", func() {
		results, err := cached.SearchArtworks(ctx, ArtworkFilter{IDs: []int{1}})
		Expect(err).NotTo(HaveOccurred())
		Expect(results).To(HaveLen(1))

		results[0].Title = "mutated"
		results[0].Images[0] = "mutated.png"

		again, err := cached.Artwork(ctx, 1, "")
		Expect(err).NotTo(HaveOccurred())
		Expect(again.Title).To(Equal("a"))
		Expect(again.Images).To(Equal([]string{"1.png"}))
	})
})
