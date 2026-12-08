package repost

import (
	"context"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestRepost(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Repost Suite")
}

var _ = Describe("Memory store", func() {
	var (
		ctx   context.Context
		mem   *Memory
		clock time.Time
	)

	BeforeEach(func() {
		ctx = context.Background()
		clock = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
		mem = NewMemory()
		mem.now = func() time.Time { return clock }
	})

	It("records once and returns the original without overwriting", func() {
		first := Record{
			GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:1",
			URL: "https://x.com/a/status/1", MessageID: "m1",
		}

		existing, recorded, err := mem.Record(ctx, first, ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(recorded).To(BeTrue())
		Expect(existing).To(BeNil())

		second := first
		second.MessageID = "m2"

		existing, recorded, err = mem.Record(ctx, second, ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(recorded).To(BeFalse())
		Expect(existing).NotTo(BeNil())
		Expect(existing.MessageID).To(Equal("m1"))
	})

	It("keeps channel scope isolated and shares server scope across channels", func() {
		rec := Record{
			GuildID: "g1", ChannelID: "c1", SourceKey: "pixiv:42",
			URL: "https://pixiv.net/artworks/42", MessageID: "m1",
		}

		_, recorded, err := mem.Record(ctx, rec, ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(recorded).To(BeTrue())

		_, err = mem.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c2", SourceKey: "pixiv:42", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(ErrNotFound))

		found, err := mem.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c2", SourceKey: "pixiv:42", Scope: ScopeServer, TTL: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		Expect(found.ChannelID).To(Equal("c1"))
		Expect(found.MessageID).To(Equal("m1"))

		// Switching to server scope prevents recording a duplicate in another channel.
		other := rec
		other.ChannelID = "c2"
		other.MessageID = "m2"
		existing, recorded, err := mem.Record(ctx, other, ScopeServer, time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(recorded).To(BeFalse())
		Expect(existing.ChannelID).To(Equal("c1"))
	})

	It("expires records and honors shorter TTLs immediately", func() {
		rec := Record{
			GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:9",
			URL: "https://x.com/a/status/9", MessageID: "m1",
		}

		_, recorded, err := mem.Record(ctx, rec, ScopeChannel, 24*time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(recorded).To(BeTrue())

		clock = clock.Add(2 * time.Hour)

		// Still active under 24h, expired under a newly shortened 1h TTL.
		found, err := mem.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:9", Scope: ScopeChannel, TTL: 24 * time.Hour})
		Expect(err).NotTo(HaveOccurred())
		Expect(found.MessageID).To(Equal("m1"))

		_, err = mem.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:9", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(ErrNotFound))

		// Re-recording under the shorter TTL replaces the stale entry.
		rec.MessageID = "m2"
		_, recorded, err = mem.Record(ctx, rec, ScopeChannel, time.Hour)
		Expect(err).NotTo(HaveOccurred())
		Expect(recorded).To(BeTrue())
	})

	It("deletes by message, channel and guild without touching other records", func() {
		entries := []Record{
			{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:1", MessageID: "m1"},
			{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:2", MessageID: "m1"},
			{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:3", MessageID: "m2"},
			{GuildID: "g1", ChannelID: "c2", SourceKey: "twitter:4", MessageID: "m3"},
			{GuildID: "g2", ChannelID: "c3", SourceKey: "twitter:5", MessageID: "m4"},
		}

		for _, e := range entries {
			_, recorded, err := mem.Record(ctx, e, ScopeChannel, time.Hour)
			Expect(err).NotTo(HaveOccurred())
			Expect(recorded).To(BeTrue())
		}

		Expect(mem.DeleteByMessages(ctx, "c1", "m1")).To(Succeed())

		_, err := mem.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:1", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(ErrNotFound))
		_, err = mem.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:2", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(ErrNotFound))

		// Other message in same channel survives.
		found, err := mem.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:3", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		Expect(found.MessageID).To(Equal("m2"))

		Expect(mem.DeleteByChannel(ctx, "c1")).To(Succeed())
		_, err = mem.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c1", SourceKey: "twitter:3", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(ErrNotFound))

		Expect(mem.DeleteByGuild(ctx, "g1")).To(Succeed())
		_, err = mem.Find(ctx, Lookup{GuildID: "g1", ChannelID: "c2", SourceKey: "twitter:4", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).To(MatchError(ErrNotFound))

		// Other guild survives.
		found, err = mem.Find(ctx, Lookup{GuildID: "g2", ChannelID: "c3", SourceKey: "twitter:5", Scope: ScopeChannel, TTL: time.Hour})
		Expect(err).NotTo(HaveOccurred())
		Expect(found.MessageID).To(Equal("m4"))
	})
})
