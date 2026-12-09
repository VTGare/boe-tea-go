package commands

import (
	"context"

	"github.com/VTGare/boe-tea-go/bot"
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
}

func (s *artworkSearchStubStore) SearchArtworks(_ context.Context, filter store.ArtworkFilter, opts ...store.ArtworkSearchOptions) ([]*store.Artwork, error) {
	s.called = true
	s.lastFilter = filter
	if len(opts) > 0 {
		s.lastOpts = opts[0]
	}

	return nil, nil
}

var _ = Describe("leaderboard and search commands", func() {
	const (
		guildID   snowflake.ID = 2000
		channelID snowflake.ID = 3000
	)

	var (
		client  *disgobot.Client
		st      *artworkSearchStubStore
		router  *gumi.Router
		lastErr error
		nextUID snowflake.ID = 4200
	)

	BeforeEach(func() {
		client, _ = gumitest.NewClient()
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

	It("preserves dollar signs in search queries", func() {
		nextUID++
		ev := gumitest.Command(nextUID, "search",
			gumitest.String("query", "$100"),
			gumitest.Int("limit", 10),
		).InGuild(guildID, channelID).Event(client)

		router.HandleInteraction(ev)

		Expect(st.called).To(BeTrue())
		Expect(st.lastFilter.Query).To(Equal("$100"))
		Expect(st.lastOpts.Limit).To(Equal(int64(10)))
	})
})
