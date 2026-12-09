package handlers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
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
	"github.com/disgoorg/snowflake/v2"
	"go.uber.org/zap"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type reactionStubStore struct {
	store.Store
	guilds map[string]*store.Guild
	users  map[string]*store.User
}

func (s *reactionStubStore) Guild(_ context.Context, id string) (*store.Guild, error) {
	return s.guilds[id], nil
}

func (s *reactionStubStore) User(_ context.Context, id string) (*store.User, error) {
	return s.users[id], nil
}

type reactionStubArtwork struct {
	id  string
	url string
}

func (*reactionStubArtwork) StoreArtwork() *store.Artwork { return &store.Artwork{} }
func (a *reactionStubArtwork) ID() string                 { return a.id }
func (a *reactionStubArtwork) URL() string                { return a.url }
func (*reactionStubArtwork) Len() int                     { return 1 }

func (a *reactionStubArtwork) Render(context.Context) (artworks.Rendered, error) {
	return artworks.Rendered{
		Title:  "Art " + a.id,
		URL:    a.url,
		Images: []artworks.RenderedImage{{Preview: "https://example.com/art.png"}},
	}, nil
}

type reactionStubProvider struct {
	art *reactionStubArtwork
}

func (p *reactionStubProvider) Match(raw string) (string, bool) {
	if raw == p.art.url {
		return p.art.id, true
	}

	return "", false
}

func (p *reactionStubProvider) Find(context.Context, string) (artworks.Artwork, error) {
	return p.art, nil
}

func (*reactionStubProvider) Info() artworks.Info {
	return artworks.Info{Key: "stub", Label: "Stub"}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func jsonResponse(req *http.Request, payload any) *http.Response {
	raw, err := json.Marshal(payload)
	Expect(err).NotTo(HaveOccurred())

	return &http.Response{
		StatusCode: http.StatusOK,
		Status:     http.StatusText(http.StatusOK),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(string(raw))),
		Request:    req,
	}
}

var _ = Describe("OnReactionAdd crosspost cache isolation", func() {
	const (
		origGuildID   snowflake.ID = 1001
		crossGuildID  snowflake.ID = 1002
		origChannelID snowflake.ID = 2001
		crossChanID   snowflake.ID = 2002
		origMsgID     snowflake.ID = 3001
		origEmbedID   snowflake.ID = 3002
		victimID      snowflake.ID = 4001
		attackerID    snowflake.ID = 4002
		artURL                     = "https://example.com/art/1"
	)

	var (
		b    *bot.Bot
		fake *sender.FakeSender
	)

	It("prevents a third-party crossposter from deleting the original message with X", func() {
		disgoClient, _ := gumitest.NewClient()
		disgoClient.Rest.HTTPClient().Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/api/v10/channels/" + origChannelID.String() + "/messages/" + origMsgID.String():
				return jsonResponse(req, map[string]any{
					"id":         origMsgID.String(),
					"channel_id": origChannelID.String(),
					"content":    artURL,
					"timestamp":  gumitest.Timestamp,
					"author": map[string]any{
						"id":       victimID.String(),
						"username": "victim",
					},
				}), nil
			case "/api/v10/users/" + attackerID.String():
				return jsonResponse(req, map[string]any{
					"id":       attackerID.String(),
					"username": "attacker",
					"bot":      false,
				}), nil
			default:
				return jsonResponse(req, make(map[string]any)), nil
			}
		})

		fake = sender.NewFake()
		fake.ChannelGuilds = map[snowflake.ID]snowflake.ID{
			origChannelID: origGuildID,
			crossChanID:   crossGuildID,
		}
		fake.Members = map[sender.MemberKey]bool{
			{GuildID: crossGuildID, UserID: attackerID}: true,
		}

		st := &reactionStubStore{
			guilds: map[string]*store.Guild{
				origGuildID.String():  {ID: origGuildID.String(), Posting: store.Posting{Limit: 10, Crosspost: true}},
				crossGuildID.String(): {ID: crossGuildID.String(), Posting: store.Posting{Limit: 10, Crosspost: true}},
			},
			users: map[string]*store.User{
				attackerID.String(): {
					ID: attackerID.String(),
					Groups: []*store.Group{{
						Name:     "g",
						Parent:   origChannelID.String(),
						Children: []string{crossChanID.String()},
					}},
				},
			},
		}

		b = &bot.Bot{
			Context:          context.Background(),
			Log:              zap.NewNop().Sugar(),
			Store:            st,
			Reposts:          repost.NewMemory(),
			EmbedCache:       cache.NewEmbedCache(),
			ArtworkCache:     cache.NewTTL[string, artworks.Artwork](5*time.Minute, 1024),
			Sender:           fake,
			ArtworkProviders: []artworks.Provider{&reactionStubProvider{art: &reactionStubArtwork{id: "1", url: artURL}}},
		}

		origChild := &cache.MessageInfo{
			ChannelID: origChannelID.String(),
			MessageID: origEmbedID.String(),
		}
		post.CacheResult(b.EmbedCache, victimID, origChannelID, origMsgID, []*cache.MessageInfo{origChild})

		handler := OnReactionAdd(b)
		guildID := origGuildID
		crossEmoji := "📫"
		deleteEmoji := "❌"

		// Attacker crossposts victim's message via reaction.
		handler(&events.MessageReactionAdd{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       attackerID,
				ChannelID:    origChannelID,
				MessageID:    origMsgID,
				GuildID:      &guildID,
				Emoji:        discord.PartialEmoji{Name: &crossEmoji},
			},
		})

		Expect(fake.Complex).To(HaveLen(1))
		Expect(fake.Complex[0].ChannelID).To(Equal(crossChanID))

		// Original message keeps victim ownership and original children.
		cachedOrig, ok := b.EmbedCache.Get(origChannelID.String(), origMsgID.String())
		Expect(ok).To(BeTrue())
		Expect(cachedOrig.AuthorID).To(Equal(victimID.String()))
		Expect(cachedOrig.IsParent).To(BeTrue())
		Expect(cachedOrig.Children).To(Equal([]*cache.MessageInfo{origChild}))

		// Attacker reacts ❌ on victim's message: must not delete anything.
		handler(&events.MessageReactionAdd{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       attackerID,
				ChannelID:    origChannelID,
				MessageID:    origMsgID,
				GuildID:      &guildID,
				Emoji:        discord.PartialEmoji{Name: &deleteEmoji},
			},
		})

		Expect(fake.Deleted).To(BeEmpty())

		// Attacker can still ❌-delete the crosspost they triggered.
		crossMsgID := snowflake.ID(1)
		cpGuildID := crossGuildID
		handler(&events.MessageReactionAdd{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       attackerID,
				ChannelID:    crossChanID,
				MessageID:    crossMsgID,
				GuildID:      &cpGuildID,
				Emoji:        discord.PartialEmoji{Name: &deleteEmoji},
			},
		})

		Expect(fake.Deleted).To(HaveLen(1))
		Expect(fake.Deleted[0].ChannelID).To(Equal(crossChanID))
		Expect(fake.Deleted[0].MessageID).To(Equal(crossMsgID))

		// Victim can still ❌-delete their own message and its child embed.
		handler(&events.MessageReactionAdd{
			GenericReaction: &events.GenericReaction{
				GenericEvent: events.NewGenericEvent(disgoClient, 0, 0),
				UserID:       victimID,
				ChannelID:    origChannelID,
				MessageID:    origMsgID,
				GuildID:      &guildID,
				Emoji:        discord.PartialEmoji{Name: &deleteEmoji},
			},
		})

		Expect(fake.Deleted).To(HaveLen(3))
		Expect(fake.Deleted[1].MessageID).To(Equal(origMsgID))
		Expect(fake.Deleted[2].MessageID).To(Equal(origEmbedID))
	})
})
