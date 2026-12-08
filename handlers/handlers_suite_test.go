package handlers

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/internal/cache"
	"github.com/VTGare/boe-tea-go/internal/sender"
	"github.com/VTGare/boe-tea-go/repost"
	"github.com/VTGare/boe-tea-go/store"
	"github.com/VTGare/gumi/v2"
	"github.com/VTGare/gumi/v2/middleware"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/snowflake/v2"
	"go.uber.org/zap"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestHandlers(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Handlers Suite")
}

var _ = Describe("Recover middleware", func() {
	It("converts panics into PanicError", func() {
		mw := middleware.Recover()

		err := mw(func(*gumi.Context) error {
			panic("boom")
		})(&gumi.Context{})

		var panicErr *gumi.PanicError

		Expect(errors.As(err, &panicErr)).To(BeTrue())
		Expect(panicErr.Value).To(Equal("boom"))
	})

	It("passes handler results through", func() {
		mw := middleware.Recover()

		Expect(mw(func(*gumi.Context) error {
			return nil
		})(&gumi.Context{})).To(BeNil())
	})
})

var _ = Describe("OnError", func() {
	var b *bot.Bot

	BeforeEach(func() {
		logger := zap.NewExample().Sugar()
		b = &bot.Bot{Log: logger}
	})

	It("survives a nil context", func() {
		Expect(func() {
			OnError(b)(nil, errors.New("boom"))
		}).NotTo(Panic())
	})

	It("logs panics without replying", func() {
		Expect(func() {
			OnError(b)(&gumi.Context{}, &gumi.PanicError{Value: "boom"})
		}).NotTo(Panic())
	})

	It("swallows silent check errors", func() {
		Expect(func() {
			OnError(b)(&gumi.Context{}, &gumi.CheckError{Check: "owner_only", Silent: true})
		}).NotTo(Panic())
	})
})

var _ = Describe("hasPrefix", func() {
	DescribeTable("default prefixes",
		func(content string, want bool) {
			Expect(hasPrefix(&store.Guild{Prefix: "bt!"}, content)).To(Equal(want))
		},
		Entry("bt with a space", "bt https://x.com/a/status/1", true),
		Entry("unknown command", "bt!ignore https://x.com/a/status/1", true),
		Entry("any case", "BT.https://x.com/a/status/1", true),
		Entry("plain link", "https://x.com/a/status/1", false),
		Entry("prefix mid-message", "look https://x.com/a/status/1 bt", false),
	)

	It("only accepts a custom prefix when one is set", func() {
		g := &store.Guild{Prefix: "!"}

		Expect(hasPrefix(g, "! https://x.com/a/status/1")).To(BeTrue())
		Expect(hasPrefix(g, "bt https://x.com/a/status/1")).To(BeFalse())
	})
})

var _ = Describe("Repost cleanup handlers", func() {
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
			Log:        zap.NewNop().Sugar(),
			Context:    ctx,
			Reposts:    reposts,
			EmbedCache: cache.NewEmbedCache(),
			Sender:     fake,
		}
	})

	It("removes a repost on message delete even without an EmbedCache entry", func() {
		_, ok, err := reposts.Record(ctx, repost.Record{
			GuildID: "100", ChannelID: "200", SourceKey: "twitter:1", MessageID: "300",
		}, repost.ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())

		OnMessageRemove(b)(&events.MessageDelete{
			GenericMessage: &events.GenericMessage{
				ChannelID: snowflake.ID(200),
				MessageID: snowflake.ID(300),
			},
		})

		_, err = reposts.Find(ctx, repost.Lookup{
			GuildID: "100", ChannelID: "200", SourceKey: "twitter:1", Scope: repost.ScopeChannel, TTL: time.Hour,
		})
		Expect(err).To(MatchError(repost.ErrNotFound))
	})

	It("keeps the original repost when a reposter deletes their repost message", func() {
		_, ok, err := reposts.Record(ctx, repost.Record{
			GuildID: "100", ChannelID: "200", SourceKey: "twitter:1", MessageID: "300",
		}, repost.ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())

		// Reposter's message (301) had an embed sent in notify mode and cached.
		b.EmbedCache.Set("999", "200", "301", true, &cache.MessageInfo{
			ChannelID: "200", MessageID: "302", ArtworkID: "1",
		})

		OnMessageRemove(b)(&events.MessageDelete{
			GenericMessage: &events.GenericMessage{
				ChannelID: snowflake.ID(200),
				MessageID: snowflake.ID(301),
			},
		})

		// Original record pointing to message 300 stays intact.
		found, err := reposts.Find(ctx, repost.Lookup{
			GuildID: "100", ChannelID: "200", SourceKey: "twitter:1", Scope: repost.ScopeChannel, TTL: time.Hour,
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(found.MessageID).To(Equal("300"))
		Expect(fake.Deleted).To(HaveLen(1))
	})

	It("cleans up crossposted child reposts when the parent message is deleted", func() {
		_, ok, err := reposts.Record(ctx, repost.Record{
			GuildID: "100", ChannelID: "200", SourceKey: "twitter:1", MessageID: "300",
		}, repost.ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())

		_, ok, err = reposts.Record(ctx, repost.Record{
			GuildID: "101", ChannelID: "201", SourceKey: "twitter:1", MessageID: "400",
		}, repost.ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(ok).To(BeTrue())

		b.EmbedCache.Set("999", "200", "300", true, &cache.MessageInfo{
			ChannelID: "201", MessageID: "400", ArtworkID: "1",
		})

		OnMessageRemove(b)(&events.MessageDelete{
			GenericMessage: &events.GenericMessage{
				ChannelID: snowflake.ID(200),
				MessageID: snowflake.ID(300),
			},
		})

		_, err = reposts.Find(ctx, repost.Lookup{GuildID: "100", ChannelID: "200", SourceKey: "twitter:1", Scope: repost.ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(repost.ErrNotFound))
		_, err = reposts.Find(ctx, repost.Lookup{GuildID: "101", ChannelID: "201", SourceKey: "twitter:1", Scope: repost.ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(repost.ErrNotFound))
	})

	It("cleans up reposts on channel delete and guild leave", func() {
		_, _, err := reposts.Record(ctx, repost.Record{
			GuildID: "100", ChannelID: "200", SourceKey: "twitter:1", MessageID: "300",
		}, repost.ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())

		_, _, err = reposts.Record(ctx, repost.Record{
			GuildID: "100", ChannelID: "201", SourceKey: "twitter:2", MessageID: "301",
		}, repost.ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())

		OnChannelDelete(b)(&events.GuildChannelDelete{
			GenericGuildChannel: &events.GenericGuildChannel{
				GuildID:   snowflake.ID(100),
				ChannelID: snowflake.ID(200),
			},
		})

		_, err = reposts.Find(ctx, repost.Lookup{GuildID: "100", ChannelID: "200", SourceKey: "twitter:1", Scope: repost.ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(repost.ErrNotFound))

		OnGuildLeave(b)(&events.GuildLeave{
			GenericGuild: &events.GenericGuild{GuildID: snowflake.ID(100)},
		})

		_, err = reposts.Find(ctx, repost.Lookup{GuildID: "100", ChannelID: "201", SourceKey: "twitter:2", Scope: repost.ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(repost.ErrNotFound))
	})
})
