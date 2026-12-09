package commands

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/internal/widget"
	"github.com/VTGare/boe-tea-go/messages"
	"github.com/VTGare/boe-tea-go/store"
	"github.com/VTGare/gumi/v2"
	"github.com/VTGare/gumi/v2/gumitest"
	disgobot "github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type bookmarkStubStore struct {
	store.Store
	called     bool
	lastFilter store.BookmarkFilter
	lastOrder  store.Order
	lastOpts   store.BookmarkListOptions
	bookmarks  []*store.Bookmark
	artworks   map[int]*store.Artwork
	artErrs    map[int]error
	deleted    []*store.Bookmark
}

func (s *bookmarkStubStore) ListBookmarks(_ context.Context, _ string, filter store.BookmarkFilter, order store.Order, opts ...store.BookmarkListOptions) ([]*store.Bookmark, error) {
	s.called = true
	s.lastFilter = filter
	s.lastOrder = order
	if len(opts) > 0 {
		s.lastOpts = opts[0]
	} else {
		s.lastOpts = store.BookmarkListOptions{}
	}

	return s.bookmarks, nil
}

func (s *bookmarkStubStore) Artwork(_ context.Context, id int, _ string) (*store.Artwork, error) {
	if err, ok := s.artErrs[id]; ok {
		return nil, err
	}

	if art, ok := s.artworks[id]; ok {
		return art, nil
	}

	return nil, store.ErrArtworkNotFound
}

func (s *bookmarkStubStore) DeleteBookmark(_ context.Context, bm *store.Bookmark) (bool, error) {
	s.deleted = append(s.deleted, bm)

	return true, nil
}

func unmarshalChannel(payload map[string]any) discord.Channel {
	raw, err := json.Marshal(payload)
	Expect(err).NotTo(HaveOccurred())

	var ch discord.UnmarshalChannel
	Expect(json.Unmarshal(raw, &ch)).To(Succeed())

	return ch.Channel
}

var _ = Describe("NSFW channel detection and /bookmarks list", func() {
	const (
		guildID            snowflake.ID = 2000
		sfwChanID          snowflake.ID = 3000
		nsfwChanID         snowflake.ID = 3001
		sfwThreadID        snowflake.ID = 3002
		nsfwThreadID       snowflake.ID = 3003
		nsfwForumID        snowflake.ID = 3004
		nsfwForumThreadID  snowflake.ID = 3005
		uncachedNSFWChanID snowflake.ID = 3006
		restThreadID       snowflake.ID = 3007
		dmChanID           snowflake.ID = 3099
		userID             snowflake.ID = 42
	)

	var (
		client    *disgobot.Client
		rec       *gumitest.Recorder
		transport *sauceTransport
		st        *bookmarkStubStore
		router    *gumi.Router
		disp      *widget.Dispatcher
		botCancel context.CancelFunc
		lastErr   error
	)

	BeforeEach(func() {
		client, rec = gumitest.NewClient()
		lastErr = nil
		st = &bookmarkStubStore{
			artworks: make(map[int]*store.Artwork),
			artErrs:  make(map[int]error),
		}
		disp = widget.NewDispatcher()
		var botCtx context.Context
		botCtx, botCancel = context.WithCancel(context.Background())

		client.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":       sfwChanID.String(),
			"type":     discord.ChannelTypeGuildText,
			"guild_id": guildID.String(),
			"name":     "general",
			"nsfw":     false,
		}))
		client.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":       nsfwChanID.String(),
			"type":     discord.ChannelTypeGuildText,
			"guild_id": guildID.String(),
			"name":     "nsfw",
			"nsfw":     true,
		}))
		client.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":        sfwThreadID.String(),
			"type":      discord.ChannelTypeGuildPublicThread,
			"guild_id":  guildID.String(),
			"parent_id": sfwChanID.String(),
			"name":      "sfw-thread",
		}))
		client.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":        nsfwThreadID.String(),
			"type":      discord.ChannelTypeGuildPublicThread,
			"guild_id":  guildID.String(),
			"parent_id": nsfwChanID.String(),
			"name":      "nsfw-thread",
		}))
		client.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":       nsfwForumID.String(),
			"type":     discord.ChannelTypeGuildForum,
			"guild_id": guildID.String(),
			"name":     "nsfw-forum",
			"nsfw":     true,
		}))
		client.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":        nsfwForumThreadID.String(),
			"type":      discord.ChannelTypeGuildPublicThread,
			"guild_id":  guildID.String(),
			"parent_id": nsfwForumID.String(),
			"name":      "nsfw-forum-post",
		}))
		client.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":        restThreadID.String(),
			"type":      discord.ChannelTypeGuildPublicThread,
			"guild_id":  guildID.String(),
			"parent_id": uncachedNSFWChanID.String(),
			"name":      "rest-thread",
		}))

		transport = &sauceTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				switch {
				case strings.HasSuffix(req.URL.Path, "/channels/"+dmChanID.String()):
					return sauceJSONResp(req, http.StatusOK, map[string]any{
						"id":   dmChanID.String(),
						"type": discord.ChannelTypeDM,
					}), nil
				case strings.HasSuffix(req.URL.Path, "/channels/"+uncachedNSFWChanID.String()):
					return sauceJSONResp(req, http.StatusOK, map[string]any{
						"id":       uncachedNSFWChanID.String(),
						"type":     discord.ChannelTypeGuildText,
						"guild_id": guildID.String(),
						"name":     "uncached-nsfw",
						"nsfw":     true,
					}), nil
				default:
					return rec.RoundTrip(req)
				}
			},
		}
		client.Rest.HTTPClient().Transport = transport

		router = gumi.New(gumi.Config{
			ErrorHandler: func(_ *gumi.Context, err error) {
				lastErr = err
			},
		})

		b := &bot.Bot{
			Router:           router,
			Store:            st,
			Context:          botCtx,
			WidgetDispatcher: disp,
		}
		router.MustRegister(userGroup(b)...)
	})

	AfterEach(func() {
		botCancel()
	})

	Describe("isNSFWChannel and warningEmbed", func() {
		It("detects NSFW text channels and threads inheriting from NSFW parents", func() {
			ctx := &gumi.Context{Client: client}

			sfwCh, _ := client.Caches.Channel(sfwChanID)
			nsfwCh, _ := client.Caches.Channel(nsfwChanID)
			sfwThread, _ := client.Caches.Channel(sfwThreadID)
			nsfwThread, _ := client.Caches.Channel(nsfwThreadID)
			nsfwForumThread, _ := client.Caches.Channel(nsfwForumThreadID)
			restThread, _ := client.Caches.Channel(restThreadID)
			dmCh := unmarshalChannel(map[string]any{"id": dmChanID.String(), "type": discord.ChannelTypeDM})

			Expect(isNSFWChannel(ctx, sfwCh)).To(BeFalse())
			Expect(warningEmbed(ctx, sfwCh)).To(HaveLen(1))

			Expect(isNSFWChannel(ctx, nsfwCh)).To(BeTrue())
			Expect(warningEmbed(ctx, nsfwCh)).To(BeNil())

			Expect(isNSFWChannel(ctx, sfwThread)).To(BeFalse())
			Expect(warningEmbed(ctx, sfwThread)).To(HaveLen(1))

			Expect(isNSFWChannel(ctx, nsfwThread)).To(BeTrue())
			Expect(warningEmbed(ctx, nsfwThread)).To(BeNil())

			Expect(isNSFWChannel(ctx, nsfwForumThread)).To(BeTrue())
			Expect(warningEmbed(ctx, nsfwForumThread)).To(BeNil())

			Expect(isNSFWChannel(ctx, restThread)).To(BeTrue())
			Expect(warningEmbed(ctx, restThread)).To(BeNil())

			Expect(isNSFWChannel(ctx, dmCh)).To(BeFalse())
			Expect(warningEmbed(ctx, dmCh)).To(HaveLen(1))

			nsfwThreadVal, ok := nsfwThread.(discord.GuildThread)
			Expect(ok).To(BeTrue())
			Expect(isNSFWChannel(ctx, &nsfwThreadVal)).To(BeTrue())

			sfwThreadVal, ok := sfwThread.(discord.GuildThread)
			Expect(ok).To(BeTrue())
			Expect(isNSFWChannel(ctx, &sfwThreadVal)).To(BeFalse())

			var nilThread *discord.GuildThread
			Expect(isNSFWChannel(ctx, nilThread)).To(BeFalse())
		})
	})

	Describe("/bookmarks list", func() {
		nextUserID := userID
		invoke := func(channelID snowflake.ID, dm bool, mode string) {
			nextUserID++
			var opts []gumitest.Option
			if mode != "" {
				opts = append(opts, gumitest.String("mode", mode))
			}

			inter := gumitest.Command(nextUserID, "bookmarks", gumitest.Sub("list", opts...))
			if dm {
				inter.InDM(channelID)
			} else {
				inter.InGuild(guildID, channelID)
			}

			router.HandleInteraction(inter.Event(client))
		}

		It("rejects mode:nsfw in an SFW channel", func() {
			invoke(sfwChanID, false, "nsfw")

			Expect(lastErr).To(Equal(messages.ErrNSFWOnly()))
			Expect(st.called).To(BeFalse())
		})

		It("rejects mode:all in an SFW channel", func() {
			invoke(sfwChanID, false, "all")

			Expect(lastErr).To(Equal(messages.ErrNSFWOnly()))
			Expect(st.called).To(BeFalse())
		})

		It("defaults omitted mode to safe in an SFW channel", func() {
			invoke(sfwChanID, false, "")

			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterSafe))
		})

		It("allows mode:nsfw and mode:all in an NSFW channel", func() {
			invoke(nsfwChanID, false, "nsfw")
			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterUnsafe))

			st.called = false
			invoke(nsfwChanID, false, "all")
			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterAll))

			st.called = false
			invoke(nsfwChanID, false, "")
			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterAll))
		})

		It("allows mode:nsfw in a thread whose parent channel is NSFW", func() {
			invoke(nsfwThreadID, false, "nsfw")
			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterUnsafe))

			st.called = false
			invoke(nsfwThreadID, false, "")
			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterAll))
		})

		It("rejects mode:nsfw and defaults to safe in a thread whose parent channel is SFW", func() {
			invoke(sfwThreadID, false, "nsfw")
			Expect(lastErr).To(Equal(messages.ErrNSFWOnly()))
			Expect(st.called).To(BeFalse())

			invoke(sfwThreadID, false, "")
			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterSafe))
		})

		It("allows mode:nsfw and defaults to all in DMs without REST channel lookup", func() {
			invoke(dmChanID, true, "nsfw")
			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterUnsafe))
			Expect(transport.requested("/channels/" + dmChanID.String())).To(BeFalse())

			st.called = false
			invoke(dmChanID, true, "")
			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterAll))
			Expect(transport.requested("/channels/" + dmChanID.String())).To(BeFalse())
		})

		It("uses interaction channel metadata for uncached guild channels without REST and defers before REST on uncached thread parents", func() {
			const uncachedInteractionNSFW snowflake.ID = 3088
			nextUserID++
			inter := gumitest.Command(nextUserID, "bookmarks", gumitest.Sub("list", gumitest.String("mode", "nsfw"))).
				InGuild(guildID, uncachedInteractionNSFW)
			inter.Payload()["channel"] = map[string]any{
				"id":       uncachedInteractionNSFW.String(),
				"type":     discord.ChannelTypeGuildText,
				"guild_id": guildID.String(),
				"name":     "uncached-nsfw-inter",
				"nsfw":     true,
			}

			router.HandleInteraction(inter.Event(client))
			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterUnsafe))
			Expect(transport.requested("/channels/" + uncachedInteractionNSFW.String())).To(BeFalse())

			st.called = false
			transport.mu.Lock()
			transport.paths = nil
			transport.mu.Unlock()

			invoke(restThreadID, false, "nsfw")
			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterUnsafe))

			transport.mu.Lock()
			paths := append([]string(nil), transport.paths...)
			transport.mu.Unlock()

			callbackIdx, channelIdx := -1, -1
			for i, p := range paths {
				if callbackIdx == -1 && strings.HasSuffix(p, "/callback") {
					callbackIdx = i
				}
				if channelIdx == -1 && strings.Contains(p, "/channels/"+uncachedNSFWChanID.String()) {
					channelIdx = i
				}
			}
			Expect(callbackIdx).To(BeNumerically(">=", 0))
			Expect(channelIdx).To(BeNumerically(">", callbackIdx))
		})

		It("defers slash requests after validation and forwards sort and during options", func() {
			invoke(sfwChanID, false, "nsfw")
			Expect(lastErr).To(Equal(messages.ErrNSFWOnly()))
			Expect(rec.ResponseTypes()).To(BeEmpty())

			lastErr = nil
			nextUserID++
			ev := gumitest.Command(nextUserID, "bookmarks", gumitest.Sub("list",
				gumitest.String("sort", "popularity"),
				gumitest.String("order", "asc"),
				gumitest.String("during", "week"),
			)).InGuild(guildID, sfwChanID).Event(client)
			router.HandleInteraction(ev)

			Expect(rec.ResponseTypes()).To(ContainElement(discord.InteractionResponseTypeDeferredCreateMessage))
			Expect(st.called).To(BeTrue())
			Expect(st.lastOrder).To(Equal(store.Ascending))
			Expect(st.lastOpts.Sort).To(Equal(store.ByPopularity))
			Expect(st.lastOpts.Time).To(Equal(7 * 24 * time.Hour))
		})

		It("skips concurrently deleted page 0 bookmarks and returns ErrUserNoBookmarks if none remain", func() {
			st.bookmarks = []*store.Bookmark{
				{UserID: userID.String(), ArtworkID: 101},
				{UserID: userID.String(), ArtworkID: 102},
			}
			st.artErrs[101] = store.ErrArtworkNotFound
			st.artworks[102] = &store.Artwork{
				ID:     102,
				Title:  "Second Art",
				Author: "Artist",
				URL:    "https://example.com/102",
				Images: []string{"https://example.com/102.png"},
			}

			invoke(sfwChanID, false, "sfw")
			Expect(lastErr).NotTo(HaveOccurred())

			var patchReq *gumitest.Request
			for i := range rec.Requests() {
				req := rec.Requests()[i]
				if req.Method == http.MethodPatch && strings.HasSuffix(req.Path, "/messages/@original") {
					patchReq = &req
				}
			}

			Expect(patchReq).NotTo(BeNil())
			embeds, ok := patchReq.Body["embeds"].([]any)
			Expect(ok).To(BeTrue())
			Expect(embeds).To(HaveLen(1))
			Expect(embeds[0].(map[string]any)["title"]).To(Equal("Second Art"))

			// If all bookmarks were deleted concurrently, return ErrUserNoBookmarks without sending empty embeds.
			st.bookmarks = []*store.Bookmark{{UserID: userID.String(), ArtworkID: 101}}
			invoke(sfwChanID, false, "sfw")
			Expect(lastErr).To(BeAssignableToTypeOf(&messages.UserErr{}))
		})

		It("loads page 1 via widget.WithLoader when clicking Next", func() {
			st.bookmarks = []*store.Bookmark{
				{UserID: userID.String(), ArtworkID: 201},
				{UserID: userID.String(), ArtworkID: 202},
			}
			st.artworks[201] = &store.Artwork{
				ID:     201,
				Title:  "Page One",
				Author: "Alice",
				URL:    "https://example.com/201",
				Images: []string{"https://example.com/201.png"},
			}
			st.artworks[202] = &store.Artwork{
				ID:     202,
				Title:  "Page Two",
				Author: "Bob",
				URL:    "https://example.com/202",
				Images: []string{"https://example.com/202.png"},
			}

			nextUserID++
			uid := nextUserID
			ev := gumitest.Command(uid, "bookmarks", gumitest.Sub("list", gumitest.String("mode", "sfw"))).
				InGuild(guildID, sfwChanID).Event(client)
			router.HandleInteraction(ev)
			Expect(lastErr).NotTo(HaveOccurred())

			var nextID string
			for _, req := range rec.Requests() {
				if req.Method != http.MethodPatch || !strings.HasSuffix(req.Path, "/messages/@original") {
					continue
				}

				rows, _ := req.Body["components"].([]any)
				Expect(rows).NotTo(BeEmpty())
				row := rows[0].(map[string]any)
				for _, rawBtn := range row["components"].([]any) {
					btn := rawBtn.(map[string]any)
					if cid, _ := btn["custom_id"].(string); strings.HasSuffix(cid, ":next") {
						nextID = cid
					}
				}
			}

			Expect(nextID).NotTo(BeEmpty())

			btnEv := gumitest.Button(uid, nextID).Event(client)
			disp.Handle(&events.ComponentInteractionCreate{
				GenericEvent:         btnEv.GenericEvent,
				ComponentInteraction: btnEv.Interaction.(discord.ComponentInteraction),
				Respond:              btnEv.Respond,
			})

			Eventually(rec.Edits).Should(HaveLen(2))
			edit := rec.Edits()[1]
			embeds, ok := edit.Body["embeds"].([]any)
			Expect(ok).To(BeTrue())
			Expect(embeds).To(HaveLen(1))
			Expect(embeds[0].(map[string]any)["title"]).To(Equal("[2/2] Page Two"))
		})
	})
})
