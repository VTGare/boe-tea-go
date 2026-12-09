package handlers

import (
	"context"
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
	"github.com/VTGare/gumi/v2/gumitest"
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
})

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
