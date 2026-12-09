package commands

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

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

type bookmarkStubStore struct {
	store.Store
	called     bool
	lastFilter store.BookmarkFilter
}

func (s *bookmarkStubStore) ListBookmarks(_ context.Context, _ string, filter store.BookmarkFilter, _ store.Order, _ ...store.BookmarkListOptions) ([]*store.Bookmark, error) {
	s.called = true
	s.lastFilter = filter

	return nil, nil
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
		client  *disgobot.Client
		st      *bookmarkStubStore
		router  *gumi.Router
		lastErr error
	)

	BeforeEach(func() {
		client, _ = gumitest.NewClient()
		lastErr = nil
		st = &bookmarkStubStore{}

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

		client.Rest.HTTPClient().Transport = &sauceTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				switch {
				case strings.HasSuffix(req.URL.Path, "/callback"):
					return &http.Response{
						StatusCode: http.StatusNoContent,
						Status:     http.StatusText(http.StatusNoContent),
						Header:     http.Header{"Content-Type": {"application/json"}},
						Body:       io.NopCloser(strings.NewReader("")),
						Request:    req,
					}, nil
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
					return sauceJSONResp(req, http.StatusOK, make(map[string]any)), nil
				}
			},
		}

		router = gumi.New(gumi.Config{
			ErrorHandler: func(_ *gumi.Context, err error) {
				lastErr = err
			},
		})

		b := &bot.Bot{Router: router, Store: st}
		router.MustRegister(userGroup(b)...)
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

		It("allows mode:nsfw and defaults to all in DMs", func() {
			invoke(dmChanID, true, "nsfw")
			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterUnsafe))

			st.called = false
			invoke(dmChanID, true, "")
			Expect(st.called).To(BeTrue())
			Expect(st.lastFilter).To(Equal(store.BookmarkFilterAll))
		})
	})
})
