package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/messages"
	"github.com/VTGare/gumi/v2"
	"github.com/VTGare/gumi/v2/gumitest"
	disgobot "github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type sauceTransport struct {
	mu      sync.Mutex
	paths   []string
	handler func(*http.Request) (*http.Response, error)
}

func (t *sauceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.paths = append(t.paths, req.Method+" "+req.URL.Path)
	t.mu.Unlock()

	if t.handler != nil {
		return t.handler(req)
	}

	return sauceJSONResp(req, http.StatusOK, make(map[string]any)), nil
}

func (t *sauceTransport) requested(substr string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()

	for _, p := range t.paths {
		if strings.Contains(p, substr) {
			return true
		}
	}

	return false
}

func sauceJSONResp(req *http.Request, status int, payload any) *http.Response {
	body := ""
	if payload != nil {
		raw, err := json.Marshal(payload)
		Expect(err).NotTo(HaveOccurred())
		body = string(raw)
	}

	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    req,
	}
}

var _ = Describe("Sauce message link authorization", func() {
	const (
		guildA          snowflake.ID = 2000
		guildB          snowflake.ID = 2001
		publicChanID    snowflake.ID = 3000
		privateChanID   snowflake.ID = 3001
		otherGuildChID  snowflake.ID = 3002
		threadInPrivID  snowflake.ID = 3003
		threadInPubID   snowflake.ID = 3004
		privThreadPubID snowflake.ID = 3005
		uncachedChanID  snowflake.ID = 3006
		dmChanID        snowflake.ID = 3099
		targetMsgID     snowflake.ID = 9001
		userID          snowflake.ID = 42
		staffRoleID     snowflake.ID = 500
	)

	var (
		client    *disgobot.Client
		transport *sauceTransport
		router    *gumi.Router
		lastErr   error
		targetURL = "https://cdn.discordapp.com/attachments/3000/9001/art.png"
	)

	seedGuild := func(c *disgobot.Client) {
		c.Caches.AddGuild(discord.CacheGuild{
			Guild: discord.Guild{ID: guildA, OwnerID: 999999},
		})
		c.Caches.AddRole(discord.Role{
			ID:          guildA,
			GuildID:     guildA,
			Permissions: discord.PermissionViewChannel | discord.PermissionReadMessageHistory,
		})
		c.Caches.AddRole(discord.Role{
			ID:      staffRoleID,
			GuildID: guildA,
		})

		c.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":       publicChanID.String(),
			"type":     discord.ChannelTypeGuildText,
			"guild_id": guildA.String(),
			"name":     "public",
		}))

		c.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":       privateChanID.String(),
			"type":     discord.ChannelTypeGuildText,
			"guild_id": guildA.String(),
			"name":     "private",
			"permission_overwrites": []map[string]any{
				{
					"id":    guildA.String(),
					"type":  discord.PermissionOverwriteTypeRole,
					"allow": "0",
					"deny":  fmt.Sprintf("%d", discord.PermissionViewChannel),
				},
				{
					"id":    staffRoleID.String(),
					"type":  discord.PermissionOverwriteTypeRole,
					"allow": fmt.Sprintf("%d", discord.PermissionViewChannel|discord.PermissionReadMessageHistory),
					"deny":  "0",
				},
			},
		}))

		c.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":       otherGuildChID.String(),
			"type":     discord.ChannelTypeGuildText,
			"guild_id": guildB.String(),
			"name":     "secret-in-guild-b",
		}))

		c.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":        threadInPrivID.String(),
			"type":      discord.ChannelTypeGuildPublicThread,
			"guild_id":  guildA.String(),
			"parent_id": privateChanID.String(),
			"name":      "private-thread-child",
		}))

		c.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":        threadInPubID.String(),
			"type":      discord.ChannelTypeGuildPublicThread,
			"guild_id":  guildA.String(),
			"parent_id": publicChanID.String(),
			"name":      "public-thread-child",
		}))

		c.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":        privThreadPubID.String(),
			"type":      discord.ChannelTypeGuildPrivateThread,
			"guild_id":  guildA.String(),
			"parent_id": publicChanID.String(),
			"name":      "private-thread",
		}))
	}

	BeforeEach(func() {
		client, _ = gumitest.NewClient()
		seedGuild(client)
		lastErr = nil

		transport = &sauceTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				switch {
				case strings.HasSuffix(req.URL.Path, "/callback"):
					return sauceJSONResp(req, http.StatusNoContent, nil), nil
				case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/messages/"+targetMsgID.String()):
					return sauceJSONResp(req, http.StatusOK, map[string]any{
						"id":         targetMsgID.String(),
						"channel_id": publicChanID.String(),
						"content":    "",
						"timestamp":  gumitest.Timestamp,
						"author":     map[string]any{"id": "77", "username": "artist"},
						"attachments": []map[string]any{
							{"id": "1", "filename": "art.png", "url": targetURL},
						},
					}), nil
				case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/channels/"+uncachedChanID.String()):
					return sauceJSONResp(req, http.StatusOK, map[string]any{
						"id":       uncachedChanID.String(),
						"type":     discord.ChannelTypeGuildText,
						"guild_id": guildA.String(),
						"name":     "uncached-public",
					}), nil
				case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/guilds/"+guildA.String()+"/members/"+userID.String()):
					return sauceJSONResp(req, http.StatusOK, map[string]any{
						"user":      map[string]any{"id": userID.String(), "username": "user42"},
						"roles":     []string{},
						"joined_at": gumitest.Timestamp,
					}), nil
				case req.Method == http.MethodGet && strings.Contains(req.URL.Path, "/thread-members/"):
					return sauceJSONResp(req, http.StatusNotFound, map[string]any{"code": 10013, "message": "Unknown Member"}), nil
				default:
					return sauceJSONResp(req, http.StatusOK, make(map[string]any)), nil
				}
			},
		}
		client.Rest.HTTPClient().Transport = transport

		router = gumi.New(gumi.Config{
			PrefixResolver: func(*disgobot.Client, snowflake.ID, snowflake.ID) []string {
				return []string{"bt!"}
			},
			ErrorHandler: func(_ *gumi.Context, err error) {
				lastErr = err
			},
		})

		b := &bot.Bot{Router: router}
		router.MustRegister(sourceGroup(b)...)
	})

	msgLink := func(guildID, channelID, messageID snowflake.ID) string {
		return fmt.Sprintf("https://discord.com/channels/%d/%d/%d", guildID, channelID, messageID)
	}

	It("rejects cross-guild message links without fetching the message", func() {
		ev := gumitest.Command(userID, "sauce",
			gumitest.String("url", msgLink(guildB, otherGuildChID, targetMsgID)),
		).InGuild(guildA, publicChanID).Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).To(BeAssignableToTypeOf(&messages.UserErr{}))
		Expect(transport.requested("/messages/")).To(BeFalse())
	})

	It("rejects message links invoked from DMs without fetching the message", func() {
		ev := gumitest.Command(userID, "sauce",
			gumitest.String("url", msgLink(guildA, publicChanID, targetMsgID)),
		).InDM(dmChanID).Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).To(BeAssignableToTypeOf(&messages.UserErr{}))
		Expect(transport.requested("/messages/")).To(BeFalse())
	})

	It("rejects spoofed guild ID when the target channel belongs to another guild", func() {
		ev := gumitest.Command(userID, "sauce",
			gumitest.String("url", msgLink(guildA, otherGuildChID, targetMsgID)),
		).InGuild(guildA, publicChanID).Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).To(BeAssignableToTypeOf(&messages.UserErr{}))
		Expect(transport.requested("/messages/")).To(BeFalse())
	})

	It("rejects same-guild private channel when invoker lacks view permission", func() {
		ev := gumitest.Command(userID, "sauce",
			gumitest.String("url", msgLink(guildA, privateChanID, targetMsgID)),
		).InGuild(guildA, publicChanID).Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).To(BeAssignableToTypeOf(&messages.UserErr{}))
		Expect(transport.requested("/messages/")).To(BeFalse())
	})

	It("rejects prefix command links to private channels instead of falling through", func() {
		msg := gumitest.Message(client, guildA, publicChanID, userID, "bt!sauce "+msgLink(guildA, privateChanID, targetMsgID))

		router.HandleMessage(msg)

		Expect(lastErr).To(BeAssignableToTypeOf(&messages.UserErr{}))
		Expect(transport.requested("/messages/")).To(BeFalse())
	})

	It("rejects threads inside private channels when invoker lacks parent channel permissions", func() {
		ev := gumitest.Command(userID, "sauce",
			gumitest.String("url", msgLink(guildA, threadInPrivID, targetMsgID)),
		).InGuild(guildA, publicChanID).Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).To(BeAssignableToTypeOf(&messages.UserErr{}))
		Expect(transport.requested("/messages/")).To(BeFalse())
	})

	It("rejects private threads when invoker is not a thread member", func() {
		ev := gumitest.Command(userID, "sauce",
			gumitest.String("url", msgLink(guildA, privThreadPubID, targetMsgID)),
		).InGuild(guildA, publicChanID).Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).To(BeAssignableToTypeOf(&messages.UserErr{}))
		Expect(transport.requested("/messages/")).To(BeFalse())
	})

	It("allows authorized same-guild lookups in public, permitted private, uncached, and thread channels", func() {
		var gotURL string
		var gotErr error

		probeRouter := gumi.New(gumi.Config{
			ErrorHandler: func(_ *gumi.Context, err error) {
				gotErr = err
			},
		})
		probeRouter.MustRegister(&gumi.Command{
			Name:        "probe",
			Description: "probe",
			Options: []*gumi.Option{
				gumi.String("url", "link").Require(),
			},
			Handler: func(ctx *gumi.Context) error {
				u, err := findImageMessageReference(ctx, ctx.Options.String("url"))
				gotURL = u
				return err
			},
		})

		// Public channel.
		ev := gumitest.Command(userID, "probe",
			gumitest.String("url", msgLink(guildA, publicChanID, targetMsgID)),
		).InGuild(guildA, publicChanID).Event(client)
		probeRouter.HandleInteraction(ev)
		Expect(gotErr).NotTo(HaveOccurred())
		Expect(gotURL).To(Equal(targetURL))

		// Private channel with staff role.
		gotURL, gotErr = "", nil
		ev = gumitest.Command(userID, "probe",
			gumitest.String("url", msgLink(guildA, privateChanID, targetMsgID)),
		).InGuild(guildA, publicChanID).WithRoles(staffRoleID).Event(client)
		probeRouter.HandleInteraction(ev)
		Expect(gotErr).NotTo(HaveOccurred())
		Expect(gotURL).To(Equal(targetURL))

		// Public thread inside public channel.
		gotURL, gotErr = "", nil
		ev = gumitest.Command(userID, "probe",
			gumitest.String("url", msgLink(guildA, threadInPubID, targetMsgID)),
		).InGuild(guildA, publicChanID).Event(client)
		probeRouter.HandleInteraction(ev)
		Expect(gotErr).NotTo(HaveOccurred())
		Expect(gotURL).To(Equal(targetURL))

		// Uncached channel fetched via REST and verified to belong to guildA.
		gotURL, gotErr = "", nil
		ev = gumitest.Command(userID, "probe",
			gumitest.String("url", msgLink(guildA, uncachedChanID, targetMsgID)),
		).InGuild(guildA, publicChanID).Event(client)
		probeRouter.HandleInteraction(ev)
		Expect(gotErr).NotTo(HaveOccurred())
		Expect(gotURL).To(Equal(targetURL))
	})

	It("falls back to REST GetMember when Message.Member is nil", func() {
		var gotURL string
		var gotErr error

		probeRouter := gumi.New(gumi.Config{
			PrefixResolver: func(*disgobot.Client, snowflake.ID, snowflake.ID) []string { return []string{"bt!"} },
			ErrorHandler:   func(_ *gumi.Context, err error) { gotErr = err },
		})
		probeRouter.MustRegister(&gumi.Command{
			Name:        "probe",
			Description: "probe",
			Options: []*gumi.Option{
				gumi.String("url", "link").Require(),
			},
			Handler: func(ctx *gumi.Context) error {
				u, err := findImageMessageReference(ctx, ctx.Options.String("url"))
				gotURL = u
				return err
			},
		})

		msg := gumitest.Message(client, guildA, publicChanID, userID, "bt!probe "+msgLink(guildA, publicChanID, targetMsgID))
		msg.Message.Member = nil
		probeRouter.HandleMessage(msg)

		Expect(gotErr).NotTo(HaveOccurred())
		Expect(gotURL).To(Equal(targetURL))
		Expect(transport.requested("/members/42")).To(BeTrue())
	})

	It("disables prefix invocation on Find Sauce", func() {
		b := &bot.Bot{Router: router}
		var findSauce *gumi.Command
		for _, cmd := range sourceGroup(b) {
			if cmd.Name == "Find Sauce" {
				findSauce = cmd
				break
			}
		}

		Expect(findSauce).NotTo(BeNil())
		Expect(findSauce.DisablePrefix).To(BeTrue())

		msg := gumitest.Message(client, guildA, publicChanID, userID, `bt!"Find Sauce" `+msgLink(guildA, privateChanID, targetMsgID))
		router.HandleMessage(msg)

		Expect(lastErr).NotTo(HaveOccurred())
		Expect(transport.requested("/messages")).To(BeFalse())
	})

	It("rejects cross-channel, cross-guild, and DM-to-guild TargetMessage without calling GetMessages", func() {
		b := &bot.Bot{Router: router}
		handler := sauce(b)

		guildAID := guildA
		guildBID := guildB
		member := &discord.Member{GuildID: guildA, User: discord.User{ID: userID}}

		cases := []struct {
			name string
			ctx  *gumi.Context
		}{
			{
				name: "cross-channel private channel",
				ctx: &gumi.Context{
					Client:  client,
					Options: &gumi.Options{},
					Message: &discord.Message{
						ID:        100,
						GuildID:   &guildAID,
						ChannelID: publicChanID,
						Author:    discord.User{ID: userID},
						Member:    member,
					},
					TargetMessage: &discord.Message{
						ID:        targetMsgID,
						GuildID:   &guildAID,
						ChannelID: privateChanID,
					},
				},
			},
			{
				name: "cross-guild",
				ctx: &gumi.Context{
					Client:  client,
					Options: &gumi.Options{},
					Message: &discord.Message{
						ID:        101,
						GuildID:   &guildAID,
						ChannelID: publicChanID,
						Author:    discord.User{ID: userID},
						Member:    member,
					},
					TargetMessage: &discord.Message{
						ID:        targetMsgID,
						GuildID:   &guildBID,
						ChannelID: otherGuildChID,
					},
				},
			},
			{
				name: "DM to guild",
				ctx: &gumi.Context{
					Client:  client,
					Options: &gumi.Options{},
					Message: &discord.Message{
						ID:        102,
						ChannelID: dmChanID,
						Author:    discord.User{ID: userID},
					},
					TargetMessage: &discord.Message{
						ID:        targetMsgID,
						GuildID:   &guildAID,
						ChannelID: publicChanID,
					},
				},
			},
		}

		for _, tc := range cases {
			transport.mu.Lock()
			transport.paths = nil
			transport.mu.Unlock()

			err := handler(tc.ctx)
			Expect(err).To(Equal(messages.SauceAccessDenied()), tc.name)
			Expect(transport.requested("/messages")).To(BeFalse(), tc.name)
		}
	})
})
