package post

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/artworks/pixiv"
	"github.com/VTGare/boe-tea-go/artworks/render"
	"github.com/VTGare/boe-tea-go/artworks/twitter"
	"github.com/VTGare/boe-tea-go/internal/sender"
	"github.com/VTGare/boe-tea-go/internal/spool"
	"github.com/VTGare/boe-tea-go/repost"
	"github.com/VTGare/boe-tea-go/store"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Generating messages", func() {
	It("returns no bundles without artworks", func() {
		poster := &Poster{}

		built, err := poster.buildMessages(context.Background(), &store.Guild{}, nil, Post{}, runOpts{})
		defer built.Close()

		Expect(err).NotTo(HaveOccurred())
		Expect(built.bundles).To(BeEmpty())
	})
})

var _ = Describe("Skipping the first page", func() {
	var (
		twitterArtwork *twitter.Artwork
		pixivArtwork   = &pixiv.Artwork{}
		guild          = &store.Guild{Posting: store.Posting{SkipFirstTweet: true}}
	)

	BeforeEach(func() {
		guild = &store.Guild{Posting: store.Posting{SkipFirstTweet: true}}
		twitterArtwork = &twitter.Artwork{Photos: []string{"https://test.com/1.png"}}
	})

	It("should skip first if Twitter", func() {
		Expect(skipFirst(guild, twitterArtwork, runOpts{})).To(BeTrue())
	})

	It("shouldn't skip first if Twitter and command", func() {
		Expect(skipFirst(guild, twitterArtwork, runOpts{isCommand: true})).To(BeFalse())
	})

	It("should skip first if tweet has no images or videos", func() {
		twitterArtwork.Photos = []string{}
		Expect(skipFirst(guild, twitterArtwork, runOpts{})).To(BeTrue())
	})

	It("should skip first if tweet is NSFW", func() {
		twitterArtwork.NSFW = true
		Expect(skipFirst(guild, twitterArtwork, runOpts{})).To(BeTrue())
	})

	It("shouldn't skip first if SkipFirst setting is false", func() {
		guild.Posting.SkipFirstTweet = false
		Expect(skipFirst(guild, twitterArtwork, runOpts{})).To(BeFalse())
	})

	It("shouldn't skip first if tweet has video", func() {
		twitterArtwork.Videos = []twitter.Video{{}}
		Expect(skipFirst(guild, twitterArtwork, runOpts{})).To(BeFalse())
	})

	It("shouldn't skip first if Twitter and crosspost", func() {
		Expect(skipFirst(guild, twitterArtwork, runOpts{isCrosspost: true})).To(BeFalse())
	})

	It("shouldn't skip first if not Twitter", func() {
		Expect(skipFirst(guild, pixivArtwork, runOpts{})).To(BeFalse())
	})
})

var _ = Describe("Album limits", func() {
	artwork := []*discord.MessageCreate{{Content: "1"}, {Content: "2"}, {Content: "3"}, {Content: "4"}}

	bundles := func(sends ...[]*discord.MessageCreate) []render.Bundle {
		out := make([]render.Bundle, 0, len(sends))
		for ind, s := range sends {
			out = append(out, render.Bundle{ID: strconv.Itoa(ind), Sends: s})
		}

		return out
	}

	It("should return the same array if limit not exceeded", func() {
		result := applyLimit(bundles(artwork), 4)
		Expect(result[0].Sends).To(HaveLen(4))
	})

	It("should cut over limit if one artwork", func() {
		result := applyLimit(bundles(artwork), 2)
		Expect(result[0].Sends).To(HaveLen(2))
		Expect(result[0].Sends[0].Content).To(
			Equal("Album size `(4)` exceeds the server's limit `(2)`, album has been cut."),
		)
	})

	It("should cut all except first page if two artworks", func() {
		result := applyLimit(bundles(artwork, artwork), 2)
		Expect(result).To(HaveLen(2))
		Expect(result[0].Sends).To(HaveLen(1))
		Expect(result[1].Sends).To(HaveLen(1))
		Expect(result[0].Sends[0].Content).To(
			Equal("Album size `(8)` exceeds the server's limit `(2)`, only the first image of every artwork has been sent."),
		)
	})

	It("should cut all except first page ignoring limit if more than one artwork", func() {
		result := applyLimit(bundles(artwork, artwork, artwork), 2)
		Expect(result).Should(HaveLen(3))
		Expect(result[0].Sends[0].Content).To(
			Equal("Album size `(12)` exceeds the server's limit `(2)`, only the first image of every artwork has been sent."),
		)
	})

	It("should keep each bundle ID with its first page", func() {
		result := applyLimit(bundles(artwork, artwork), 2)
		Expect(result[0].ID).To(Equal("0"))
		Expect(result[1].ID).To(Equal("1"))
	})
})

var _ = Describe("Skipping pages", func() {
	artworks := []*discord.MessageCreate{
		{Content: "1"}, {Content: "2"}, {Content: "3"}, {Content: "4"},
	}

	It("should include first two", func() {
		result := applySkip(artworks, SkipFilter{
			Mode:    SkipModeInclude,
			Indices: map[int]struct{}{1: {}, 2: {}},
		})

		Expect(result).Should(And(
			HaveLen(2),
			ContainElements(&discord.MessageCreate{Content: "1"}, &discord.MessageCreate{Content: "2"}),
		))
	})

	It("should include last two", func() {
		result := applySkip(artworks, SkipFilter{
			Mode:    SkipModeInclude,
			Indices: map[int]struct{}{3: {}, 4: {}},
		})

		Expect(result).Should(And(
			HaveLen(2),
			ContainElements(&discord.MessageCreate{Content: "3"}, &discord.MessageCreate{Content: "4"}),
		))
	})

	It("should exclude last two", func() {
		result := applySkip(artworks, SkipFilter{
			Mode:    SkipModeExclude,
			Indices: map[int]struct{}{3: {}, 4: {}},
		})

		Expect(result).Should(And(
			HaveLen(2),
			ContainElements(&discord.MessageCreate{Content: "1"}, &discord.MessageCreate{Content: "2"}),
		))
	})

	It("shouldn't exclude anything", func() {
		result := applySkip(artworks, SkipFilter{
			Mode:    SkipModeExclude,
			Indices: map[int]struct{}{5: {}},
		})

		Expect(result).Should(And(
			HaveLen(4),
			ContainElements(
				&discord.MessageCreate{Content: "1"}, &discord.MessageCreate{Content: "2"},
				&discord.MessageCreate{Content: "3"}, &discord.MessageCreate{Content: "4"},
			),
		))
	})

	It("shouldn't include anything", func() {
		result := applySkip(artworks, SkipFilter{
			Mode:    SkipModeInclude,
			Indices: map[int]struct{}{5: {}},
		})

		Expect(result).Should(HaveLen(0))
	})
})

var _ = Describe("Imageless tweets", func() {
	var (
		poster   *Poster
		deps     *testDeps
		provider *twitterStubProvider
	)

	BeforeEach(func() {
		poster, deps = newTestPoster()
		provider = &twitterStubProvider{art: &twitter.Artwork{}}
		deps.match = matchProvider(provider)
	})

	It("drops imageless tweets outside commands", func() {
		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/t"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(BeEmpty())
		Expect(deps.fake.Complex).To(BeEmpty())
		Expect(deps.reposts.created()).To(BeEmpty())
	})

	It("serves imageless tweets from commands", func() {
		run := newTestRun("https://example.com/t")
		run.IsCommand = true

		sent, err := poster.Send(context.Background(), run)

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
	})

	It("still serves photo tweets outside commands", func() {
		provider.art = &twitter.Artwork{FullName: "smth", Photos: []string{"https://example.com/1.png"}}

		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/t"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
	})
})

func restError(status int) error {
	return &rest.Error{Response: &http.Response{StatusCode: status, Status: http.StatusText(status)}}
}

func restCodeError(status int, code rest.JSONErrorCode) error {
	return &rest.Error{
		Response: &http.Response{StatusCode: status, Status: http.StatusText(status)},
		Code:     code,
	}
}

var _ = Describe("Classify", func() {
	It("marks skips as no-perms", func() {
		Expect(classify(sender.ErrSkipped)).To(Equal(KindNoPerms))
	})

	It("marks forbidden responses as no-perms", func() {
		Expect(classify(restError(http.StatusForbidden))).To(Equal(KindNoPerms))
		Expect(classify(restError(http.StatusUnauthorized))).To(Equal(KindNoPerms))
	})

	It("marks everything else transient", func() {
		Expect(classify(restError(http.StatusInternalServerError))).To(Equal(KindTransient))
		Expect(classify(restError(http.StatusTooManyRequests))).To(Equal(KindTransient))
		Expect(classify(errors.New("boom"))).To(Equal(KindTransient))
	})

	It("wraps send failures with their kind and unwraps to the cause", func() {
		cause := restError(http.StatusForbidden)
		err := &Error{Kind: classify(cause), Cause: cause}

		Expect(err.Kind).To(Equal(KindNoPerms))

		var restErr *rest.Error
		Expect(errors.As(err, &restErr)).To(BeTrue())
	})
})

var _ = Describe("Missing send permissions", func() {
	var (
		poster *Poster
		deps   *testDeps
		guild  = &store.Guild{ID: testGuildID.String()}
	)

	BeforeEach(func() {
		poster, deps = newTestPoster()
		_ = deps
	})

	It("skips the fetch without permissions", func() {
		deps.fake.ChannelPerms = false

		results, err := poster.fetch(context.Background(), guild, testChannelID, nil, runOpts{})

		Expect(err).NotTo(HaveOccurred())
		Expect(results.items).To(BeEmpty())
		Expect(results.reposts).To(BeEmpty())
	})

	It("returns empty results with permissions and no urls", func() {
		results, err := poster.fetch(context.Background(), guild, testChannelID, nil, runOpts{})

		Expect(err).NotTo(HaveOccurred())
		Expect(results.items).To(BeEmpty())
	})
})

var _ = Describe("Delivering artwork", func() {
	var (
		poster *Poster
		deps   *testDeps
		guild  = &store.Guild{ID: testGuildID.String(), Posting: store.Posting{Limit: 10}}
		run    = newTestRun()
	)

	BeforeEach(func() {
		poster, deps = newTestPoster()
		_ = deps
	})

	It("records one bundle per artwork with its artwork ID", func() {
		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "a", images: 1},
			&stubArtwork{id: "b", images: 2},
		), run, runOpts{})

		Expect(err).NotTo(HaveOccurred())
		Expect(delivered.pages).To(HaveLen(3))
		Expect(delivered.pages[0].info.ArtworkID).To(Equal("a"))
		Expect(delivered.pages[1].info.ArtworkID).To(Equal("b"))
		Expect(delivered.pages[2].info.ArtworkID).To(Equal("b"))
		Expect(deps.fake.Complex).To(HaveLen(3))
		Expect(deps.fake.Complex[0].ChannelID).To(Equal(testChannelID))
	})

	It("drops every message when the sender skips", func() {
		deps.fake.Skip = true

		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "a", images: 1},
		), run, runOpts{})

		Expect(err).NotTo(HaveOccurred())
		Expect(delivered.pages).To(BeEmpty())
		Expect(deps.fake.Complex).To(BeEmpty())
	})

	It("joins send failures instead of swallowing them", func() {
		deps.fake.SendErr = errors.New("boom")

		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "a", images: 1},
		), run, runOpts{})

		Expect(err).To(HaveOccurred())
		Expect(delivered.pages).To(BeEmpty())
	})

	It("adds bookmark reactions in finalize when the guild wants them", func() {
		guild.Posting.Reactions = true
		defer func() { guild.Posting.Reactions = false }()

		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "a", images: 1},
		), run, runOpts{})

		Expect(err).NotTo(HaveOccurred())
		Expect(deps.fake.Reactions).To(BeEmpty())

		fetched := fetchResults{items: testItems(&stubArtwork{id: "a", images: 1})}

		Expect(poster.finalize(context.Background(), guild, testChannelID, run, delivered.pages, fetched, runOpts{})).To(Succeed())
		Expect(deps.fake.Reactions).To(HaveLen(2))
	})

	It("references the triggering message on every page", func() {
		_, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "a", images: 1},
		), run, runOpts{})

		Expect(err).NotTo(HaveOccurred())
		Expect(deps.fake.Complex).To(HaveLen(1))
		Expect(*deps.fake.Complex[0].Message.MessageReference.MessageID).To(Equal(testMessageID))
	})
})

var _ = Describe("Repost notices", func() {
	var (
		poster *Poster
		deps   *testDeps
		guild  = &store.Guild{ID: testGuildID.String(), Repost: store.Repost{Mode: store.RepostStrict}}
		run    = newTestRun()
		hits   = []repostHit{{
			record: &repost.Record{
				GuildID:   testGuildID.String(),
				ChannelID: testChannelID.String(),
				SourceKey: "stub:a",
				URL:       "https://example.com/a",
				MessageID: "999",
				PostedAt:  time.Now().Add(-3 * time.Hour),
				ExpiresAt: time.Now().Add(time.Hour),
			},
			providerLabel: "Stub",
		}}
	)

	BeforeEach(func() {
		poster, deps = newTestPoster()
	})

	It("deletes the original, mentions the author, sends the notice, and expires it", func() {
		Expect(poster.notifyReposts(context.Background(), guild, run, hits, 1)).To(Succeed())

		Expect(deps.fake.Deleted).To(HaveLen(1))
		Expect(deps.fake.Deleted[0].MessageID).To(Equal(testMessageID))
		Expect(deps.fake.Complex).To(HaveLen(1))
		Expect(deps.fake.Complex[0].Message.Content).To(Equal("<@401>"))
		Expect(deps.fake.Complex[0].Message.MessageReference).To(BeNil())
		Expect(deps.fake.Complex[0].Message.Embeds).To(HaveLen(1))
		embed := deps.fake.Complex[0].Message.Embeds[0]
		Expect(embed.Title).To(BeEmpty())
		Expect(embed.Footer).To(BeNil())
		Expect(embed.Timestamp).To(BeNil())
		Expect(embed.Description).To(ContainSubstring("**Already posted here**"))
		Expect(embed.Description).To(ContainSubstring("\n-# "))
		Expect(embed.Description).To(ContainSubstring("posted <t:"))
		Expect(embed.Description).To(ContainSubstring("expires <t:"))
		Expect(embed.Description).To(ContainSubstring("disappears in 15s"))
		Expect(deps.fake.Expired).To(HaveLen(1))
	})

	It("replies to the triggering message in notify mode", func() {
		notifyGuild := &store.Guild{ID: testGuildID.String(), Repost: store.Repost{Mode: store.RepostNotify}}

		Expect(poster.notifyReposts(context.Background(), notifyGuild, run, hits, 1)).To(Succeed())

		Expect(deps.fake.Deleted).To(BeEmpty())
		Expect(deps.fake.Complex).To(HaveLen(1))
		Expect(deps.fake.Complex[0].Message.Content).To(BeEmpty())
		Expect(deps.fake.Complex[0].Message.MessageReference).NotTo(BeNil())
		Expect(*deps.fake.Complex[0].Message.MessageReference.MessageID).To(Equal(testMessageID))
		Expect(deps.fake.Expired).To(HaveLen(1))
	})

	It("keeps the original and replies when channel ManageMessages is denied", func() {
		deps.fake.DeniedPerms = discord.PermissionManageMessages

		Expect(poster.notifyReposts(context.Background(), guild, run, hits, 1)).To(Succeed())

		Expect(deps.fake.Deleted).To(BeEmpty())
		Expect(deps.fake.Complex).To(HaveLen(1))
		Expect(deps.fake.Complex[0].Message.MessageReference).NotTo(BeNil())
		Expect(deps.fake.Expired).To(HaveLen(1))
	})

	It("keeps the original when ViewChannel is denied and checks ViewChannel with ManageMessages", func() {
		recSender := &permRecordingSender{
			FakeSender: sender.NewFake(),
		}
		recSender.DeniedPerms = discord.PermissionViewChannel
		poster.deps.Sender = recSender

		Expect(poster.notifyReposts(context.Background(), guild, run, hits, 1)).To(Succeed())

		Expect(recSender.Deleted).To(BeEmpty())
		Expect(recSender.Complex).To(HaveLen(1))
		Expect(recSender.Complex[0].Message.MessageReference).NotTo(BeNil())

		checks := recSender.permChecks()
		Expect(checks).To(HaveLen(1))
		Expect(checks[0].perms).To(Equal(discord.PermissionViewChannel | discord.PermissionManageMessages))
	})

	It("shows the original channel when detected across channels in server scope", func() {
		crossHit := []repostHit{{
			record: &repost.Record{
				GuildID:   testGuildID.String(),
				ChannelID: crossChannel.String(),
				SourceKey: "stub:a",
				URL:       "https://example.com/a",
				MessageID: "999",
				ExpiresAt: time.Now().Add(time.Hour),
			},
			providerLabel: "Stub",
		}}

		Expect(poster.notifyReposts(context.Background(), guild, run, crossHit, 1)).To(Succeed())
		Expect(deps.fake.Complex[0].Message.Embeds[0].Description).To(ContainSubstring("<#202>"))
	})

	It("shows per-item expiry and stays under Discord limits with more than 25 reposts", func() {
		many := make([]repostHit, 40)
		for i := range many {
			many[i] = repostHit{
				record: &repost.Record{
					GuildID:   testGuildID.String(),
					ChannelID: testChannelID.String(),
					SourceKey: "stub:" + strconv.Itoa(i),
					URL:       "https://example.com/very-long-artwork-url-segment/" + strconv.Itoa(i),
					MessageID: "999",
					PostedAt:  time.Now().Add(-time.Hour),
					ExpiresAt: time.Now().Add(time.Duration(i+1) * time.Hour),
				},
				providerLabel: "Stub",
			}
		}

		embed := buildRepostEmbed(testChannelID, many, true)
		Expect(embed.Title).To(BeEmpty())
		Expect(embed.Fields).To(BeEmpty())
		Expect(embed.Description).To(HavePrefix("**40 reposts detected**\n1. "))
		Expect(embed.Description).To(ContainSubstring("expires <t:"))
		Expect(embed.Description).To(ContainSubstring("… and "))
		Expect(embed.Description).To(HaveSuffix("\n-# Disappears in 15s"))
		Expect(len(embed.Description)).To(BeNumerically("<=", maxEmbedDescChars))
	})

	It("does nothing without reposts", func() {
		Expect(poster.notifyReposts(context.Background(), guild, run, nil, 0)).To(Succeed())

		Expect(deps.fake.Deleted).To(BeEmpty())
		Expect(deps.fake.Complex).To(BeEmpty())
		Expect(deps.fake.Expired).To(BeEmpty())
	})
})

var _ = Describe("Keeping artwork with its pages", func() {
	It("keeps each ID with its own pages without positional coupling", func() {
		poster, _ := newTestPoster()
		guild := &store.Guild{ID: testGuildID.String()}

		built, err := poster.buildMessages(context.Background(), guild, testItems(
			&stubArtwork{id: "a", images: 1},
			&stubArtwork{id: "b", images: 2},
		), newTestRun(), runOpts{})
		defer built.Close()

		Expect(err).NotTo(HaveOccurred())
		Expect(built.bundles).To(HaveLen(2))
		Expect(built.bundles[0].ID).To(Equal("a"))
		Expect(built.bundles[0].Sends).To(HaveLen(1))
		Expect(built.bundles[1].ID).To(Equal("b"))
		Expect(built.bundles[1].Sends).To(HaveLen(2))
	})
})

var _ = Describe("Crossposting", func() {
	var (
		poster *Poster
		deps   *testDeps
		run    Post
	)

	BeforeEach(func() {
		poster, deps = newTestPoster()

		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
		}
		deps.match = matchProvider(provider)
		run = newTestRun("https://example.com/a")

		deps.fake.ChannelGuilds = map[snowflake.ID]snowflake.ID{crossChannel: crossGuildID, pairChannel: crossGuildID}
		deps.fake.Members = map[sender.MemberKey]bool{{GuildID: crossGuildID, UserID: testAuthorID}: true}
		deps.users.user = &store.User{ID: testAuthorID.String()}
	})

	It("returns early for non-artwork URLs without hitting stores or sender", func() {
		recSender := &permRecordingSender{FakeSender: sender.NewFake()}
		poster.deps.Sender = recSender

		sent, err := poster.Crosspost(context.Background(), newTestRun("https://youtube.com/watch?v=abc"), testAuthorID, crosspostGroup(crossChannel))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(BeNil())
		Expect(deps.users.calls()).To(Equal(0))
		Expect(deps.guilds.guildCalls()).To(Equal(0))
		Expect(recSender.ComplexSent()).To(BeEmpty())
		Expect(recSender.permChecks()).To(BeEmpty())
		Expect(recSender.nsfwChecks()).To(Equal(0))
	})

	It("delivers and finalizes when caller ctx expires right after fetch", func() {
		baseCtx, cancelBase := context.WithCancel(context.Background())
		defer cancelBase()
		poster.deps.BaseCtx = baseCtx

		ctxSender := &ctxCheckingSender{FakeSender: sender.NewFake()}
		ctxSender.ChannelGuilds = map[snowflake.ID]snowflake.ID{crossChannel: crossGuildID}
		ctxSender.Members = map[sender.MemberKey]bool{{GuildID: crossGuildID, UserID: testAuthorID}: true}
		poster.deps.Sender = ctxSender

		callCtx, cancelCall := context.WithCancel(context.Background())
		defer cancelCall()

		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
			onFind: func(_ context.Context, _ string) error {
				cancelCall()

				return nil
			},
		}
		deps.match = matchProvider(provider)
		deps.guilds.guild = &store.Guild{
			ID:      crossGuildID.String(),
			Posting: store.Posting{Limit: 10, Crosspost: true, Reactions: true},
		}

		sent, err := poster.Crosspost(callCtx, newTestRun("https://example.com/a"), testAuthorID, crosspostGroup(crossChannel))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(ctxSender.ComplexSent()).To(HaveLen(1))
		Expect(ctxSender.ReactionsAdded()).To(HaveLen(2))
	})

	It("sends to member channels without touching the group", func() {
		sent, err := poster.Crosspost(context.Background(), run, testAuthorID, crosspostGroup(crossChannel, pairChannel))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(BeEmpty())
		Expect(deps.users.deletions()).To(BeEmpty())
	})

	It("removes channels the member left", func() {
		delete(deps.fake.Members, sender.MemberKey{GuildID: crossGuildID, UserID: testAuthorID})

		_, err := poster.Crosspost(context.Background(), run, testAuthorID, crosspostGroup(crossChannel))

		Expect(err).NotTo(HaveOccurred())
		Expect(deps.users.deletions()).To(HaveLen(1))
		Expect(deps.users.deletions()[0].channel).To(Equal(crossChannel.String()))
	})

	It("keeps channels on membership lookup failures", func() {
		deps.fake.MemberErr = errors.New("boom")

		_, err := poster.Crosspost(context.Background(), run, testAuthorID, crosspostGroup(crossChannel))

		Expect(err).NotTo(HaveOccurred())
		Expect(deps.users.deletions()).To(BeEmpty())
	})

	It("skips unresolvable channels", func() {
		deps.fake.ChannelErr = errors.New("boom")

		_, err := poster.Crosspost(context.Background(), run, testAuthorID, crosspostGroup(crossChannel))

		Expect(err).NotTo(HaveOccurred())
		Expect(deps.users.deletions()).To(BeEmpty())
	})

	It("delivers fetched artworks to member channels in order", func() {
		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a", "https://example.com/b": "b"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}, "b": {id: "b", images: 1}},
		}

		deps.match = matchProvider(provider)
		deps.guilds.guild = &store.Guild{ID: crossGuildID.String(), Posting: store.Posting{Limit: 10, Crosspost: true}}

		run.URLs = []string{"https://example.com/a", "https://example.com/b"}

		sent, err := poster.Crosspost(context.Background(), run, testAuthorID, crosspostGroup(crossChannel))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(2))
		Expect(sent[0].ArtworkID).To(Equal("a"))
		Expect(sent[1].ArtworkID).To(Equal("b"))
		Expect(deps.fake.Complex).To(HaveLen(2))
		Expect(deps.fake.Complex[0].ChannelID).To(Equal(crossChannel))
	})

	It("skips target channels where the member cannot post without removing them", func() {
		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
		}

		deps.match = matchProvider(provider)
		deps.guilds.guild = &store.Guild{ID: crossGuildID.String(), Posting: store.Posting{Limit: 10, Crosspost: true}}
		deps.fake.DeniedPost = map[sender.ChannelMemberKey]bool{
			{ChannelID: crossChannel, UserID: testAuthorID}: true,
		}

		sent, err := poster.Crosspost(context.Background(), newTestRun("https://example.com/a"), testAuthorID, crosspostGroup(crossChannel))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(BeEmpty())
		Expect(deps.fake.Complex).To(BeEmpty())
		Expect(deps.users.deletions()).To(BeEmpty())
	})

	It("skips NSFW source to SFW target but allows NSFW to NSFW and SFW to any target", func() {
		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
		}

		deps.match = matchProvider(provider)
		deps.guilds.guild = &store.Guild{ID: crossGuildID.String(), Posting: store.Posting{Limit: 10, Crosspost: true}}
		deps.fake.NSFWChannels = map[snowflake.ID]bool{
			testChannelID: true,
			pairChannel:   true,
		}

		// NSFW source -> SFW crossChannel (skipped) + NSFW pairChannel (sent).
		sent, err := poster.Crosspost(context.Background(), newTestRun("https://example.com/a"), testAuthorID, crosspostGroup(crossChannel, pairChannel))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(deps.fake.Complex).To(HaveLen(1))
		Expect(deps.fake.Complex[0].ChannelID).To(Equal(pairChannel))

		// SFW source -> both SFW crossChannel and NSFW pairChannel are allowed.
		deps.fake.Complex = nil
		deps.fake.NSFWChannels[testChannelID] = false

		sent, err = poster.Crosspost(context.Background(), newTestRun("https://example.com/a"), testAuthorID, crosspostGroup(crossChannel, pairChannel))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(2))
		Expect(deps.fake.Complex).To(HaveLen(2))
	})
})

var _ = Describe("Sending posts", func() {
	var (
		poster *Poster
		deps   *testDeps
	)

	BeforeEach(func() {
		poster, deps = newTestPoster()
	})

	It("sends matched artworks and returns their infos", func() {
		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
		}

		deps.match = matchProvider(provider)

		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/a"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(sent[0].ArtworkID).To(Equal("a"))
		Expect(deps.reposts.created()).To(HaveLen(1))
		Expect(deps.reposts.created()[0].SourceKey).To(Equal("stub:a"))
		Expect(deps.reposts.created()[0].MessageID).To(Equal(testMessageID.String()))
	})

	It("returns early for non-artwork URLs without hitting stores or crossposting", func() {
		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
		}

		deps.match = matchProvider(provider)
		deps.users.user = &store.User{
			ID:        testAuthorID.String(),
			Crosspost: true,
			Groups: []*store.Group{{
				Name:     "g",
				Parent:   testChannelID.String(),
				Children: []string{crossChannel.String()},
			}},
		}
		deps.fake.ChannelGuilds = map[snowflake.ID]snowflake.ID{crossChannel: crossGuildID}
		deps.fake.Members = map[sender.MemberKey]bool{{GuildID: crossGuildID, UserID: testAuthorID}: true}

		sent, err := poster.Send(context.Background(), newTestRun(
			"https://youtube.com/watch?v=abc",
			"https://tenor.com/view/cat-123",
		))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(BeNil())
		Expect(deps.guilds.guildCalls()).To(Equal(0))
		Expect(deps.users.calls()).To(Equal(0))
		Expect(deps.fake.Complex).To(BeEmpty())
	})

	It("caches fetched artworks by provider key and ID", func() {
		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
		}

		deps.match = matchProvider(provider)

		_, err := poster.Send(context.Background(), newTestRun("https://example.com/a"))
		Expect(err).NotTo(HaveOccurred())

		cached, ok := deps.artCache.Get("stub:a")
		Expect(ok).To(BeTrue())
		Expect(cached.ID()).To(Equal("a"))
	})

	It("stays silent for ignored users outside commands", func() {
		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
		}

		deps.match = matchProvider(provider)
		deps.users.user = &store.User{ID: testAuthorID.String(), Ignore: true}

		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/a"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(BeEmpty())
		Expect(deps.users.calls()).To(Equal(1))
		Expect(provider.findCalls()).To(BeEmpty())
		Expect(deps.fake.Complex).To(BeEmpty())
	})

	It("still serves ignored users from commands", func() {
		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
		}

		deps.match = matchProvider(provider)
		deps.users.user = &store.User{ID: testAuthorID.String(), Ignore: true}

		run := newTestRun("https://example.com/a")
		run.IsCommand = true

		sent, err := poster.Send(context.Background(), run)

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
	})

	It("records stats once per fetched artwork", func() {
		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a", "https://example.com/b": "b"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}, "b": {id: "b", images: 1}},
		}

		deps.match = matchProvider(provider)

		_, err := poster.Send(context.Background(), newTestRun("https://example.com/a", "https://example.com/b"))

		Expect(err).NotTo(HaveOccurred())
		Expect(deps.recorded).To(HaveLen(2))
	})

	It("still auto-crossposts when missing send permissions in the source channel", func() {
		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
		}

		recSender := &permRecordingSender{
			FakeSender: sender.NewFake(),
			deniedByChan: map[snowflake.ID]discord.Permissions{
				testChannelID: discord.PermissionSendMessages,
			},
		}
		recSender.ChannelGuilds = map[snowflake.ID]snowflake.ID{crossChannel: crossGuildID}
		recSender.Members = map[sender.MemberKey]bool{{GuildID: crossGuildID, UserID: testAuthorID}: true}
		poster.deps.Sender = recSender

		deps.match = matchProvider(provider)
		deps.guilds.byID = map[string]*store.Guild{
			testGuildID.String(): {
				ID:      testGuildID.String(),
				Posting: store.Posting{Limit: 10},
			},
			crossGuildID.String(): {
				ID:      crossGuildID.String(),
				Posting: store.Posting{Limit: 10, Crosspost: true},
			},
		}
		deps.users.user = &store.User{
			ID:        testAuthorID.String(),
			Crosspost: true,
			Groups: []*store.Group{{
				Name:     "g",
				Parent:   testChannelID.String(),
				Children: []string{crossChannel.String()},
			}},
		}

		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/a"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(sent[0].ChannelID).To(Equal(crossChannel.String()))
		Expect(recSender.ComplexSent()).To(HaveLen(1))
		Expect(recSender.ComplexSent()[0].ChannelID).To(Equal(crossChannel))
	})

	It("delivers and finalizes when caller ctx expires right after fetch", func() {
		baseCtx, cancelBase := context.WithCancel(context.Background())
		defer cancelBase()
		poster.deps.BaseCtx = baseCtx

		ctxSender := &ctxCheckingSender{FakeSender: sender.NewFake()}
		poster.deps.Sender = ctxSender

		callCtx, cancelCall := context.WithCancel(context.Background())
		defer cancelCall()

		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 2}},
			onFind: func(_ context.Context, _ string) error {
				cancelCall()

				return nil
			},
		}
		deps.match = matchProvider(provider)
		deps.guilds.guild.Posting.Reactions = true

		sent, err := poster.Send(callCtx, newTestRun("https://example.com/a"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(2))
		Expect(ctxSender.ComplexSent()).To(HaveLen(2))
		Expect(ctxSender.ReactionsAdded()).To(HaveLen(4))
		Expect(deps.reposts.created()).To(HaveLen(1))
	})

	It("stops without delivering when caller ctx is cancelled before fetch completes", func() {
		ctxSender := &ctxCheckingSender{FakeSender: sender.NewFake()}
		poster.deps.Sender = ctxSender

		callCtx, cancelCall := context.WithCancel(context.Background())
		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
			onFind: func(ctx context.Context, _ string) error {
				cancelCall()

				return ctx.Err()
			},
		}
		deps.match = matchProvider(provider)

		sent, err := poster.Send(callCtx, newTestRun("https://example.com/a"))

		Expect(err).To(MatchError(context.Canceled))
		Expect(sent).To(BeEmpty())
		Expect(ctxSender.ComplexSent()).To(BeEmpty())
	})

	It("stops writes immediately when BaseCtx is cancelled mid-delivery", func() {
		baseCtx, cancelBase := context.WithCancel(context.Background())
		poster.deps.BaseCtx = baseCtx

		ctxSender := &ctxCheckingSender{
			FakeSender: sender.NewFake(),
			afterSend: func(ctx context.Context, sentCount int) {
				if sentCount == 1 {
					cancelBase()

					Eventually(ctx.Done()).Should(BeClosed())
				}
			},
		}
		poster.deps.Sender = ctxSender

		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 3}},
		}
		deps.match = matchProvider(provider)
		deps.guilds.guild.Posting.Reactions = true

		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/a"))

		Expect(err).To(MatchError(context.Canceled))
		Expect(sent).To(HaveLen(1))
		Expect(ctxSender.ComplexSent()).To(HaveLen(1))
		Expect(ctxSender.ReactionsAdded()).To(BeEmpty())
	})

	It("cancels writeContext immediately when BaseCtx is already cancelled", func() {
		baseCtx, cancelBase := context.WithCancel(context.Background())
		cancelBase()
		poster.deps.BaseCtx = baseCtx

		writeCtx, cancelWrite := poster.writeContext(context.Background())
		defer cancelWrite()

		Expect(writeCtx.Err()).To(MatchError(context.Canceled))
	})

	It("delivers DMs through the DM guild without reposts or crossposts", func() {
		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
		}

		deps.match = matchProvider(provider)
		deps.guilds.guild = store.UserGuild()
		deps.users.user = &store.User{ID: testAuthorID.String()}

		run := newTestRun("https://example.com/a")
		run.GuildID = 0
		run.ChannelID = 901

		sent, err := poster.Send(context.Background(), run)

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(sent[0].ArtworkID).To(Equal("a"))
		Expect(deps.fake.Complex).To(HaveLen(1))
		Expect(deps.fake.Complex[0].ChannelID).To(Equal(snowflake.ID(901)))
		Expect(deps.reposts.created()).To(BeEmpty())
	})
})

var _ = Describe("Failed renders", func() {
	var (
		poster   *Poster
		deps     *testDeps
		provider *stubProvider
	)

	BeforeEach(func() {
		poster, deps = newTestPoster()

		provider = &stubProvider{
			ids:  map[string]string{"https://example.com/poison": "poison"},
			arts: map[string]*stubArtwork{"poison": {id: "poison", images: 1, renderErr: errors.New("render boom")}},
		}

		deps.match = matchProvider(provider)
	})

	It("aborts Send without side effects", func() {
		deps.reposts.seed(repost.Record{
			GuildID: testGuildID.String(), ChannelID: testChannelID.String(),
			SourceKey: "stub:poison", URL: "https://example.com/poison", MessageID: "999",
		})
		deps.guilds.guild.Repost.Mode = store.RepostNotify
		deps.guilds.guild.Posting.Crosspost = true
		deps.users.user.Groups = []*store.Group{{Name: "g", Parent: testChannelID.String(), Children: []string{crossChannel.String()}}}
		deps.users.user.Crosspost = true
		deps.fake.ChannelGuilds = map[snowflake.ID]snowflake.ID{crossChannel: crossGuildID}
		deps.fake.Members = map[sender.MemberKey]bool{{GuildID: crossGuildID, UserID: testAuthorID}: true}

		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/poison"))

		Expect(err).To(HaveOccurred())
		Expect(sent).To(BeEmpty())
		Expect(deps.fake.Complex).To(BeEmpty())
		Expect(deps.fake.Reactions).To(BeEmpty())
		Expect(deps.recorded).To(BeEmpty())
		Expect(deps.reposts.created()).To(BeEmpty())
	})

	It("never records a repost when rendering fails", func() {
		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/poison"))

		Expect(err).To(HaveOccurred())
		Expect(sent).To(BeEmpty())
		Expect(deps.reposts.created()).To(BeEmpty())
	})

	It("aborts one crosspost channel without touching the rest", func() {
		deps.guilds.guild = &store.Guild{ID: crossGuildID.String(), Posting: store.Posting{Limit: 10, Crosspost: true}}
		deps.fake.ChannelGuilds = map[snowflake.ID]snowflake.ID{crossChannel: crossGuildID}
		deps.fake.Members = map[sender.MemberKey]bool{{GuildID: crossGuildID, UserID: testAuthorID}: true}
		deps.users.user = &store.User{ID: testAuthorID.String()}

		sent, err := poster.Crosspost(context.Background(), newTestRun("https://example.com/poison"), testAuthorID, crosspostGroup(crossChannel))

		Expect(err).To(HaveOccurred())
		Expect(sent).To(BeEmpty())
		Expect(deps.fake.Complex).To(BeEmpty())
	})
})

var _ = Describe("Recording reposts", func() {
	var (
		poster   *Poster
		deps     *testDeps
		provider *stubProvider
	)

	BeforeEach(func() {
		poster, deps = newTestPoster()

		provider = &stubProvider{
			ids: map[string]string{
				"https://example.com/good": "good",
				"https://example.com/bad":  "bad",
			},
			arts: map[string]*stubArtwork{"good": {id: "good", images: 1}},
			fail: map[string]error{"bad": errors.New("provider boom")},
		}

		deps.match = matchProvider(provider)
	})

	It("records a repost only for successful fetches and deliveries", func() {
		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/good", "https://example.com/bad"))

		Expect(err).To(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(deps.reposts.created()).To(HaveLen(1))
		Expect(deps.reposts.created()[0].SourceKey).To(Equal("stub:good"))
		Expect(deps.reposts.created()[0].MessageID).To(Equal(testMessageID.String()))
	})

	It("never records a repost when every fetch fails", func() {
		_, err := poster.Send(context.Background(), newTestRun("https://example.com/bad"))

		Expect(err).To(HaveOccurred())
		Expect(deps.reposts.created()).To(BeEmpty())
	})

	It("never records a repost when sending is skipped", func() {
		deps.fake.Skip = true

		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/good"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(BeEmpty())
		Expect(deps.reposts.created()).To(BeEmpty())
	})

	It("keeps reporting known reposts without re-recording them", func() {
		deps.reposts.seed(repost.Record{
			GuildID: testGuildID.String(), ChannelID: testChannelID.String(),
			SourceKey: "stub:good", URL: "https://example.com/good", MessageID: "999",
		})

		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/good"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(deps.reposts.created()).To(BeEmpty())
		// 1 artwork embed + 1 repost notice.
		Expect(deps.fake.Complex).To(HaveLen(2))
		Expect(deps.fake.Complex[1].Message.Embeds[0].Description).To(ContainSubstring("**Already posted here**"))
	})

	It("records reposts for disabled providers without fetching", func() {
		deps.guilds.guild.DisabledProviders = []string{"stub"}

		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/good"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(BeEmpty())
		Expect(provider.findCalls()).To(BeEmpty())
		Expect(deps.reposts.created()).To(HaveLen(1))
		Expect(deps.reposts.created()[0].SourceKey).To(Equal("stub:good"))
		Expect(deps.reposts.created()[0].MessageID).To(Equal(testMessageID.String()))
	})

	It("reports known reposts for disabled providers without fetching", func() {
		deps.guilds.guild.DisabledProviders = []string{"stub"}
		deps.reposts.seed(repost.Record{
			GuildID: testGuildID.String(), ChannelID: testChannelID.String(),
			SourceKey: "stub:good", URL: "https://example.com/good", MessageID: "999",
		})

		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/good"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(BeEmpty())
		Expect(provider.findCalls()).To(BeEmpty())
		Expect(deps.reposts.created()).To(BeEmpty())
		Expect(deps.fake.Complex).To(HaveLen(1))
		Expect(deps.fake.Complex[0].Message.Embeds[0].Description).To(ContainSubstring("**Already posted here**"))
	})

	It("records single-image tweets even when SkipFirstTweet drops the bot embed", func() {
		deps.guilds.guild.Posting.SkipFirstTweet = true
		deps.match = matchProvider(&twitterStubProvider{
			art: &twitter.Artwork{FullName: "artist", Photos: []string{"https://example.com/1.png"}},
		})

		sent, err := poster.Send(context.Background(), newTestRun("https://x.com/a/status/tweet"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(BeEmpty())
		Expect(deps.reposts.created()).To(HaveLen(1))
		Expect(deps.reposts.created()[0].SourceKey).To(Equal("twitter:tweet"))
		Expect(deps.reposts.created()[0].MessageID).To(Equal(testMessageID.String()))
	})

	It("keeps source keys aligned when an earlier bundle is dropped by SkipFirstTweet", func() {
		deps.guilds.guild.Posting.SkipFirstTweet = true
		tw := &twitterStubProvider{
			art: &twitter.Artwork{FullName: "artist", Photos: []string{"https://example.com/1.png"}},
		}
		deps.match = func(url string) (string, artworks.Provider) {
			if url == "https://x.com/a/status/tweet" {
				id, _ := tw.Match(url)

				return id, tw
			}
			if id, ok := provider.Match(url); ok {
				return id, provider
			}
			return "", nil
		}

		sent, err := poster.Send(context.Background(), newTestRun("https://x.com/a/status/tweet", "https://example.com/good"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(deps.reposts.created()).To(HaveLen(2))
		Expect(deps.reposts.created()[0].SourceKey).To(Equal("twitter:tweet"))
		Expect(deps.reposts.created()[1].SourceKey).To(Equal("stub:good"))
	})

	It("records the sent bot message ID for slash /share interactions", func() {
		run := newTestRun("https://example.com/good")
		run.IsCommand = true
		run.IsInteraction = true
		run.MessageID = 999999 // synthetic interaction ID, not a message

		sent, err := poster.Send(context.Background(), run)

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(deps.reposts.created()).To(HaveLen(1))
		Expect(deps.reposts.created()[0].MessageID).To(Equal(sent[0].MessageID))
		Expect(deps.reposts.created()[0].MessageID).NotTo(Equal("999999"))
	})

	It("records the target message and guild IDs for crossposts", func() {
		deps.guilds.guild = &store.Guild{
			ID:      crossGuildID.String(),
			Posting: store.Posting{Limit: 10, Crosspost: true},
			Repost:  store.Repost{Mode: store.RepostNotify, Scope: store.RepostScopeChannel, TTL: time.Hour},
		}
		deps.fake.ChannelGuilds = map[snowflake.ID]snowflake.ID{crossChannel: crossGuildID}
		deps.fake.Members = map[sender.MemberKey]bool{{GuildID: crossGuildID, UserID: testAuthorID}: true}

		sent, err := poster.Crosspost(context.Background(), newTestRun("https://example.com/good"), testAuthorID, crosspostGroup(crossChannel))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(deps.reposts.created()).To(HaveLen(1))
		Expect(deps.reposts.created()[0].GuildID).To(Equal(crossGuildID.String()))
		Expect(deps.reposts.created()[0].ChannelID).To(Equal(crossChannel.String()))
		Expect(deps.reposts.created()[0].MessageID).To(Equal(sent[0].MessageID))
		Expect(deps.reposts.created()[0].MessageID).NotTo(Equal(testMessageID.String()))
	})

	It("keeps providers with the same numeric ID separate", func() {
		p1 := &stubProvider{
			info: artworks.Info{Key: "twitter", Label: "Twitter"},
			ids:  map[string]string{"https://x.com/a/status/123": "123"},
			arts: map[string]*stubArtwork{"123": {id: "123", images: 1}},
		}
		p2 := &stubProvider{
			info: artworks.Info{Key: "pixiv", Label: "Pixiv"},
			ids:  map[string]string{"https://pixiv.net/artworks/123": "123"},
			arts: map[string]*stubArtwork{"123": {id: "123", images: 1}},
		}
		deps.match = func(url string) (string, artworks.Provider) {
			if id, ok := p1.Match(url); ok {
				return id, p1
			}
			if id, ok := p2.Match(url); ok {
				return id, p2
			}
			return "", nil
		}

		sent, err := poster.Send(context.Background(), newTestRun("https://x.com/a/status/123", "https://pixiv.net/artworks/123"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(2))
		Expect(deps.reposts.created()).To(HaveLen(2))
		Expect(deps.reposts.created()[0].SourceKey).To(Equal("twitter:123"))
		Expect(deps.reposts.created()[1].SourceKey).To(Equal("pixiv:123"))
	})

	It("notifies when a concurrent post wins the Record race", func() {
		deps.reposts.raceHit = &repost.Record{
			GuildID:   testGuildID.String(),
			ChannelID: testChannelID.String(),
			SourceKey: "stub:good",
			URL:       "https://example.com/good",
			MessageID: "777",
			ExpiresAt: time.Now().Add(time.Hour),
		}

		sent, err := poster.Send(context.Background(), newTestRun("https://example.com/good"))

		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(deps.fake.Complex).To(HaveLen(2))
		Expect(deps.fake.Complex[1].Message.Embeds[0].Description).To(ContainSubstring("**Already posted here**"))
		Expect(deps.fake.Complex[1].Message.Embeds[0].Description).To(ContainSubstring("/777"))
	})

	It("checks strict reposts before deferring /share", func() {
		deps.guilds.guild.Repost.Mode = store.RepostStrict
		deps.reposts.seed(repost.Record{
			GuildID:   testGuildID.String(),
			ChannelID: testChannelID.String(),
			SourceKey: "stub:good",
			URL:       "https://example.com/good",
			MessageID: "777",
		})

		embed, blocked := poster.CheckStrictRepost(context.Background(), testGuildID, testChannelID, "https://example.com/good")
		Expect(blocked).To(BeTrue())
		Expect(embed.Description).To(ContainSubstring("**Already posted here**"))
		Expect(embed.Description).NotTo(ContainSubstring("disappears in 15s"))
		Expect(embed.Footer).To(BeNil())
		Expect(provider.findCalls()).To(BeEmpty())

		deps.guilds.guild.Repost.Mode = store.RepostNotify
		_, blocked = poster.CheckStrictRepost(context.Background(), testGuildID, testChannelID, "https://example.com/good")
		Expect(blocked).To(BeFalse())
	})
})

var _ = Describe("Leaving the input group alone", func() {
	var (
		poster *Poster
		deps   *testDeps
		run    Post
	)

	BeforeEach(func() {
		poster, deps = newTestPoster()

		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
		}
		deps.match = matchProvider(provider)
		run = newTestRun("https://example.com/a")

		deps.fake.ChannelGuilds = map[snowflake.ID]snowflake.ID{crossChannel: crossGuildID, pairChannel: crossGuildID}
		deps.fake.Members = map[sender.MemberKey]bool{{GuildID: crossGuildID, UserID: testAuthorID}: true}
		deps.users.user = &store.User{ID: testAuthorID.String()}
	})

	It("never mutates the input group", func() {
		group := &store.Group{
			Name:     "g",
			Parent:   testChannelID.String(),
			Children: []string{testChannelID.String(), crossChannel.String(), pairChannel.String()},
			IsPair:   true,
		}

		run.ExcludedChannels = []snowflake.ID{pairChannel}

		_, err := poster.Crosspost(context.Background(), run, testAuthorID, group)

		Expect(err).NotTo(HaveOccurred())
		Expect(group.Children).To(Equal([]string{testChannelID.String(), crossChannel.String(), pairChannel.String()}))
		Expect(deps.users.deletions()).To(BeEmpty())
	})
})

var _ = Describe("Fetching in order, once each", func() {
	var (
		poster   *Poster
		deps     *testDeps
		provider *stubProvider
		guild    = &store.Guild{ID: testGuildID.String(), Posting: store.Posting{Limit: 10}}
	)

	BeforeEach(func() {
		poster, deps = newTestPoster()

		provider = &stubProvider{
			ids: map[string]string{
				"https://example.com/slow": "slow",
				"https://example.com/fast": "fast",
			},
			arts: map[string]*stubArtwork{
				"slow": {id: "slow", images: 1},
				"fast": {id: "fast", images: 1},
			},
			delays: map[string]time.Duration{"slow": 80 * time.Millisecond},
		}

		deps.match = matchProvider(provider)
	})

	It("keeps input-URL order despite uneven fetch latency", func() {
		results, err := poster.fetch(context.Background(), guild, testChannelID,
			[]string{"https://example.com/slow", "https://example.com/fast"}, runOpts{})

		Expect(err).NotTo(HaveOccurred())
		Expect(results.items).To(HaveLen(2))
		Expect(results.items[0].artwork.ID()).To(Equal("slow"))
		Expect(results.items[1].artwork.ID()).To(Equal("fast"))
		Expect(results.matched).To(Equal(2))
	})

	It("fetches a duplicated artwork ID once", func() {
		results, err := poster.fetch(context.Background(), guild, testChannelID,
			[]string{"https://example.com/slow", "https://example.com/slow"}, runOpts{})

		Expect(err).NotTo(HaveOccurred())
		Expect(results.items).To(HaveLen(1))
		Expect(results.matched).To(Equal(1))
		Expect(provider.findCalls()).To(HaveLen(1))
	})
})

var _ = Describe("Spooled file cleanup", func() {
	var (
		poster *Poster
		deps   *testDeps
		dir    string
		guild  *store.Guild
		run    Post
	)

	spoolFile := func(name string) (*os.File, *discord.File) {
		f, err := spool.Download("post-test-*.bin", strings.NewReader("payload-"+name), 1024)
		Expect(err).NotTo(HaveOccurred())

		return f, &discord.File{Name: name, Reader: f}
	}

	expectRemoved := func(files ...*os.File) {
		for _, f := range files {
			_, statErr := f.Stat()
			Expect(errors.Is(statErr, os.ErrClosed)).To(BeTrue())

			_, osErr := os.Stat(f.Name())
			Expect(errors.Is(osErr, os.ErrNotExist)).To(BeTrue())
		}

		entries, err := os.ReadDir(dir)
		Expect(err).NotTo(HaveOccurred())
		Expect(entries).To(BeEmpty())
	}

	BeforeEach(func() {
		poster, deps = newTestPoster()
		dir = GinkgoT().TempDir()
		spool.Configure(spool.Config{Dir: dir})
		DeferCleanup(func() { spool.Configure(spool.DefaultConfig()) })

		guild = &store.Guild{ID: testGuildID.String(), Posting: store.Posting{Limit: 10}}
		run = newTestRun()
	})

	It("cleans up earlier spooled files when a later render fails", func() {
		rawFile, dFile := spoolFile("video.mp4")
		rawImg, dImg := spoolFile("page.png")

		_, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "ok", images: 1, files: []*discord.File{dFile}, imageFiles: []*discord.File{dImg}},
			&stubArtwork{id: "bad", images: 1, renderErr: errors.New("render boom")},
		), run, runOpts{})

		Expect(err).To(HaveOccurred())
		Expect(deps.fake.Complex).To(BeEmpty())
		expectRemoved(rawFile, rawImg)
	})

	It("cleans up earlier spooled files when a later render panics", func() {
		rawFile, dFile := spoolFile("video.mp4")
		rawImg, dImg := spoolFile("page.png")

		Expect(func() {
			_, _ = poster.deliver(context.Background(), guild, testChannelID, testItems(
				&stubArtwork{id: "ok", images: 1, files: []*discord.File{dFile}, imageFiles: []*discord.File{dImg}},
				&stubArtwork{id: "panic", images: 1, renderPanic: "render panic"},
			), run, runOpts{})
		}).To(Panic())

		Expect(deps.fake.Complex).To(BeEmpty())
		expectRemoved(rawFile, rawImg)
	})

	It("cleans up spooled files on pages dropped by applySkip", func() {
		rawFile, dFile := spoolFile("video.mp4")
		rawImg, dImg := spoolFile("page2.png")

		run.Skip = SkipFilter{Mode: SkipModeInclude, Indices: map[int]struct{}{3: {}}}

		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{
				id:         "skip",
				images:     3,
				files:      []*discord.File{dFile},
				imageFiles: []*discord.File{nil, dImg, nil},
			},
		), run, runOpts{})

		Expect(err).NotTo(HaveOccurred())
		Expect(delivered.pages).To(HaveLen(1))
		expectRemoved(rawFile, rawImg)
	})

	It("cleans up spooled files on pages dropped by applyLimit", func() {
		rawFile, dFile := spoolFile("video.mp4")
		rawImg, dImg := spoolFile("page2.png")

		guild.Posting.Limit = 1

		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{
				id:         "limit",
				images:     2,
				files:      []*discord.File{dFile},
				imageFiles: []*discord.File{nil, dImg},
			},
		), run, runOpts{})

		Expect(err).NotTo(HaveOccurred())
		Expect(delivered.pages).To(HaveLen(1))
		expectRemoved(rawFile, rawImg)
	})

	It("cleans up spooled files when SendComplex returns ErrSkipped", func() {
		rawFile, dFile := spoolFile("video.mp4")
		rawImg, dImg := spoolFile("page.png")

		deps.fake.Skip = true

		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "skip-send", images: 1, files: []*discord.File{dFile}, imageFiles: []*discord.File{dImg}},
		), run, runOpts{})

		Expect(err).NotTo(HaveOccurred())
		Expect(delivered.pages).To(BeEmpty())
		expectRemoved(rawFile, rawImg)
	})

	It("cleans up spooled files when SendComplex returns an error", func() {
		rawFile, dFile := spoolFile("video.mp4")
		rawImg, dImg := spoolFile("page.png")

		deps.fake.SendErr = errors.New("send boom")

		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "err-send", images: 1, files: []*discord.File{dFile}, imageFiles: []*discord.File{dImg}},
		), run, runOpts{})

		Expect(err).To(HaveOccurred())
		Expect(delivered.pages).To(BeEmpty())
		expectRemoved(rawFile, rawImg)
	})
})

type permCheck struct {
	guildID   snowflake.ID
	channelID snowflake.ID
	perms     discord.Permissions
}

type permRecordingSender struct {
	*sender.FakeSender

	mu           sync.Mutex
	checks       []permCheck
	deniedByChan map[snowflake.ID]discord.Permissions
	nsfwCalls    int
}

func (s *permRecordingSender) HasChannelPerms(ctx context.Context, guildID, channelID snowflake.ID, perms discord.Permissions) (bool, error) {
	s.mu.Lock()
	s.checks = append(s.checks, permCheck{guildID: guildID, channelID: channelID, perms: perms})
	denied := s.deniedByChan[channelID]
	s.mu.Unlock()

	if perms&denied != 0 {
		return false, nil
	}

	return s.FakeSender.HasChannelPerms(ctx, guildID, channelID, perms)
}

func (s *permRecordingSender) ChannelNSFW(ctx context.Context, channelID snowflake.ID) bool {
	s.mu.Lock()
	s.nsfwCalls++
	s.mu.Unlock()

	return s.FakeSender.ChannelNSFW(ctx, channelID)
}

func (s *permRecordingSender) permChecks() []permCheck {
	s.mu.Lock()
	defer s.mu.Unlock()

	return append([]permCheck(nil), s.checks...)
}

func (s *permRecordingSender) nsfwChecks() int {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.nsfwCalls
}

type ctxCheckingSender struct {
	*sender.FakeSender

	mu        sync.Mutex
	sentCount int
	afterSend func(ctx context.Context, sentCount int)
}

func (s *ctxCheckingSender) SendComplex(ctx context.Context, channelID snowflake.ID, message discord.MessageCreate) (*discord.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	msg, err := s.FakeSender.SendComplex(ctx, channelID, message)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	s.sentCount++
	count := s.sentCount
	hook := s.afterSend
	s.mu.Unlock()

	if hook != nil {
		hook(ctx, count)
	}

	return msg, nil
}

func (s *ctxCheckingSender) AddReaction(ctx context.Context, channelID, messageID snowflake.ID, emoji string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	return s.FakeSender.AddReaction(ctx, channelID, messageID, emoji)
}

var _ = Describe("Finalize reactions", func() {
	var (
		poster *Poster
		deps   *testDeps
		guild  *store.Guild
		run    Post
	)

	BeforeEach(func() {
		poster, deps = newTestPoster()
		guild = &store.Guild{
			ID:      testGuildID.String(),
			Posting: store.Posting{Limit: 10, Reactions: true},
		}
		run = newTestRun()
	})

	It("skips reactions when AddReactions permission is denied", func() {
		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "a", images: 2},
		), run, runOpts{})
		Expect(err).NotTo(HaveOccurred())

		deps.fake.DeniedPerms = discord.PermissionAddReactions
		fetched := fetchResults{
			items:         testItems(&stubArtwork{id: "a", images: 2}),
			originTwitter: true,
		}

		Expect(poster.finalize(context.Background(), guild, testChannelID, run, delivered.pages, fetched, runOpts{})).To(Succeed())
		Expect(deps.fake.Reactions).To(BeEmpty())
	})

	It("proceeds with reactions when permission lookup returns a cache-miss error", func() {
		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "a", images: 1},
		), run, runOpts{})
		Expect(err).NotTo(HaveOccurred())

		deps.fake.ChannelPerms = true
		deps.fake.ChannelPermsErr = errors.New("channel not cached")
		fetched := fetchResults{items: testItems(&stubArtwork{id: "a", images: 1})}

		Expect(poster.finalize(context.Background(), guild, testChannelID, run, delivered.pages, fetched, runOpts{})).To(Succeed())
		Expect(deps.fake.Reactions).To(HaveLen(2))
	})

	It("stops immediately after the first 403 without firing remaining page reactions", func() {
		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "a", images: 3},
		), run, runOpts{})
		Expect(err).NotTo(HaveOccurred())
		Expect(delivered.pages).To(HaveLen(3))

		deps.fake.ReactErr = restError(http.StatusForbidden)
		fetched := fetchResults{items: testItems(&stubArtwork{id: "a", images: 3})}

		Expect(poster.finalize(context.Background(), guild, testChannelID, run, delivered.pages, fetched, runOpts{})).To(Succeed())
		Expect(deps.fake.Reactions).To(HaveLen(1))
		Expect(deps.fake.Reactions[0].Emoji).To(Equal("💖"))
	})

	It("skips reactions when ReadMessageHistory permission is denied", func() {
		recSender := &permRecordingSender{FakeSender: sender.NewFake()}
		poster.deps.Sender = recSender

		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "a", images: 1},
		), run, runOpts{})
		Expect(err).NotTo(HaveOccurred())

		recSender.DeniedPerms = discord.PermissionReadMessageHistory
		fetched := fetchResults{items: testItems(&stubArtwork{id: "a", images: 1})}

		Expect(poster.finalize(context.Background(), guild, testChannelID, run, delivered.pages, fetched, runOpts{})).To(Succeed())
		Expect(recSender.ReactionsAdded()).To(BeEmpty())

		checks := recSender.permChecks()
		Expect(checks).To(HaveLen(1))
		Expect(checks[0].perms).To(Equal(
			discord.PermissionViewChannel | discord.PermissionReadMessageHistory | discord.PermissionAddReactions,
		))
	})

	It("continues reacting to bot pages when origin reaction is blocked with 90001", func() {
		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "a", images: 2},
		), run, runOpts{})
		Expect(err).NotTo(HaveOccurred())
		Expect(delivered.pages).To(HaveLen(2))

		deps.fake.ReactErrByMsg = map[snowflake.ID]error{
			testMessageID: restCodeError(http.StatusForbidden, rest.JSONErrorCodeReactionBlocked),
		}
		fetched := fetchResults{
			items:         testItems(&stubArtwork{id: "a", images: 2}),
			originTwitter: true,
		}

		Expect(poster.finalize(context.Background(), guild, testChannelID, run, delivered.pages, fetched, runOpts{})).To(Succeed())
		Expect(deps.fake.Reactions).To(HaveLen(5))
		Expect(deps.fake.Reactions[0].MessageID).To(Equal(testMessageID))
		Expect(deps.fake.Reactions[1].MessageID).To(Equal(delivered.pages[0].msg.ID))
		Expect(deps.fake.Reactions[2].MessageID).To(Equal(delivered.pages[0].msg.ID))
		Expect(deps.fake.Reactions[3].MessageID).To(Equal(delivered.pages[1].msg.ID))
		Expect(deps.fake.Reactions[4].MessageID).To(Equal(delivered.pages[1].msg.ID))
	})

	It("stops immediately after a 403 on the origin tweet without reacting to pages", func() {
		delivered, err := poster.deliver(context.Background(), guild, testChannelID, testItems(
			&stubArtwork{id: "a", images: 2},
		), run, runOpts{})
		Expect(err).NotTo(HaveOccurred())

		deps.fake.ReactErr = restCodeError(http.StatusForbidden, rest.JSONErrorCodeLackPermissionsToPerformAction)
		fetched := fetchResults{
			items:         testItems(&stubArtwork{id: "a", images: 2}),
			originTwitter: true,
		}

		Expect(poster.finalize(context.Background(), guild, testChannelID, run, delivered.pages, fetched, runOpts{})).To(Succeed())
		Expect(deps.fake.Reactions).To(HaveLen(1))
		Expect(deps.fake.Reactions[0].MessageID).To(Equal(testMessageID))
		Expect(deps.fake.Reactions[0].Emoji).To(Equal("💖"))
	})

	It("checks AddReactions on the crosspost target channel rather than run.ChannelID", func() {
		recSender := &permRecordingSender{
			FakeSender: sender.NewFake(),
			deniedByChan: map[snowflake.ID]discord.Permissions{
				crossChannel: discord.PermissionAddReactions,
			},
		}
		recSender.ChannelGuilds = map[snowflake.ID]snowflake.ID{crossChannel: crossGuildID}
		recSender.Members = map[sender.MemberKey]bool{{GuildID: crossGuildID, UserID: testAuthorID}: true}
		poster.deps.Sender = recSender

		provider := &stubProvider{
			ids:  map[string]string{"https://example.com/a": "a"},
			arts: map[string]*stubArtwork{"a": {id: "a", images: 1}},
		}
		deps.match = matchProvider(provider)
		deps.guilds.guild = &store.Guild{
			ID:      crossGuildID.String(),
			Posting: store.Posting{Limit: 10, Crosspost: true, Reactions: true},
		}

		sent, err := poster.Crosspost(context.Background(), newTestRun("https://example.com/a"), testAuthorID, crosspostGroup(crossChannel))
		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(recSender.ReactionsAdded()).To(BeEmpty())

		var reactCheck *permCheck
		for _, chk := range recSender.permChecks() {
			if chk.perms.Has(discord.PermissionAddReactions) {
				c := chk
				reactCheck = &c
			}
		}

		Expect(reactCheck).NotTo(BeNil())
		Expect(reactCheck.guildID).To(Equal(crossGuildID))
		Expect(reactCheck.channelID).To(Equal(crossChannel))

		// Flip denial to the source channel; reactions should proceed on crossChannel.
		recSender.deniedByChan = map[snowflake.ID]discord.Permissions{
			testChannelID: discord.PermissionAddReactions,
		}

		sent, err = poster.Crosspost(context.Background(), newTestRun("https://example.com/a"), testAuthorID, crosspostGroup(crossChannel))
		Expect(err).NotTo(HaveOccurred())
		Expect(sent).To(HaveLen(1))
		Expect(recSender.ReactionsAdded()).To(HaveLen(2))
		Expect(recSender.ReactionsAdded()[0].ChannelID).To(Equal(crossChannel))
	})
})
