package post

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/artworks/twitter"
	"github.com/VTGare/boe-tea-go/internal/cache"
	"github.com/VTGare/boe-tea-go/internal/sender"
	"github.com/VTGare/boe-tea-go/repost"
	"github.com/VTGare/boe-tea-go/store"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"go.uber.org/zap"
)

func TestPost(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Post Suite")
}

type stubArtwork struct {
	id          string
	images      int
	files       []*discord.File
	imageFiles  []*discord.File
	renderErr   error
	renderPanic any
}

func (*stubArtwork) StoreArtwork() *store.Artwork {
	return &store.Artwork{}
}

func (s *stubArtwork) Render(_ context.Context) (artworks.Rendered, error) {
	if s.renderPanic != nil {
		panic(s.renderPanic)
	}

	if s.renderErr != nil {
		return artworks.Rendered{}, s.renderErr
	}

	rendered := artworks.Rendered{
		Title: "Art " + s.id,
		URL:   "https://example.com/" + s.id,
		Files: s.files,
	}

	count := max(s.images, len(s.imageFiles))
	for i := range count {
		img := artworks.RenderedImage{
			Preview: "https://example.com/img.png",
		}
		if i < len(s.imageFiles) {
			img.File = s.imageFiles[i]
		}

		rendered.Images = append(rendered.Images, img)
	}

	return rendered, nil
}

func (s *stubArtwork) ID() string {
	return s.id
}

func (s *stubArtwork) URL() string {
	return "https://example.com/" + s.id
}

func (s *stubArtwork) Len() int {
	return max(s.images, len(s.imageFiles))
}

type stubProvider struct {
	mu     sync.Mutex
	info   artworks.Info
	ids    map[string]string
	arts   map[string]*stubArtwork
	fail   map[string]error
	delays map[string]time.Duration
	delay  time.Duration
	onFind func(ctx context.Context, id string) error
	calls  []string
}

func (p *stubProvider) Match(url string) (string, bool) {
	id, ok := p.ids[url]

	return id, ok
}

func (p *stubProvider) Find(ctx context.Context, id string) (artworks.Artwork, error) {
	p.mu.Lock()
	p.calls = append(p.calls, id)
	onFind := p.onFind
	p.mu.Unlock()

	if onFind != nil {
		if err := onFind(ctx, id); err != nil {
			return nil, err
		}
	}

	if p.delay > 0 {
		time.Sleep(p.delay)
	}

	if d, ok := p.delays[id]; ok {
		time.Sleep(d)
	}

	if err, ok := p.fail[id]; ok {
		return nil, err
	}

	if art, ok := p.arts[id]; ok {
		return art, nil
	}

	return nil, errors.New("stub artwork not found")
}

func (p *stubProvider) Info() artworks.Info {
	if p.info.Key != "" {
		return p.info
	}

	return artworks.Info{Key: "stub", Label: "Stub"}
}

type twitterStubProvider struct {
	art *twitter.Artwork
}

func (*twitterStubProvider) Match(string) (string, bool) {
	return "tweet", true
}

func (p *twitterStubProvider) Find(context.Context, string) (artworks.Artwork, error) {
	return p.art, nil
}

func (*twitterStubProvider) Info() artworks.Info {
	return artworks.Info{Key: "twitter", Label: "Twitter"}
}

func (p *stubProvider) findCalls() []string {
	p.mu.Lock()
	defer p.mu.Unlock()

	return append([]string(nil), p.calls...)
}

type stubGuilds struct {
	mu    sync.Mutex
	guild *store.Guild
	byID  map[string]*store.Guild
	err   error
	calls int
}

func (s *stubGuilds) Guild(_ context.Context, id string) (*store.Guild, error) {
	s.mu.Lock()
	s.calls++
	g := s.guild
	if found, ok := s.byID[id]; ok {
		g = found
	}
	s.mu.Unlock()

	return g, s.err
}

func (s *stubGuilds) guildCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.calls
}

type deletedChannel struct {
	user    string
	group   string
	channel string
}

type stubUsers struct {
	mu        sync.Mutex
	user      *store.User
	err       error
	userCalls int
	deleted   []deletedChannel
}

func (s *stubUsers) User(context.Context, string) (*store.User, error) {
	s.mu.Lock()
	s.userCalls++
	s.mu.Unlock()

	return s.user, s.err
}

func (s *stubUsers) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.userCalls
}

func (s *stubUsers) DeleteCrosspostChannel(_ context.Context, userID, group, channel string) (*store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.deleted = append(s.deleted, deletedChannel{user: userID, group: group, channel: channel})

	return s.user, nil
}

func (s *stubUsers) deletions() []deletedChannel {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]deletedChannel(nil), s.deleted...)
}

type fakeReposts struct {
	*repost.Memory

	mu       sync.Mutex
	recorded []repost.Record
	findErr  error
	raceHit  *repost.Record
}

func newFakeReposts() *fakeReposts {
	return &fakeReposts{Memory: repost.NewMemory()}
}

func (f *fakeReposts) Find(ctx context.Context, q repost.Lookup) (*repost.Record, error) {
	f.mu.Lock()
	findErr := f.findErr
	f.mu.Unlock()

	if findErr != nil {
		return nil, findErr
	}

	return f.Memory.Find(ctx, q)
}

func (f *fakeReposts) Record(ctx context.Context, r repost.Record, scope repost.Scope, ttl time.Duration) (*repost.Record, bool, error) {
	f.mu.Lock()
	raceHit := f.raceHit
	f.mu.Unlock()

	if raceHit != nil {
		return raceHit, false, nil
	}

	existing, ok, err := f.Memory.Record(ctx, r, scope, ttl)
	if ok {
		f.mu.Lock()
		f.recorded = append(f.recorded, r)
		f.mu.Unlock()
	}

	return existing, ok, err
}

func (f *fakeReposts) seed(r repost.Record) {
	_, _, _ = f.Memory.Record(context.Background(), r, repost.ScopeChannel, time.Hour)
}

func (f *fakeReposts) created() []repost.Record {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]repost.Record(nil), f.recorded...)
}

type testDeps struct {
	guilds   *stubGuilds
	users    *stubUsers
	reposts  *fakeReposts
	artCache *cache.TTL[string, artworks.Artwork]
	fake     *sender.FakeSender

	mu          sync.Mutex
	recorded    []string
	match       func(string) (string, artworks.Provider)
	randomQuote func(bool) string
}

func newTestPoster() (*Poster, *testDeps) {
	deps := &testDeps{
		guilds: &stubGuilds{guild: &store.Guild{
			ID:      testGuildID.String(),
			Posting: store.Posting{Limit: 10},
			Repost:  store.Repost{Mode: store.RepostNotify, Scope: store.RepostScopeChannel, TTL: time.Hour},
		}},
		users:       &stubUsers{user: &store.User{ID: testAuthorID.String()}},
		reposts:     newFakeReposts(),
		artCache:    cache.NewTTL[string, artworks.Artwork](5*time.Minute, 1024),
		fake:        sender.NewFake(),
		randomQuote: func(bool) string { return "" },
	}

	poster := NewPoster(Deps{
		Guilds:       deps.guilds,
		Users:        deps.users,
		Match:        func(url string) (string, artworks.Provider) { return deps.matchURL(url) },
		Reposts:      deps.reposts,
		ArtworkCache: deps.artCache,
		Sender:       deps.fake,
		Log:          zap.NewNop().Sugar(),
		RandomQuote:  func(nsfw bool) string { return deps.randomQuote(nsfw) },
		RecordArtwork: func(provider artworks.Provider) {
			deps.mu.Lock()
			defer deps.mu.Unlock()

			deps.recorded = append(deps.recorded, fmt.Sprintf("%T", provider))
		},
	})

	return poster, deps
}

func (d *testDeps) matchURL(url string) (string, artworks.Provider) {
	if d.match == nil {
		return "", nil
	}

	return d.match(url)
}

func matchProvider(provider artworks.Provider) func(string) (string, artworks.Provider) {
	return func(url string) (string, artworks.Provider) {
		if id, ok := provider.Match(url); ok {
			return id, provider
		}

		return "", nil
	}
}

func newTestRun(urls ...string) Post {
	return Post{
		GuildID:    testGuildID,
		ChannelID:  testChannelID,
		MessageID:  testMessageID,
		AuthorID:   testAuthorID,
		AuthorName: "tester",
		URLs:       urls,
		Skip:       SkipFilter{Indices: make(map[int]struct{})},
	}
}

func testItems(arts ...artworks.Artwork) []fetchedItem {
	items := make([]fetchedItem, 0, len(arts))
	for _, art := range arts {
		items = append(items, fetchedItem{artwork: art})
	}

	return items
}

const (
	testGuildID   snowflake.ID = 101
	testChannelID snowflake.ID = 201
	testMessageID snowflake.ID = 301
	testAuthorID  snowflake.ID = 401

	crossGuildID snowflake.ID = 102
	crossChannel snowflake.ID = 202
	pairChannel  snowflake.ID = 203
)

func crosspostGroup(children ...snowflake.ID) *store.Group {
	group := &store.Group{Name: "g", Parent: testChannelID.String()}
	for _, child := range children {
		group.Children = append(group.Children, child.String())
	}

	return group
}
