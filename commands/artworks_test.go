package commands

import (
	"context"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/internal/cache"
	"github.com/VTGare/boe-tea-go/internal/sender"
	"github.com/VTGare/boe-tea-go/messages"
	"github.com/VTGare/boe-tea-go/store"
	"github.com/VTGare/gumi/v2"
	"github.com/VTGare/gumi/v2/gumitest"
	disgobot "github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("parseSkipIndices", func() {
	DescribeTable("accepts numbers and ranges separated by spaces or commas",
		func(raw string, want []int) {
			got, err := parseSkipIndices(raw)
			Expect(err).NotTo(HaveOccurred())

			keys := make([]int, 0, len(got))
			for k := range got {
				keys = append(keys, k)
			}

			Expect(keys).To(ConsistOf(want))
		},
		Entry("spaces", "1 3-5", []int{1, 3, 4, 5}),
		Entry("commas with spaces", "1, 3-5", []int{1, 3, 4, 5}),
		Entry("commas only", "1,3-5", []int{1, 3, 4, 5}),
		Entry("empty", "", []int{}),
	)

	It("rejects anything else", func() {
		_, err := parseSkipIndices("1, x")
		Expect(err).To(HaveOccurred())
	})

	It("accepts a range up to the cap", func() {
		got, err := parseSkipIndices("1-1000")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(HaveLen(1000))
	})

	DescribeTable("rejects ranges that exceed the total index cap",
		func(raw string) {
			_, err := parseSkipIndices(raw)
			Expect(err).To(HaveOccurred())

			var userErr *messages.UserErr
			Expect(err).To(BeAssignableToTypeOf(userErr))
		},
		Entry("single range over cap", "1-1001"),
		Entry("huge single range", "1-1000000000"),
		Entry("chained ranges over cap", "1-500 501-1000 1001-1500"),
		Entry("overlapping chained ranges over cap", "1-500 1-500 1-500"),
	)
})

type artworkSearchStubStore struct {
	store.Store
	called     bool
	lastFilter store.ArtworkFilter
	lastOpts   store.ArtworkSearchOptions
	artwork    *store.Artwork
}

func (s *artworkSearchStubStore) SearchArtworks(_ context.Context, filter store.ArtworkFilter, opts ...store.ArtworkSearchOptions) ([]*store.Artwork, error) {
	s.called = true
	s.lastFilter = filter
	if len(opts) > 0 {
		s.lastOpts = opts[0]
	}

	return nil, nil
}

func (s *artworkSearchStubStore) Artwork(_ context.Context, _ int, _ string) (*store.Artwork, error) {
	if s.artwork == nil {
		return nil, store.ErrArtworkNotFound
	}

	return s.artwork, nil
}

var _ = Describe("leaderboard and search commands", func() {
	const (
		guildID   snowflake.ID = 2000
		channelID snowflake.ID = 3000
	)

	var (
		client  *disgobot.Client
		rec     *gumitest.Recorder
		st      *artworkSearchStubStore
		router  *gumi.Router
		lastErr error
		nextUID snowflake.ID = 4200
	)

	BeforeEach(func() {
		client, rec = gumitest.NewClient()
		st = &artworkSearchStubStore{}
		lastErr = nil

		client.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":       channelID.String(),
			"type":     discord.ChannelTypeGuildText,
			"guild_id": guildID.String(),
			"name":     "general",
		}))

		router = gumi.New(gumi.Config{
			PrefixResolver: func(*disgobot.Client, snowflake.ID, snowflake.ID) []string {
				return []string{"bt!"}
			},
			ErrorHandler: func(_ *gumi.Context, err error) {
				lastErr = err
			},
		})

		b := &bot.Bot{Router: router, Store: st}
		router.MustRegister(artworksGroup(b)...)
	})

	It("sets min 1 and max 100 on the slash limit options for leaderboard and search", func() {
		global, _ := router.ApplicationCommands()

		limits := make(map[string]discord.ApplicationCommandOptionInt)
		for _, raw := range global {
			slash, ok := raw.(discord.SlashCommandCreate)
			if !ok {
				continue
			}

			for _, opt := range slash.Options {
				intOpt, ok := opt.(discord.ApplicationCommandOptionInt)
				if ok && intOpt.Name == "limit" {
					limits[slash.Name] = intOpt
				}
			}
		}

		for _, name := range []string{"leaderboard", "search"} {
			opt, ok := limits[name]
			Expect(ok).To(BeTrue(), name)
			Expect(opt.MinValue).NotTo(BeNil(), name)
			Expect(*opt.MinValue).To(Equal(1), name)
			Expect(opt.MaxValue).NotTo(BeNil(), name)
			Expect(*opt.MaxValue).To(Equal(100), name)
		}
	})

	DescribeTable("rejects non-positive limits on prefix leaderboard and search",
		func(content string) {
			nextUID++
			msg := gumitest.Message(client, guildID, channelID, nextUID, content)
			router.HandleMessage(msg)

			Expect(lastErr).To(HaveOccurred())
			_, ok := gumi.UserMessageOf(lastErr)
			Expect(ok).To(BeTrue())
			Expect(st.called).To(BeFalse())
		},
		Entry("leaderboard zero", "bt!leaderboard 0"),
		Entry("leaderboard negative", "bt!leaderboard -5"),
		Entry("search zero", "bt!search artist 0"),
		Entry("search negative", "bt!search artist -5"),
	)

	It("preserves dollar signs in search queries and defers slash requests after validating limit", func() {
		nextUID++
		ev := gumitest.Command(nextUID, "search",
			gumitest.String("query", "$100"),
			gumitest.Int("limit", 10),
		).InGuild(guildID, channelID).Event(client)

		router.HandleInteraction(ev)

		Expect(st.called).To(BeTrue())
		Expect(st.lastFilter.Query).To(Equal("$100"))
		Expect(st.lastOpts.Limit).To(Equal(int64(10)))
		Expect(rec.ResponseTypes()).To(ContainElement(discord.InteractionResponseTypeDeferredCreateMessage))
	})

	It("defers /leaderboard after validating limit and rejects invalid limits without deferring", func() {
		nextUID++
		bad := gumitest.Command(nextUID, "leaderboard", gumitest.Int("limit", 0)).
			InGuild(guildID, channelID).Event(client)
		router.HandleInteraction(bad)

		Expect(lastErr).To(HaveOccurred())
		Expect(st.called).To(BeFalse())
		Expect(rec.ResponseTypes()).To(BeEmpty())

		lastErr = nil
		nextUID++
		good := gumitest.Command(nextUID, "leaderboard", gumitest.Int("limit", 5)).
			InGuild(guildID, channelID).Event(client)
		router.HandleInteraction(good)

		Expect(lastErr).NotTo(HaveOccurred())
		Expect(st.called).To(BeTrue())
		Expect(rec.ResponseTypes()).To(ContainElement(discord.InteractionResponseTypeDeferredCreateMessage))
	})

	It("returns a valid embed for /artwork when the artwork has no images", func() {
		st.artwork = &store.Artwork{
			ID:     77,
			Title:  "No Image Art",
			Author: "Artist",
			URL:    "https://example.com/77",
			Images: nil,
		}

		nextUID++
		ev := gumitest.Command(nextUID, "artwork", gumitest.String("query", "77")).
			InGuild(guildID, channelID).Event(client)
		router.HandleInteraction(ev)

		Expect(lastErr).NotTo(HaveOccurred())
		Expect(rec.Responses()).To(HaveLen(1))

		embeds, ok := rec.Responses()[0]["embeds"].([]any)
		Expect(ok).To(BeTrue())
		Expect(embeds).To(HaveLen(1))

		emb := embeds[0].(map[string]any)
		Expect(emb["title"]).To(Equal("No Image Art"))
		Expect(emb).NotTo(HaveKey("image"))
	})
})

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type shareStubStore struct {
	store.Store
	guild *store.Guild
	user  *store.User
}

func (s *shareStubStore) Guild(_ context.Context, _ string) (*store.Guild, error) {
	return s.guild, nil
}

func (s *shareStubStore) User(_ context.Context, _ string) (*store.User, error) {
	return s.user, nil
}

type shareStubArtwork struct {
	id     string
	images int
}

func (*shareStubArtwork) StoreArtwork() *store.Artwork { return &store.Artwork{} }

func (a *shareStubArtwork) Render(_ context.Context) (artworks.Rendered, error) {
	imgs := make([]artworks.RenderedImage, a.images)
	for i := range imgs {
		imgs[i] = artworks.RenderedImage{Preview: "https://example.com/img.png"}
	}

	return artworks.Rendered{
		Title:  "Art " + a.id,
		URL:    "https://example.com/" + a.id,
		Images: imgs,
	}, nil
}

func (a *shareStubArtwork) ID() string  { return a.id }
func (a *shareStubArtwork) URL() string { return "https://example.com/" + a.id }
func (a *shareStubArtwork) Len() int    { return a.images }

type shareStubProvider struct {
	url string
	art *shareStubArtwork
}

func (p *shareStubProvider) Match(u string) (string, bool) {
	if u == p.url {
		return p.art.id, true
	}

	return "", false
}

func (p *shareStubProvider) Find(_ context.Context, _ string) (artworks.Artwork, error) {
	return p.art, nil
}

func (*shareStubProvider) Info() artworks.Info {
	return artworks.Info{Key: "stub", Label: "Stub"}
}

var _ = Describe("slash /share embed caching", func() {
	const (
		guildID   snowflake.ID = 2000
		channelID snowflake.ID = 3000
		ackMsgID  snowflake.ID = 7777
		artURL                 = "https://example.com/art/1"
	)

	var (
		client     *disgobot.Client
		rec        *gumitest.Recorder
		fakeSender *sender.FakeSender
		ec         *cache.EmbedCache
		router     *gumi.Router
		lastErr    error
		nextUID    snowflake.ID = 4300
	)

	BeforeEach(func() {
		client, rec = gumitest.NewClient()
		fakeSender = sender.NewFake()
		ec = cache.NewEmbedCache()
		lastErr = nil

		st := &shareStubStore{
			guild: &store.Guild{
				ID:      guildID.String(),
				Posting: store.Posting{Limit: 10},
			},
			user: &store.User{ID: "0"},
		}

		router = gumi.New(gumi.Config{
			PrefixResolver: func(*disgobot.Client, snowflake.ID, snowflake.ID) []string {
				return []string{"bt!"}
			},
			ErrorHandler: func(_ *gumi.Context, err error) {
				lastErr = err
			},
		})

		b := &bot.Bot{
			Router:     router,
			Store:      st,
			Sender:     fakeSender,
			EmbedCache: ec,
		}
		b.AddProvider(&shareStubProvider{
			url: artURL,
			art: &shareStubArtwork{id: "1", images: 2},
		})
		router.MustRegister(artworksGroup(b)...)
	})

	It("caches the real ack message ID as parent instead of Interaction.ID()", func() {
		client.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/messages/@original") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     http.StatusText(http.StatusOK),
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body: io.NopCloser(strings.NewReader(
						`{"id":"` + ackMsgID.String() + `","channel_id":"` + channelID.String() + `"}`,
					)),
					Request: req,
				}, nil
			}

			return rec.RoundTrip(req)
		})

		nextUID++
		inter := gumitest.Command(nextUID, "share", gumitest.String("url", artURL)).
			InGuild(guildID, channelID)
		inter.Payload()["id"] = "999999"
		ev := inter.Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).NotTo(HaveOccurred())
		Expect(fakeSender.ComplexSent()).To(HaveLen(2))

		_, hasSynthetic := ec.Get(channelID.String(), ev.Interaction.ID().String())
		Expect(hasSynthetic).To(BeFalse())

		parent, ok := ec.Get(channelID.String(), ackMsgID.String())
		Expect(ok).To(BeTrue())
		Expect(parent.IsParent).To(BeTrue())
		Expect(parent.AuthorID).To(Equal(nextUID.String()))
		Expect(parent.Children).To(HaveLen(2))

		for _, sent := range fakeSender.ComplexSent() {
			child, ok := ec.Get(channelID.String(), sent.Sent.ID.String())
			Expect(ok).To(BeTrue())
			Expect(child.IsParent).To(BeFalse())
			Expect(child.AuthorID).To(Equal(nextUID.String()))
		}
	})

	It("falls back to CacheCrossposts when GetInteractionResponse fails", func() {
		client.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/messages/@original") {
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Status:     http.StatusText(http.StatusInternalServerError),
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{}`)),
					Request:    req,
				}, nil
			}

			return rec.RoundTrip(req)
		})

		nextUID++
		inter := gumitest.Command(nextUID, "share", gumitest.String("url", artURL)).
			InGuild(guildID, channelID)
		inter.Payload()["id"] = "999999"
		ev := inter.Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).NotTo(HaveOccurred())
		Expect(fakeSender.ComplexSent()).To(HaveLen(2))

		_, hasSynthetic := ec.Get(channelID.String(), ev.Interaction.ID().String())
		Expect(hasSynthetic).To(BeFalse())

		for _, sent := range fakeSender.ComplexSent() {
			child, ok := ec.Get(channelID.String(), sent.Sent.ID.String())
			Expect(ok).To(BeTrue())
			Expect(child.IsParent).To(BeFalse())
			Expect(child.AuthorID).To(Equal(nextUID.String()))
		}
	})

	It("still caches sent embeds via CacheCrossposts when shareAck fails", func() {
		client.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodPatch && strings.HasSuffix(req.URL.Path, "/messages/@original") {
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Status:     http.StatusText(http.StatusInternalServerError),
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{}`)),
					Request:    req,
				}, nil
			}

			return rec.RoundTrip(req)
		})

		nextUID++
		inter := gumitest.Command(nextUID, "share", gumitest.String("url", artURL)).
			InGuild(guildID, channelID)
		inter.Payload()["id"] = "999999"
		ev := inter.Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).To(HaveOccurred())
		Expect(fakeSender.ComplexSent()).To(HaveLen(2))

		_, hasSynthetic := ec.Get(channelID.String(), ev.Interaction.ID().String())
		Expect(hasSynthetic).To(BeFalse())

		for _, sent := range fakeSender.ComplexSent() {
			child, ok := ec.Get(channelID.String(), sent.Sent.ID.String())
			Expect(ok).To(BeTrue())
			Expect(child.IsParent).To(BeFalse())
			Expect(child.AuthorID).To(Equal(nextUID.String()))
		}
	})

	It("uses a fresh 5s timeout derived from ctx.Context() for GetInteractionResponse", func() {
		var (
			gotDeadline bool
			remaining   time.Duration
		)

		client.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/messages/@original") {
				if dl, ok := req.Context().Deadline(); ok {
					gotDeadline = true
					remaining = time.Until(dl)
				}

				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     http.StatusText(http.StatusOK),
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body: io.NopCloser(strings.NewReader(
						`{"id":"` + ackMsgID.String() + `","channel_id":"` + channelID.String() + `"}`,
					)),
					Request: req,
				}, nil
			}

			return rec.RoundTrip(req)
		})

		nextUID++
		inter := gumitest.Command(nextUID, "share", gumitest.String("url", artURL)).
			InGuild(guildID, channelID)
		inter.Payload()["id"] = "999999"
		ev := inter.Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).NotTo(HaveOccurred())
		Expect(gotDeadline).To(BeTrue())
		Expect(remaining).To(BeNumerically(">", 0))
		Expect(remaining).To(BeNumerically("<=", 6*time.Second))

		parent, ok := ec.Get(channelID.String(), ackMsgID.String())
		Expect(ok).To(BeTrue())
		Expect(parent.IsParent).To(BeTrue())
	})
})
