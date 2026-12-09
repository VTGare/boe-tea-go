package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/internal/cache"
	"github.com/VTGare/boe-tea-go/internal/sender"
	"github.com/VTGare/boe-tea-go/post"
	"github.com/VTGare/boe-tea-go/repost"
	"github.com/VTGare/boe-tea-go/store"
	"github.com/VTGare/gumi/v2"
	"github.com/VTGare/gumi/v2/gumitest"
	"github.com/VTGare/gumi/v2/middleware"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"go.uber.org/zap"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type handlerTestStore struct {
	store.Store

	mu             sync.Mutex
	guilds         map[string]*store.Guild
	users          map[string]*store.User
	artworksByKey  map[string]*store.Artwork
	artworksByURL  map[string]*store.Artwork
	nextArtworkID  int
	guildCalls     int
	userCalls      int
	deletedArtCh   map[string][]string
	addedBookmarks []*store.Bookmark
	deletedFavs    []*store.Bookmark
	createdArts    []*store.Artwork
}

func newHandlerTestStore() *handlerTestStore {
	return &handlerTestStore{
		guilds:        make(map[string]*store.Guild),
		users:         make(map[string]*store.User),
		artworksByKey: make(map[string]*store.Artwork),
		artworksByURL: make(map[string]*store.Artwork),
		deletedArtCh:  make(map[string][]string),
		nextArtworkID: 1,
	}
}

func (s *handlerTestStore) Guild(_ context.Context, id string) (*store.Guild, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.guildCalls++

	g, ok := s.guilds[id]
	if !ok {
		return nil, store.ErrGuildNotFound
	}

	return g, nil
}

func (s *handlerTestStore) CreateGuild(_ context.Context, id string) (*store.Guild, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.guildCalls++
	g := store.DefaultGuild(id)
	s.guilds[id] = g

	return g, nil
}

func (s *handlerTestStore) DeleteArtChannels(_ context.Context, guildID string, channels []string) (*store.Guild, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.deletedArtCh[guildID] = append(s.deletedArtCh[guildID], channels...)

	g, ok := s.guilds[guildID]
	if !ok {
		return nil, store.ErrGuildNotFound
	}

	g.ArtChannels = slices.DeleteFunc(g.ArtChannels, func(ch string) bool {
		return slices.Contains(channels, ch)
	})

	return g, nil
}

func (s *handlerTestStore) User(_ context.Context, id string) (*store.User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.userCalls++

	u, ok := s.users[id]
	if !ok {
		return nil, store.ErrUserNotFound
	}

	return u, nil
}

func (s *handlerTestStore) ArtworkByKey(_ context.Context, key string) (*store.Artwork, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	art, ok := s.artworksByKey[key]
	if !ok {
		return nil, store.ErrArtworkNotFound
	}

	return art, nil
}

func (s *handlerTestStore) Artwork(_ context.Context, _ int, url string) (*store.Artwork, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	art, ok := s.artworksByURL[url]
	if !ok {
		return nil, store.ErrArtworkNotFound
	}

	return art, nil
}

func (s *handlerTestStore) CreateArtwork(_ context.Context, art *store.Artwork) (*store.Artwork, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cp := *art
	if cp.ID == 0 {
		cp.ID = s.nextArtworkID
		s.nextArtworkID++
	}

	if cp.SourceKey != "" {
		s.artworksByKey[cp.SourceKey] = &cp
	}

	if cp.URL != "" {
		s.artworksByURL[cp.URL] = &cp
	}

	s.createdArts = append(s.createdArts, &cp)

	return &cp, nil
}

func (s *handlerTestStore) AddBookmark(_ context.Context, fav *store.Bookmark) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.addedBookmarks = append(s.addedBookmarks, fav)

	return true, nil
}

func (s *handlerTestStore) DeleteBookmark(_ context.Context, fav *store.Bookmark) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.deletedFavs = append(s.deletedFavs, fav)

	return true, nil
}

type countingProvider struct {
	art       *reactionStubArtwork
	findCalls int
}

func (p *countingProvider) Match(raw string) (string, bool) {
	if raw == p.art.url {
		return p.art.id, true
	}

	return "", false
}

func (p *countingProvider) Find(context.Context, string) (artworks.Artwork, error) {
	p.findCalls++

	return p.art, nil
}

func (*countingProvider) Info() artworks.Info {
	return artworks.Info{Key: "stub", Label: "Stub"}
}

func restStatusErr(code int) error {
	return &rest.Error{Response: &http.Response{StatusCode: code}}
}

var _ = Describe("OnMessage URL pre-matching", func() {
	It("returns without hitting store or poster when no URL matches a provider", func() {
		st := newHandlerTestStore()
		fake := sender.NewFake()
		prov := &countingProvider{art: &reactionStubArtwork{id: "1", url: "https://example.com/art/1"}}

		b := &bot.Bot{
			Context:          context.Background(),
			Log:              zap.NewNop().Sugar(),
			Store:            st,
			Reposts:          repost.NewMemory(),
			EmbedCache:       cache.NewEmbedCache(),
			ArtworkCache:     cache.NewTTL[string, artworks.Artwork](5*time.Minute, 64),
			Sender:           fake,
			ArtworkProviders: []artworks.Provider{prov},
		}

		guildID := snowflake.ID(100)
		OnMessage(b)(&events.MessageCreate{
			GenericMessage: &events.GenericMessage{
				ChannelID: snowflake.ID(200),
				MessageID: snowflake.ID(300),
				GuildID:   &guildID,
				Message: discord.Message{
					ID:        snowflake.ID(300),
					ChannelID: snowflake.ID(200),
					GuildID:   &guildID,
					Content:   "check out https://www.youtube.com/watch?v=dQw4w9WgXcQ",
				},
			},
		})

		Expect(st.guildCalls).To(Equal(0))
		Expect(prov.findCalls).To(Equal(0))
		Expect(fake.Complex).To(BeEmpty())
	})
})

var _ = Describe("Delete embed and message removal", func() {
	const (
		guildID     snowflake.ID = 100
		channelID   snowflake.ID = 200
		crossChanID snowflake.ID = 201
		parentID    snowflake.ID = 300
		child1ID    snowflake.ID = 301
		child2ID    snowflake.ID = 302
		crossMsgID  snowflake.ID = 303
		authorID    snowflake.ID = 400
	)

	var (
		ctx     context.Context
		reposts *repost.Memory
		fake    *sender.FakeSender
		b       *bot.Bot
	)

	BeforeEach(func() {
		ctx = context.Background()
		reposts = repost.NewMemory()
		fake = sender.NewFake()
		b = &bot.Bot{
			Context:    ctx,
			Log:        zap.NewNop().Sugar(),
			Reposts:    reposts,
			EmbedCache: cache.NewEmbedCache(),
			Sender:     fake,
		}
	})

	recordRepost := func(chID, msgID, key string) {
		_, ok, err := reposts.Record(ctx, repost.Record{
			GuildID:   guildID.String(),
			ChannelID: chID,
			SourceKey: key,
			MessageID: msgID,
		}, repost.ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())
	}

	findRepost := func(chID, key string) (*repost.Record, error) {
		return reposts.Find(ctx, repost.Lookup{
			GuildID:   guildID.String(),
			ChannelID: chID,
			SourceKey: key,
			Scope:     repost.ScopeChannel,
			TTL:       time.Hour,
		})
	}

	sendDeleteReaction := func(chID, msgID snowflake.ID) {
		disgoClient, _ := gumitest.NewClient()
		gid := guildID
		emoji := "❌"

		OnReactionAdd(b)(&events.MessageReactionAdd{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       authorID,
				ChannelID:    chID,
				MessageID:    msgID,
				GuildID:      &gid,
				Emoji:        discord.PartialEmoji{Name: &emoji},
			},
		})
	}

	It("deletes parent, all children individually, reposts, and cache when parent delete succeeds", func() {
		recordRepost(channelID.String(), parentID.String(), "stub:parent")
		recordRepost(channelID.String(), child1ID.String(), "stub:c1")
		recordRepost(channelID.String(), child2ID.String(), "stub:c2")
		recordRepost(crossChanID.String(), crossMsgID.String(), "stub:c3")

		children := []*cache.MessageInfo{
			{ChannelID: channelID.String(), MessageID: child1ID.String()},
			{ChannelID: channelID.String(), MessageID: child2ID.String()},
			{ChannelID: crossChanID.String(), MessageID: crossMsgID.String()},
		}
		post.CacheResult(b.EmbedCache, authorID, channelID, parentID, children)

		sendDeleteReaction(channelID, parentID)

		Expect(fake.Deleted).To(Equal([]sender.DeletedMessage{
			{ChannelID: channelID, MessageID: parentID},
			{ChannelID: channelID, MessageID: child1ID},
			{ChannelID: channelID, MessageID: child2ID},
			{ChannelID: crossChanID, MessageID: crossMsgID},
		}))

		_, ok := b.EmbedCache.Get(channelID.String(), parentID.String())
		Expect(ok).To(BeFalse())
		_, ok = b.EmbedCache.Get(channelID.String(), child1ID.String())
		Expect(ok).To(BeFalse())
		_, ok = b.EmbedCache.Get(channelID.String(), child2ID.String())
		Expect(ok).To(BeFalse())
		_, ok = b.EmbedCache.Get(crossChanID.String(), crossMsgID.String())
		Expect(ok).To(BeFalse())

		_, err := findRepost(channelID.String(), "stub:parent")
		Expect(err).To(MatchError(repost.ErrNotFound))
		_, err = findRepost(channelID.String(), "stub:c1")
		Expect(err).To(MatchError(repost.ErrNotFound))
		_, err = findRepost(channelID.String(), "stub:c2")
		Expect(err).To(MatchError(repost.ErrNotFound))
		_, err = findRepost(crossChanID.String(), "stub:c3")
		Expect(err).To(MatchError(repost.ErrNotFound))
	})

	It("deletes all children and keeps parent repost when parent delete returns 403", func() {
		fake.DeleteErrByMsg = make(map[snowflake.ID]error)
		fake.DeleteErrByMsg[parentID] = restStatusErr(http.StatusForbidden)

		recordRepost(channelID.String(), parentID.String(), "stub:parent")
		recordRepost(channelID.String(), child1ID.String(), "stub:c1")
		recordRepost(crossChanID.String(), crossMsgID.String(), "stub:c2")

		children := []*cache.MessageInfo{
			{ChannelID: channelID.String(), MessageID: child1ID.String()},
			{ChannelID: crossChanID.String(), MessageID: crossMsgID.String()},
		}
		post.CacheResult(b.EmbedCache, authorID, channelID, parentID, children)

		sendDeleteReaction(channelID, parentID)

		Expect(fake.Deleted).To(Equal([]sender.DeletedMessage{
			{ChannelID: channelID, MessageID: parentID},
			{ChannelID: channelID, MessageID: child1ID},
			{ChannelID: crossChanID, MessageID: crossMsgID},
		}))

		// All children deleted: cache entries are cleared, including parent.
		_, ok := b.EmbedCache.Get(channelID.String(), parentID.String())
		Expect(ok).To(BeFalse())
		_, ok = b.EmbedCache.Get(channelID.String(), child1ID.String())
		Expect(ok).To(BeFalse())
		_, ok = b.EmbedCache.Get(crossChanID.String(), crossMsgID.String())
		Expect(ok).To(BeFalse())

		// Parent's repost stays because the user's message is still in chat.
		found, err := findRepost(channelID.String(), "stub:parent")
		Expect(err).NotTo(HaveOccurred())
		Expect(found.MessageID).To(Equal(parentID.String()))

		// Children's reposts are cleaned.
		_, err = findRepost(channelID.String(), "stub:c1")
		Expect(err).To(MatchError(repost.ErrNotFound))
		_, err = findRepost(crossChanID.String(), "stub:c2")
		Expect(err).To(MatchError(repost.ErrNotFound))
	})

	It("keeps failed child in cache and reposts while cleaning up 404 children on X", func() {
		fake.DeleteErrByMsg = make(map[snowflake.ID]error)
		fake.DeleteErrByMsg[parentID] = restStatusErr(http.StatusForbidden)
		fake.DeleteErrByMsg[child1ID] = restStatusErr(http.StatusInternalServerError)
		fake.DeleteErrByMsg[child2ID] = restStatusErr(http.StatusNotFound)

		recordRepost(channelID.String(), parentID.String(), "stub:parent")
		recordRepost(channelID.String(), child1ID.String(), "stub:c1")
		recordRepost(channelID.String(), child2ID.String(), "stub:c2")

		children := []*cache.MessageInfo{
			{ChannelID: channelID.String(), MessageID: child1ID.String()},
			{ChannelID: channelID.String(), MessageID: child2ID.String()},
		}
		post.CacheResult(b.EmbedCache, authorID, channelID, parentID, children)

		sendDeleteReaction(channelID, parentID)

		// Parent stays cached with only the remaining failed child for retry.
		cachedParent, ok := b.EmbedCache.Get(channelID.String(), parentID.String())
		Expect(ok).To(BeTrue())
		Expect(cachedParent.Children).To(HaveLen(1))
		Expect(cachedParent.Children[0].MessageID).To(Equal(child1ID.String()))

		// Failed child stays in cache and reposts.
		_, ok = b.EmbedCache.Get(channelID.String(), child1ID.String())
		Expect(ok).To(BeTrue())
		found, err := findRepost(channelID.String(), "stub:c1")
		Expect(err).NotTo(HaveOccurred())
		Expect(found.MessageID).To(Equal(child1ID.String()))

		// 404 child is cleaned from cache and reposts.
		_, ok = b.EmbedCache.Get(channelID.String(), child2ID.String())
		Expect(ok).To(BeFalse())
		_, err = findRepost(channelID.String(), "stub:c2")
		Expect(err).To(MatchError(repost.ErrNotFound))
	})

	It("handles 500 and 404 when X-deleting a single child embed directly", func() {
		fake.DeleteErrByMsg = make(map[snowflake.ID]error)
		fake.DeleteErrByMsg[child1ID] = restStatusErr(http.StatusInternalServerError)
		fake.DeleteErrByMsg[child2ID] = restStatusErr(http.StatusNotFound)

		recordRepost(channelID.String(), child1ID.String(), "stub:c1")
		recordRepost(channelID.String(), child2ID.String(), "stub:c2")

		b.EmbedCache.Set(authorID.String(), channelID.String(), child1ID.String(), false)
		b.EmbedCache.Set(authorID.String(), channelID.String(), child2ID.String(), false)

		sendDeleteReaction(channelID, child1ID)
		_, ok := b.EmbedCache.Get(channelID.String(), child1ID.String())
		Expect(ok).To(BeTrue())
		_, err := findRepost(channelID.String(), "stub:c1")
		Expect(err).NotTo(HaveOccurred())

		sendDeleteReaction(channelID, child2ID)
		_, ok = b.EmbedCache.Get(channelID.String(), child2ID.String())
		Expect(ok).To(BeFalse())
		_, err = findRepost(channelID.String(), "stub:c2")
		Expect(err).To(MatchError(repost.ErrNotFound))
	})

	It("keeps failed children in cache and reposts on OnMessageRemove while cleaning 404 children", func() {
		fake.DeleteErrByMsg = make(map[snowflake.ID]error)
		fake.DeleteErrByMsg[child1ID] = restStatusErr(http.StatusInternalServerError)
		fake.DeleteErrByMsg[child2ID] = restStatusErr(http.StatusNotFound)

		recordRepost(channelID.String(), parentID.String(), "stub:parent")
		recordRepost(channelID.String(), child1ID.String(), "stub:c1")
		recordRepost(channelID.String(), child2ID.String(), "stub:c2")

		children := []*cache.MessageInfo{
			{ChannelID: channelID.String(), MessageID: child1ID.String()},
			{ChannelID: channelID.String(), MessageID: child2ID.String()},
		}
		post.CacheResult(b.EmbedCache, authorID, channelID, parentID, children)

		OnMessageRemove(b)(&events.MessageDelete{
			GenericMessage: &events.GenericMessage{
				ChannelID: channelID,
				MessageID: parentID,
			},
		})

		_, ok := b.EmbedCache.Get(channelID.String(), child1ID.String())
		Expect(ok).To(BeTrue())
		_, err := findRepost(channelID.String(), "stub:c1")
		Expect(err).NotTo(HaveOccurred())

		_, ok = b.EmbedCache.Get(channelID.String(), child2ID.String())
		Expect(ok).To(BeFalse())
		_, err = findRepost(channelID.String(), "stub:c2")
		Expect(err).To(MatchError(repost.ErrNotFound))
	})

	It("does not evict cache when a non-author reacts X", func() {
		const strangerID snowflake.ID = 999

		children := []*cache.MessageInfo{
			{ChannelID: channelID.String(), MessageID: child1ID.String()},
		}
		post.CacheResult(b.EmbedCache, authorID, channelID, parentID, children)

		disgoClient, _ := gumitest.NewClient()
		gid := guildID
		emoji := "❌"
		OnReactionAdd(b)(&events.MessageReactionAdd{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       strangerID,
				ChannelID:    channelID,
				MessageID:    parentID,
				GuildID:      &gid,
				Emoji:        discord.PartialEmoji{Name: &emoji},
			},
		})

		Expect(fake.Deleted).To(BeEmpty())
		_, ok := b.EmbedCache.Get(channelID.String(), parentID.String())
		Expect(ok).To(BeTrue())

		sendDeleteReaction(channelID, parentID)
		Expect(fake.Deleted).To(Equal([]sender.DeletedMessage{
			{ChannelID: channelID, MessageID: parentID},
			{ChannelID: channelID, MessageID: child1ID},
		}))
	})

	It("deletes each child only once when deleteEmbed and OnMessageRemove race", func() {
		children := []*cache.MessageInfo{
			{ChannelID: channelID.String(), MessageID: child1ID.String()},
			{ChannelID: channelID.String(), MessageID: child2ID.String()},
		}
		post.CacheResult(b.EmbedCache, authorID, channelID, parentID, children)

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			<-start
			sendDeleteReaction(channelID, parentID)
		}()

		go func() {
			defer wg.Done()
			<-start
			OnMessageRemove(b)(&events.MessageDelete{
				GenericMessage: &events.GenericMessage{
					ChannelID: channelID,
					MessageID: parentID,
				},
			})
		}()

		close(start)
		wg.Wait()

		counts := make(map[snowflake.ID]int)
		for _, del := range fake.Deleted {
			counts[del.MessageID]++
		}

		Expect(counts[child1ID]).To(Equal(1))
		Expect(counts[child2ID]).To(Equal(1))
		Expect(counts[parentID]).To(BeNumerically("<=", 1))
	})

	It("gives every DeleteMessage call a fresh per-call timeout derived from b.Context", func() {
		var (
			mu        sync.Mutex
			deadlines []time.Time
		)
		hook := &deleteHookSender{
			FakeSender: fake,
			onDelete: func(delCtx context.Context, _, _ snowflake.ID) {
				dl, ok := delCtx.Deadline()
				Expect(ok).To(BeTrue())

				mu.Lock()
				deadlines = append(deadlines, dl)
				mu.Unlock()

				time.Sleep(5 * time.Millisecond)
			},
		}
		b.Sender = hook
		b.Context = nil

		children := []*cache.MessageInfo{
			{ChannelID: channelID.String(), MessageID: child1ID.String()},
			{ChannelID: channelID.String(), MessageID: child2ID.String()},
		}
		post.CacheResult(b.EmbedCache, authorID, channelID, parentID, children)

		sendDeleteReaction(channelID, parentID)

		Expect(deadlines).To(HaveLen(3))
		Expect(deadlines[1].After(deadlines[0])).To(BeTrue())
		Expect(deadlines[2].After(deadlines[1])).To(BeTrue())

		deadlines = nil
		post.CacheResult(b.EmbedCache, authorID, channelID, parentID, children)
		OnMessageRemove(b)(&events.MessageDelete{
			GenericMessage: &events.GenericMessage{
				ChannelID: channelID,
				MessageID: parentID,
			},
		})

		Expect(deadlines).To(HaveLen(2))
		Expect(deadlines[1].After(deadlines[0])).To(BeTrue())
	})
})

type deleteHookSender struct {
	*sender.FakeSender
	onDelete func(ctx context.Context, channelID, messageID snowflake.ID)
}

func (s *deleteHookSender) DeleteMessage(ctx context.Context, channelID, messageID snowflake.ID) error {
	if s.onDelete != nil {
		s.onDelete(ctx, channelID, messageID)
	}

	return s.FakeSender.DeleteMessage(ctx, channelID, messageID)
}

type customArtwork struct {
	id     string
	url    string
	images int
}

func (a *customArtwork) StoreArtwork() *store.Artwork { return &store.Artwork{URL: a.url} }
func (a *customArtwork) ID() string                   { return a.id }
func (a *customArtwork) URL() string                  { return a.url }
func (a *customArtwork) Len() int                     { return a.images }
func (a *customArtwork) Render(context.Context) (artworks.Rendered, error) {
	return artworks.Rendered{URL: a.url}, nil
}

type flexProvider struct {
	key       string
	matchFn   func(string) (string, bool)
	findFn    func(context.Context, string) (artworks.Artwork, error)
	findCalls int
}

func (p *flexProvider) Info() artworks.Info {
	return artworks.Info{Key: p.key, Label: p.key}
}

func (p *flexProvider) Match(raw string) (string, bool) {
	return p.matchFn(raw)
}

func (p *flexProvider) Find(ctx context.Context, id string) (artworks.Artwork, error) {
	p.findCalls++

	return p.findFn(ctx, id)
}

var _ = Describe("Bookmark add and remove reactions", func() {
	const (
		guildA    snowflake.ID = 1001
		guildB    snowflake.ID = 1002
		channelID snowflake.ID = 2001
		messageID snowflake.ID = 3001
		userID    snowflake.ID = 4001
		artURL                 = "https://example.com/art/42"
	)

	var (
		st   *handlerTestStore
		prov *countingProvider
		b    *bot.Bot
	)

	BeforeEach(func() {
		st = newHandlerTestStore()
		st.users[userID.String()] = &store.User{ID: userID.String(), DM: false}

		prov = &countingProvider{art: &reactionStubArtwork{id: "42", url: artURL}}
		b = &bot.Bot{
			Context:          context.Background(),
			Log:              zap.NewNop().Sugar(),
			Store:            st,
			BannedUsers:      cache.NewTTL[string, struct{}](15*time.Second, 64),
			ArtworkCache:     cache.NewTTL[string, artworks.Artwork](5*time.Minute, 64),
			ArtworkProviders: []artworks.Provider{prov},
		}
	})

	It("bookmarks an existing DB artwork without calling provider.Find or GetUser when Member is present", func() {
		st.artworksByKey["stub:42"] = &store.Artwork{ID: 7, URL: artURL, SourceKey: "stub:42"}

		getUserCalled := false
		disgoClient, _ := gumitest.NewClient()
		disgoClient.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/api/v10/channels/" + channelID.String() + "/messages/" + messageID.String():
				return jsonResponse(req, map[string]any{
					"id":         messageID.String(),
					"channel_id": channelID.String(),
					"content":    artURL,
					"timestamp":  gumitest.Timestamp,
					"author":     map[string]any{"id": userID.String(), "username": "alice"},
				}), nil
			case "/api/v10/users/" + userID.String():
				getUserCalled = true
				return jsonResponse(req, map[string]any{"id": userID.String(), "username": "alice", "bot": false}), nil
			default:
				return jsonResponse(req, make(map[string]any)), nil
			}
		})

		gid := guildA
		emoji := "💖"
		OnReactionAdd(b)(&events.MessageReactionAdd{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       userID,
				ChannelID:    channelID,
				MessageID:    messageID,
				GuildID:      &gid,
				Emoji:        discord.PartialEmoji{Name: &emoji},
			},
			Member: &discord.Member{
				User: discord.User{ID: userID, Username: "alice", Bot: false},
			},
		})

		Expect(getUserCalled).To(BeFalse())
		Expect(prov.findCalls).To(Equal(0))
		Expect(st.createdArts).To(BeEmpty())
		Expect(st.addedBookmarks).To(HaveLen(1))
		Expect(st.addedBookmarks[0].ArtworkID).To(Equal(7))
		Expect(st.addedBookmarks[0].NSFW).To(BeFalse())
	})

	It("bookmarks from ArtworkCache without calling provider.Find when DB misses", func() {
		b.ArtworkCache.Set("stub:42", prov.art)

		disgoClient, _ := gumitest.NewClient()
		disgoClient.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/api/v10/channels/" + channelID.String() + "/messages/" + messageID.String():
				return jsonResponse(req, map[string]any{
					"id":         messageID.String(),
					"channel_id": channelID.String(),
					"content":    artURL,
					"timestamp":  gumitest.Timestamp,
					"author":     map[string]any{"id": userID.String(), "username": "alice"},
				}), nil
			default:
				return jsonResponse(req, make(map[string]any)), nil
			}
		})

		gid := guildA
		emoji := "🤤"
		OnReactionAdd(b)(&events.MessageReactionAdd{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       userID,
				ChannelID:    channelID,
				MessageID:    messageID,
				GuildID:      &gid,
				Emoji:        discord.PartialEmoji{Name: &emoji},
			},
			Member: &discord.Member{
				User: discord.User{ID: userID, Username: "alice", Bot: false},
			},
		})

		Expect(prov.findCalls).To(Equal(0))
		Expect(st.createdArts).To(HaveLen(1))
		Expect(st.addedBookmarks).To(HaveLen(1))
		Expect(st.addedBookmarks[0].NSFW).To(BeTrue())
	})

	It("unbookmarks via FindArtwork with zero provider.Find calls and zero GetReactions calls when sibling is absent or bot-only", func() {
		st.artworksByKey["stub:42"] = &store.Artwork{ID: 9, URL: artURL, SourceKey: "stub:42"}

		getReactionsCalled := false
		disgoClient, _ := gumitest.NewClient()
		disgoClient.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Path == "/api/v10/channels/"+channelID.String()+"/messages/"+messageID.String():
				return jsonResponse(req, map[string]any{
					"id":         messageID.String(),
					"channel_id": channelID.String(),
					"content":    artURL,
					"timestamp":  gumitest.Timestamp,
					"author":     map[string]any{"id": userID.String(), "username": "alice"},
					"reactions": []map[string]any{
						{
							"count": 1,
							"me":    true,
							"emoji": map[string]any{"name": "🤤"},
						},
					},
				}), nil
			case req.URL.Path == "/api/v10/users/"+userID.String():
				return jsonResponse(req, map[string]any{"id": userID.String(), "username": "alice", "bot": false}), nil
			case strings.Contains(req.URL.Path, "/reactions/"):
				getReactionsCalled = true
				return jsonResponse(req, []map[string]any{}), nil
			default:
				return jsonResponse(req, make(map[string]any)), nil
			}
		})

		gid := guildA
		emoji := "💖"
		OnReactionRemove(b)(&events.MessageReactionRemove{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       userID,
				ChannelID:    channelID,
				MessageID:    messageID,
				GuildID:      &gid,
				Emoji:        discord.PartialEmoji{Name: &emoji},
			},
		})

		Expect(getReactionsCalled).To(BeFalse())
		Expect(prov.findCalls).To(Equal(0))
		Expect(st.deletedFavs).To(HaveLen(1))
		Expect(st.deletedFavs[0].ArtworkID).To(Equal(9))
	})

	It("skips unbookmarking when the user still has the sibling reaction", func() {
		st.artworksByKey["stub:42"] = &store.Artwork{ID: 9, URL: artURL, SourceKey: "stub:42"}

		disgoClient, _ := gumitest.NewClient()
		disgoClient.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Path == "/api/v10/channels/"+channelID.String()+"/messages/"+messageID.String():
				return jsonResponse(req, map[string]any{
					"id":         messageID.String(),
					"channel_id": channelID.String(),
					"content":    artURL,
					"timestamp":  gumitest.Timestamp,
					"author":     map[string]any{"id": userID.String(), "username": "alice"},
					"reactions": []map[string]any{
						{
							"count":         2,
							"count_details": map[string]any{"normal": 2, "burst": 0},
							"me":            true,
							"emoji":         map[string]any{"name": "🤤"},
						},
					},
				}), nil
			case req.URL.Path == "/api/v10/users/"+userID.String():
				return jsonResponse(req, map[string]any{"id": userID.String(), "username": "alice", "bot": false}), nil
			case strings.Contains(req.URL.Path, "/reactions/"):
				Expect(req.URL.Query().Get("after")).To(Equal("4000"))
				Expect(req.URL.Query().Get("limit")).To(Equal("1"))
				return jsonResponse(req, []map[string]any{
					{"id": userID.String(), "username": "alice"},
				}), nil
			default:
				return jsonResponse(req, make(map[string]any)), nil
			}
		})

		gid := guildA
		emoji := "💖"
		OnReactionRemove(b)(&events.MessageReactionRemove{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       userID,
				ChannelID:    channelID,
				MessageID:    messageID,
				GuildID:      &gid,
				Emoji:        discord.PartialEmoji{Name: &emoji},
			},
		})

		Expect(prov.findCalls).To(Equal(0))
		Expect(st.deletedFavs).To(BeEmpty())
	})

	It("skips unbookmarking when banned in the same guild, but allows it in another guild", func() {
		st.artworksByKey["stub:42"] = &store.Artwork{ID: 9, URL: artURL, SourceKey: "stub:42"}

		disgoClient, _ := gumitest.NewClient()
		disgoClient.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/api/v10/channels/" + channelID.String() + "/messages/" + messageID.String():
				return jsonResponse(req, map[string]any{
					"id":         messageID.String(),
					"channel_id": channelID.String(),
					"content":    artURL,
					"timestamp":  gumitest.Timestamp,
					"author":     map[string]any{"id": userID.String(), "username": "alice"},
				}), nil
			case "/api/v10/users/" + userID.String():
				return jsonResponse(req, map[string]any{"id": userID.String(), "username": "alice", "bot": false}), nil
			default:
				return jsonResponse(req, make(map[string]any)), nil
			}
		})

		OnGuildBan(b)(&events.GuildBan{
			GenericGuild: &events.GenericGuild{GuildID: guildA},
			User:         discord.User{ID: userID},
		})

		emoji := "💖"
		sameGuild := guildA
		OnReactionRemove(b)(&events.MessageReactionRemove{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       userID,
				ChannelID:    channelID,
				MessageID:    messageID,
				GuildID:      &sameGuild,
				Emoji:        discord.PartialEmoji{Name: &emoji},
			},
		})
		Expect(st.deletedFavs).To(BeEmpty())

		otherGuild := guildB
		OnReactionRemove(b)(&events.MessageReactionRemove{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       userID,
				ChannelID:    channelID,
				MessageID:    messageID,
				GuildID:      &otherGuild,
				Emoji:        discord.PartialEmoji{Name: &emoji},
			},
		})
		Expect(st.deletedFavs).To(HaveLen(1))
	})

	It("extracts all content URLs and deduplicates embed and content duplicates in order", func() {
		msg := &discord.Message{
			Embeds: []discord.Embed{
				{URL: "https://example.com/a"},
				{URL: "https://example.com/a"},
				{URL: "https://example.com/b"},
			},
			Content: "see https://example.com/b and https://example.com/c plus https://example.com/a and https://example.com/d",
		}

		Expect(extractMessageURLs(msg)).To(Equal([]string{
			"https://example.com/a",
			"https://example.com/b",
			"https://example.com/c",
			"https://example.com/d",
		}))
	})

	It("falls back to provider key plus id for SourceKey and skips empty artworks when bookmarking", func() {
		const (
			emptyURL = "https://example.com/empty/1"
			daInput  = "https://www.deviantart.com/artist/art/piece-12345"
			daReturn = "https://www.deviantart.com/deviation/12345"
		)

		emptyProv := &flexProvider{
			key: "empty",
			matchFn: func(raw string) (string, bool) {
				if raw == emptyURL {
					return "1", true
				}

				return "", false
			},
			findFn: func(context.Context, string) (artworks.Artwork, error) {
				return &customArtwork{id: "1", url: emptyURL, images: 0}, nil
			},
		}

		daProv := &flexProvider{
			key: "deviant",
			matchFn: func(raw string) (string, bool) {
				if raw == daInput {
					return "12345", true
				}

				return "", false
			},
			findFn: func(context.Context, string) (artworks.Artwork, error) {
				// Authorless fallback URL does not match daProv.Match, so b.SourceKey returns "".
				return &customArtwork{id: "12345", url: daReturn, images: 1}, nil
			},
		}

		b.ArtworkProviders = []artworks.Provider{emptyProv, daProv}

		art, err := resolveBookmarkArtwork(context.Background(), b, []string{emptyURL, daInput})
		Expect(err).NotTo(HaveOccurred())
		Expect(art).NotTo(BeNil())
		Expect(art.SourceKey).To(Equal("deviant:12345"))
		Expect(art.URL).To(Equal(daReturn))
	})

	It("makes zero GetUser or GetReactions REST calls when unbookmarking a non-artwork message", func() {
		getUserCalled := false
		getReactionsCalled := false
		disgoClient, _ := gumitest.NewClient()
		disgoClient.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Path == "/api/v10/channels/"+channelID.String()+"/messages/"+messageID.String():
				return jsonResponse(req, map[string]any{
					"id":         messageID.String(),
					"channel_id": channelID.String(),
					"content":    "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
					"timestamp":  gumitest.Timestamp,
					"author":     map[string]any{"id": userID.String(), "username": "alice"},
					"reactions": []map[string]any{
						{
							"count":         2,
							"count_details": map[string]any{"normal": 2, "burst": 0},
							"emoji":         map[string]any{"name": "🤤"},
						},
					},
				}), nil
			case req.URL.Path == "/api/v10/users/"+userID.String():
				getUserCalled = true
				return jsonResponse(req, map[string]any{"id": userID.String(), "username": "alice", "bot": false}), nil
			case strings.Contains(req.URL.Path, "/reactions/"):
				getReactionsCalled = true
				return jsonResponse(req, []map[string]any{}), nil
			default:
				return jsonResponse(req, make(map[string]any)), nil
			}
		})

		gid := guildA
		emoji := "💖"
		OnReactionRemove(b)(&events.MessageReactionRemove{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       userID,
				ChannelID:    channelID,
				MessageID:    messageID,
				GuildID:      &gid,
				Emoji:        discord.PartialEmoji{Name: &emoji},
			},
		})

		Expect(getUserCalled).To(BeFalse())
		Expect(getReactionsCalled).To(BeFalse())
		Expect(st.deletedFavs).To(BeEmpty())
	})

	It("resolves Bluesky handle-vs-DID unbookmarks via ArtworkCache with zero API calls and falls back to Find on cache miss", func() {
		const (
			handleURL = "https://bsky.app/profile/alice.bsky.social/post/3abc"
			didURL    = "https://bsky.app/profile/did:plc:xyz/post/3abc"
			otherDID  = "https://bsky.app/profile/did:plc:other/post/999"
		)

		bskyProv := &flexProvider{
			key: "bluesky",
			matchFn: func(raw string) (string, bool) {
				switch raw {
				case handleURL:
					return "alice.bsky.social:3abc", true
				case didURL:
					return "did:plc:xyz:3abc", true
				case otherDID:
					return "did:plc:other:999", true
				default:
					return "", false
				}
			},
			findFn: func(context.Context, string) (artworks.Artwork, error) {
				return &customArtwork{id: "did:plc:xyz:3abc", url: didURL, images: 1}, nil
			},
		}
		b.ArtworkProviders = []artworks.Provider{bskyProv}
		st.artworksByKey["bluesky:did:plc:xyz:3abc"] = &store.Artwork{ID: 55, URL: didURL, SourceKey: "bluesky:did:plc:xyz:3abc"}

		// Cache hit: zero provider.Find calls.
		b.ArtworkCache.Set("bluesky:alice.bsky.social:3abc", &customArtwork{id: "did:plc:xyz:3abc", url: didURL, images: 1})
		found, err := findExistingArtwork(context.Background(), b, []string{handleURL})
		Expect(err).NotTo(HaveOccurred())
		Expect(found).NotTo(BeNil())
		Expect(found.ID).To(Equal(55))
		Expect(bskyProv.findCalls).To(Equal(0))

		// Cache miss on canonical DID URL: zero provider.Find calls.
		b.ArtworkCache = cache.NewTTL[string, artworks.Artwork](5*time.Minute, 64)
		found, err = findExistingArtwork(context.Background(), b, []string{otherDID})
		Expect(err).NotTo(HaveOccurred())
		Expect(found).To(BeNil())
		Expect(bskyProv.findCalls).To(Equal(0))

		// Cache miss on Bluesky handle URL: falls back to provider.Find and finds DID artwork.
		found, err = findExistingArtwork(context.Background(), b, []string{handleURL})
		Expect(err).NotTo(HaveOccurred())
		Expect(found).NotTo(BeNil())
		Expect(found.ID).To(Equal(55))
		Expect(bskyProv.findCalls).To(Equal(1))
	})

	It("keeps bookmark when user removes burst reaction but still holds normal reaction of the same emoji", func() {
		st.artworksByKey["stub:42"] = &store.Artwork{ID: 9, URL: artURL, SourceKey: "stub:42"}

		disgoClient, _ := gumitest.NewClient()
		disgoClient.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Path == "/api/v10/channels/"+channelID.String()+"/messages/"+messageID.String():
				return jsonResponse(req, map[string]any{
					"id":         messageID.String(),
					"channel_id": channelID.String(),
					"content":    artURL,
					"timestamp":  gumitest.Timestamp,
					"author":     map[string]any{"id": userID.String(), "username": "alice"},
					"reactions": []map[string]any{
						{
							"count":         1,
							"count_details": map[string]any{"normal": 1, "burst": 0},
							"me":            false,
							"emoji":         map[string]any{"name": "💖"},
						},
					},
				}), nil
			case req.URL.Path == "/api/v10/users/"+userID.String():
				return jsonResponse(req, map[string]any{"id": userID.String(), "username": "alice", "bot": false}), nil
			case strings.Contains(req.URL.Path, "/reactions/"):
				Expect(req.URL.Query().Get("type")).To(Equal("0"))
				return jsonResponse(req, []map[string]any{
					{"id": userID.String(), "username": "alice"},
				}), nil
			default:
				return jsonResponse(req, make(map[string]any)), nil
			}
		})

		gid := guildA
		emoji := "💖"
		OnReactionRemove(b)(&events.MessageReactionRemove{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       userID,
				ChannelID:    channelID,
				MessageID:    messageID,
				GuildID:      &gid,
				Emoji:        discord.PartialEmoji{Name: &emoji},
				Burst:        true,
			},
		})

		Expect(st.deletedFavs).To(BeEmpty())
	})
})

var _ = Describe("Reaction crosspost URL pre-matching", func() {
	It("returns early without loading user from store or REST when no URL matches a provider", func() {
		const (
			guildID   snowflake.ID = 1001
			channelID snowflake.ID = 2001
			messageID snowflake.ID = 3001
			userID    snowflake.ID = 4001
		)

		st := newHandlerTestStore()
		fake := sender.NewFake()
		prov := &countingProvider{art: &reactionStubArtwork{id: "1", url: "https://example.com/art/1"}}

		b := &bot.Bot{
			Context:          context.Background(),
			Log:              zap.NewNop().Sugar(),
			Store:            st,
			Reposts:          repost.NewMemory(),
			EmbedCache:       cache.NewEmbedCache(),
			ArtworkCache:     cache.NewTTL[string, artworks.Artwork](5*time.Minute, 64),
			Sender:           fake,
			ArtworkProviders: []artworks.Provider{prov},
		}

		getUserCalled := false
		disgoClient, _ := gumitest.NewClient()
		disgoClient.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/api/v10/channels/" + channelID.String() + "/messages/" + messageID.String():
				return jsonResponse(req, map[string]any{
					"id":         messageID.String(),
					"channel_id": channelID.String(),
					"content":    "watch https://www.youtube.com/watch?v=dQw4w9WgXcQ",
					"timestamp":  gumitest.Timestamp,
					"author":     map[string]any{"id": userID.String(), "username": "alice"},
				}), nil
			case "/api/v10/users/" + userID.String():
				getUserCalled = true
				return jsonResponse(req, map[string]any{"id": userID.String(), "username": "alice", "bot": false}), nil
			default:
				return jsonResponse(req, make(map[string]any)), nil
			}
		})

		gid := guildID
		emoji := "📫"
		OnReactionAdd(b)(&events.MessageReactionAdd{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       userID,
				ChannelID:    channelID,
				MessageID:    messageID,
				GuildID:      &gid,
				Emoji:        discord.PartialEmoji{Name: &emoji},
			},
		})

		Expect(getUserCalled).To(BeFalse())
		Expect(st.userCalls).To(Equal(0))
		Expect(prov.findCalls).To(Equal(0))
		Expect(fake.Complex).To(BeEmpty())
	})
})

var _ = Describe("OnThreadDelete", func() {
	It("removes thread reposts and deletes the thread from ArtChannels", func() {
		ctx := context.Background()
		st := newHandlerTestStore()
		reposts := repost.NewMemory()

		const (
			guildID  snowflake.ID = 100
			threadID snowflake.ID = 555
		)

		st.guilds[guildID.String()] = &store.Guild{
			ID:          guildID.String(),
			ArtChannels: []string{"200", threadID.String()},
		}

		_, ok, err := reposts.Record(ctx, repost.Record{
			GuildID:   guildID.String(),
			ChannelID: threadID.String(),
			SourceKey: "stub:1",
			MessageID: "900",
		}, repost.ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())

		b := &bot.Bot{
			Context: ctx,
			Log:     zap.NewNop().Sugar(),
			Store:   st,
			Reposts: reposts,
		}

		OnThreadDelete(b)(&events.ThreadDelete{
			GenericThread: &events.GenericThread{
				GuildID:  guildID,
				ThreadID: threadID,
			},
		})

		_, err = reposts.Find(ctx, repost.Lookup{
			GuildID:   guildID.String(),
			ChannelID: threadID.String(),
			SourceKey: "stub:1",
			Scope:     repost.ScopeChannel,
			TTL:       time.Hour,
		})
		Expect(err).To(MatchError(repost.ErrNotFound))
		Expect(st.deletedArtCh[guildID.String()]).To(Equal([]string{threadID.String()}))
		Expect(st.guilds[guildID.String()].ArtChannels).To(Equal([]string{"200"}))
	})
})

func firstEmbedDescription(body map[string]any) string {
	embeds, _ := body["embeds"].([]any)
	if len(embeds) == 0 {
		return ""
	}

	first, _ := embeds[0].(map[string]any)
	desc, _ := first["description"].(string)

	return desc
}

func hasEphemeralFlag(body map[string]any) bool {
	raw, ok := body["flags"].(float64)
	if !ok {
		return false
	}

	return discord.MessageFlags(raw).Has(discord.MessageFlagEphemeral)
}

var _ = Describe("OnError interaction responses", func() {
	const (
		ownerID snowflake.ID = 9001
		userID  snowflake.ID = 4001
	)

	newRouter := func(cmds ...*gumi.Command) *gumi.Router {
		b := &bot.Bot{Log: zap.NewNop().Sugar()}
		r := gumi.New(gumi.Config{
			Prefixes:     []string{"bt!"},
			OwnerIDs:     []snowflake.ID{ownerID},
			ErrorHandler: OnError(b),
		})
		r.Use(middleware.Recover())
		r.MustRegister(cmds...)

		return r
	}

	It("replies ephemerally on unresponded panic and edits deferred panic, while staying silent over prefix", func() {
		r := newRouter(
			&gumi.Command{
				Name:        "boom",
				Description: "panics immediately",
				Handler: func(*gumi.Context) error {
					panic("kaboom")
				},
			},
			&gumi.Command{
				Name:        "boomdefer",
				Description: "defers then panics",
				Handler: func(ctx *gumi.Context) error {
					if err := ctx.Defer(); err != nil {
						return err
					}

					panic("kaboom after defer")
				},
			},
		)

		client, rec := gumitest.NewClient()
		r.HandleInteraction(gumitest.Command(userID, "boom").Event(client))
		Expect(rec.ResponseTypes()).To(Equal([]discord.InteractionResponseType{discord.InteractionResponseTypeCreateMessage}))
		Expect(rec.Responses()).To(HaveLen(1))
		Expect(hasEphemeralFlag(rec.Responses()[0])).To(BeTrue())
		Expect(firstEmbedDescription(rec.Responses()[0])).To(Equal(unexpectedCommandError))

		client, rec = gumitest.NewClient()
		r.HandleInteraction(gumitest.Command(userID, "boomdefer").Event(client))
		Expect(rec.ResponseTypes()).To(Equal([]discord.InteractionResponseType{discord.InteractionResponseTypeDeferredCreateMessage}))
		Expect(rec.Edits()).To(HaveLen(1))
		Expect(firstEmbedDescription(rec.Edits()[0].Body)).To(Equal(unexpectedCommandError))

		client, rec = gumitest.NewClient()
		r.HandleMessage(gumitest.Message(client, gumitest.GuildID, gumitest.ChannelID, userID, "bt!boom"))
		Expect(rec.Requests()).To(BeEmpty())
	})

	It("replies to unhandled non-user errors on unresponded and deferred slash interactions, while staying silent over prefix", func() {
		r := newRouter(
			&gumi.Command{
				Name:        "fail",
				Description: "returns unexpected error",
				Handler: func(*gumi.Context) error {
					return errors.New("db exploded")
				},
			},
			&gumi.Command{
				Name:        "faildefer",
				Description: "defers then returns unexpected error",
				Defer:       true,
				Handler: func(*gumi.Context) error {
					return errors.New("db exploded after defer")
				},
			},
		)

		client, rec := gumitest.NewClient()
		r.HandleInteraction(gumitest.Command(userID, "fail").Event(client))
		Expect(rec.ResponseTypes()).To(Equal([]discord.InteractionResponseType{discord.InteractionResponseTypeCreateMessage}))
		Expect(rec.Responses()).To(HaveLen(1))
		Expect(hasEphemeralFlag(rec.Responses()[0])).To(BeTrue())
		Expect(firstEmbedDescription(rec.Responses()[0])).To(Equal(unexpectedCommandError))

		client, rec = gumitest.NewClient()
		r.HandleInteraction(gumitest.Command(userID, "faildefer").Event(client))
		Expect(rec.ResponseTypes()).To(Equal([]discord.InteractionResponseType{discord.InteractionResponseTypeDeferredCreateMessage}))
		Expect(rec.Edits()).To(HaveLen(1))
		Expect(firstEmbedDescription(rec.Edits()[0].Body)).To(Equal(unexpectedCommandError))

		client, rec = gumitest.NewClient()
		r.HandleMessage(gumitest.Message(client, gumitest.GuildID, gumitest.ChannelID, userID, "bt!fail"))
		Expect(rec.Requests()).To(BeEmpty())
	})

	It("replies to unrecognized artwork errors on deferred slash interactions instead of hanging", func() {
		prov := &countingProvider{art: &reactionStubArtwork{id: "1", url: "https://example.com/art/1"}}
		_, unknownArtErr := artworks.WrapError(prov, func() (artworks.Artwork, error) {
			return nil, errors.New("upstream 502")
		})

		r := newRouter(
			&gumi.Command{
				Name:        "share",
				Description: "simulates deferred /share failure",
				Handler: func(ctx *gumi.Context) error {
					if ctx.IsInteraction() {
						if err := ctx.Defer(); err != nil {
							return err
						}
					}

					return unknownArtErr
				},
			},
		)

		client, rec := gumitest.NewClient()
		r.HandleInteraction(gumitest.Command(userID, "share").Event(client))
		Expect(rec.ResponseTypes()).To(Equal([]discord.InteractionResponseType{discord.InteractionResponseTypeDeferredCreateMessage}))
		Expect(rec.Edits()).To(HaveLen(1))
		Expect(firstEmbedDescription(rec.Edits()[0].Body)).To(Equal(unexpectedCommandError))

		client, rec = gumitest.NewClient()
		r.HandleMessage(gumitest.Message(client, gumitest.GuildID, gumitest.ChannelID, userID, "bt!share"))
		Expect(rec.Requests()).To(BeEmpty())
	})

	DescribeTable("check errors reply ephemerally on slash interactions and stay silent over prefix",
		func(cmd *gumi.Command, inDM bool, wantMsg string) {
			r := newRouter(cmd)

			client, rec := gumitest.NewClient()
			inter := gumitest.Command(userID, cmd.Name)
			if inDM {
				inter = inter.InDM(gumitest.ChannelID)
			}

			r.HandleInteraction(inter.Event(client))
			Expect(rec.ResponseTypes()).To(Equal([]discord.InteractionResponseType{discord.InteractionResponseTypeCreateMessage}))
			Expect(rec.Responses()).To(HaveLen(1))
			Expect(hasEphemeralFlag(rec.Responses()[0])).To(BeTrue())
			Expect(firstEmbedDescription(rec.Responses()[0])).To(Equal(wantMsg))

			client, rec = gumitest.NewClient()
			guildID := gumitest.GuildID
			if inDM {
				guildID = 0
			}

			r.HandleMessage(gumitest.Message(client, guildID, gumitest.ChannelID, userID, "bt!"+cmd.Name))
			Expect(rec.Requests()).To(BeEmpty())
		},
		Entry("guild_only in DM",
			&gumi.Command{Name: "guildcmd", Description: "guild only", Checks: []gumi.Check{gumi.GuildOnly}, Handler: func(*gumi.Context) error { return nil }},
			true,
			"This command can only be used in a server.",
		),
		Entry("dm_only in guild",
			&gumi.Command{Name: "dmcmd", Description: "dm only", Checks: []gumi.Check{gumi.DMOnly}, Handler: func(*gumi.Context) error { return nil }},
			false,
			"This command can only be used in DMs.",
		),
		Entry("silent OwnerOnly check",
			&gumi.Command{Name: "ownercmd", Description: "owner only", Checks: []gumi.Check{gumi.OwnerOnly}, Handler: func(*gumi.Context) error { return nil }},
			false,
			"You don't have permission to use this command.",
		),
	)
})

var _ = Describe("Bookmark DM copy", func() {
	It("references /profile dm off when adding or removing a bookmark", func() {
		const (
			guildID   snowflake.ID = 1001
			channelID snowflake.ID = 2001
			dmChanID  snowflake.ID = 2099
			messageID snowflake.ID = 3001
			userID    snowflake.ID = 4001
			artURL                 = "https://example.com/art/77"
		)

		st := newHandlerTestStore()
		st.users[userID.String()] = &store.User{ID: userID.String(), DM: true}
		st.artworksByKey["stub:77"] = &store.Artwork{ID: 77, URL: artURL, SourceKey: "stub:77"}

		prov := &countingProvider{art: &reactionStubArtwork{id: "77", url: artURL}}
		b := &bot.Bot{
			Context:          context.Background(),
			Log:              zap.NewNop().Sugar(),
			Store:            st,
			BannedUsers:      cache.NewTTL[string, struct{}](15*time.Second, 64),
			ArtworkCache:     cache.NewTTL[string, artworks.Artwork](5*time.Minute, 64),
			ArtworkProviders: []artworks.Provider{prov},
		}

		var dmDescs []string
		disgoClient, _ := gumitest.NewClient()
		disgoClient.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch {
			case req.URL.Path == "/api/v10/channels/"+channelID.String()+"/messages/"+messageID.String():
				return jsonResponse(req, map[string]any{
					"id":         messageID.String(),
					"channel_id": channelID.String(),
					"content":    artURL,
					"timestamp":  gumitest.Timestamp,
					"author":     map[string]any{"id": userID.String(), "username": "alice"},
				}), nil
			case req.URL.Path == "/api/v10/users/"+userID.String():
				return jsonResponse(req, map[string]any{"id": userID.String(), "username": "alice", "bot": false}), nil
			case req.URL.Path == "/api/v10/users/@me/channels":
				return jsonResponse(req, map[string]any{"id": dmChanID.String(), "type": discord.ChannelTypeDM}), nil
			case req.Method == http.MethodPost && req.URL.Path == "/api/v10/channels/"+dmChanID.String()+"/messages":
				var payload map[string]any
				Expect(json.NewDecoder(req.Body).Decode(&payload)).To(Succeed())
				dmDescs = append(dmDescs, firstEmbedDescription(payload))

				return jsonResponse(req, map[string]any{
					"id":         "9000",
					"channel_id": dmChanID.String(),
					"timestamp":  gumitest.Timestamp,
					"author":     map[string]any{"id": gumitest.BotID.String(), "username": "bot"},
				}), nil
			default:
				return jsonResponse(req, make(map[string]any)), nil
			}
		})

		gid := guildID
		emoji := "💖"
		OnReactionAdd(b)(&events.MessageReactionAdd{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       userID,
				ChannelID:    channelID,
				MessageID:    messageID,
				GuildID:      &gid,
				Emoji:        discord.PartialEmoji{Name: &emoji},
			},
			Member: &discord.Member{
				User: discord.User{ID: userID, Username: "alice", Bot: false},
			},
		})

		OnReactionRemove(b)(&events.MessageReactionRemove{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       userID,
				ChannelID:    channelID,
				MessageID:    messageID,
				GuildID:      &gid,
				Emoji:        discord.PartialEmoji{Name: &emoji},
			},
		})

		Expect(dmDescs).To(HaveLen(2))
		for _, desc := range dmDescs {
			Expect(desc).To(ContainSubstring("`/profile dm off`"))
			Expect(desc).NotTo(ContainSubstring("bt!userset"))
		}
	})
})
