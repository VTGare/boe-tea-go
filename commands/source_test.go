package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/messages"
	"github.com/VTGare/gumi/v2"
	"github.com/VTGare/gumi/v2/gumitest"
	"github.com/VTGare/sengoku"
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
		noHistoryChanID snowflake.ID = 3007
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

		c.Caches.AddChannel(gumitest.GuildChannel(map[string]any{
			"id":       noHistoryChanID.String(),
			"type":     discord.ChannelTypeGuildText,
			"guild_id": guildA.String(),
			"name":     "no-history",
			"permission_overwrites": []map[string]any{
				{
					"id":    guildA.String(),
					"type":  discord.PermissionOverwriteTypeRole,
					"allow": fmt.Sprintf("%d", discord.PermissionViewChannel),
					"deny":  fmt.Sprintf("%d", discord.PermissionReadMessageHistory),
				},
			},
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

	It("does not scan channel history for context-menu Find Sauce when target has no image", func() {
		b := &bot.Bot{Router: router}
		handler := sauce(b)

		guildAID := guildA
		ctx := &gumi.Context{
			Client:  client,
			Options: &gumi.Options{},
			Message: &discord.Message{
				ID:        200,
				GuildID:   &guildAID,
				ChannelID: publicChanID,
				Author:    discord.User{ID: userID},
			},
			TargetMessage: &discord.Message{
				ID:        201,
				GuildID:   &guildAID,
				ChannelID: publicChanID,
				Content:   "just plain text without any image",
			},
		}

		err := handler(ctx)
		Expect(err).To(Equal(messages.SauceNoImage()))
		Expect(transport.requested("/messages")).To(BeFalse())
	})

	It("falls back to scanning the last 5 channel messages for slash /sauce with no args", func() {
		signedURL := "https://cdn.discordapp.com/attachments/3000/9002/art.png?ex=6789abcd&is=67885a4d&hm=deadbeef"
		var sawLimit string

		transport.handler = func(req *http.Request) (*http.Response, error) {
			switch {
			case strings.HasSuffix(req.URL.Path, "/callback"):
				return sauceJSONResp(req, http.StatusNoContent, nil), nil
			case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/channels/"+publicChanID.String()+"/messages"):
				sawLimit = req.URL.Query().Get("limit")
				return sauceJSONResp(req, http.StatusOK, []map[string]any{
					{
						"id":         "9003",
						"channel_id": publicChanID.String(),
						"content":    "no image here",
						"timestamp":  gumitest.Timestamp,
						"author":     map[string]any{"id": "77", "username": "user"},
						"attachments": []map[string]any{
							{"id": "10", "filename": "clip.mp4", "content_type": "video/mp4", "url": "https://cdn.discordapp.com/attachments/3000/9003/clip.mp4?ex=1"},
						},
					},
					{
						"id":         "9002",
						"channel_id": publicChanID.String(),
						"content":    "check this out " + signedURL,
						"timestamp":  gumitest.Timestamp,
						"author":     map[string]any{"id": "77", "username": "artist"},
					},
				}), nil
			default:
				return sauceJSONResp(req, http.StatusOK, make(map[string]any)), nil
			}
		}

		var gotURL string
		var gotErr error

		probeRouter := gumi.New(gumi.Config{
			ErrorHandler: func(_ *gumi.Context, err error) { gotErr = err },
		})
		probeRouter.MustRegister(&gumi.Command{
			Name:        "sauce",
			Description: "probe",
			Options: []*gumi.Option{
				gumi.String("url", "url").Greedy(),
				gumi.Attachment("image", "image"),
			},
			Handler: func(ctx *gumi.Context) error {
				u, err := resolveSauceImage(ctx)
				gotURL = u
				return err
			},
		})

		ev := gumitest.Command(userID, "sauce").
			InGuild(guildA, publicChanID).
			WithPermissions(sauceRequiredPerms).
			Event(client)
		probeRouter.HandleInteraction(ev)

		Expect(gotErr).NotTo(HaveOccurred())
		Expect(sawLimit).To(Equal("5"))
		Expect(gotURL).To(Equal(signedURL))
	})

	It("skips the 5-message history fallback when ReadMessageHistory is denied on slash and prefix", func() {
		ev := gumitest.Command(userID, "sauce").
			InGuild(guildA, publicChanID).
			WithPermissions(discord.PermissionViewChannel).
			Event(client)
		router.HandleInteraction(ev)

		Expect(lastErr).To(Equal(messages.SauceNoImage()))
		Expect(transport.requested("/messages")).To(BeFalse())

		lastErr = nil
		msg := gumitest.Message(client, guildA, noHistoryChanID, userID+1, "bt!sauce")
		router.HandleMessage(msg)

		Expect(lastErr).To(Equal(messages.SauceNoImage()))
		Expect(transport.requested("/messages")).To(BeFalse())
	})

	It("sets length bounds 1..2000 on the /sauce url option", func() {
		global, _ := router.ApplicationCommands()

		var urlOpt *discord.ApplicationCommandOptionString
		for _, raw := range global {
			slash, ok := raw.(discord.SlashCommandCreate)
			if !ok || slash.Name != "sauce" {
				continue
			}
			for _, opt := range slash.Options {
				if s, ok := opt.(discord.ApplicationCommandOptionString); ok && s.Name == "url" {
					urlOpt = &s
				}
			}
		}

		Expect(urlOpt).NotTo(BeNil())
		Expect(urlOpt.MinLength).NotTo(BeNil())
		Expect(*urlOpt.MinLength).To(Equal(1))
		Expect(urlOpt.MaxLength).NotTo(BeNil())
		Expect(*urlOpt.MaxLength).To(Equal(2000))
	})
})

var _ = Describe("Sauce image extraction and embeds", func() {
	It("preserves signed Discord CDN query strings in message text", func() {
		signed := "https://cdn.discordapp.com/attachments/111/222/art.webp?ex=6789abcd&is=67885a4d&hm=0123456789abcdef&"
		msg := &discord.Message{
			Content: "here is the image: <" + signed + "> thoughts?",
		}

		Expect(findDirectMessageImage(msg)).To(Equal(signed))
		Expect(findImageMessages([]discord.Message{*msg})).To(Equal(signed))
	})

	It("skips non-image attachments and accepts image attachments", func() {
		videoType := "video/mp4"
		zipType := "application/zip"
		imgType := "image/png"

		Expect(isImageAttachment(discord.Attachment{
			Filename:    "clip.mp4",
			ContentType: &videoType,
			URL:         "https://cdn.discordapp.com/attachments/1/2/clip.mp4?ex=1",
		})).To(BeFalse())

		Expect(isImageAttachment(discord.Attachment{
			Filename:    "archive.zip",
			ContentType: &zipType,
			URL:         "https://cdn.discordapp.com/attachments/1/2/archive.zip?ex=1",
		})).To(BeFalse())

		Expect(isImageAttachment(discord.Attachment{
			Filename:    "pic",
			ContentType: &imgType,
			URL:         "https://cdn.discordapp.com/attachments/1/2/pic?ex=1",
		})).To(BeTrue())

		imgURL := "https://cdn.discordapp.com/attachments/1/2/art.jpg?ex=1&is=2&hm=3"
		msg := &discord.Message{
			Attachments: []discord.Attachment{
				{Filename: "clip.mp4", ContentType: &videoType, URL: "https://cdn.discordapp.com/attachments/1/2/clip.mp4"},
				{Filename: "archive.zip", ContentType: &zipType, URL: "https://cdn.discordapp.com/attachments/1/2/archive.zip"},
				{Filename: "art.jpg", URL: imgURL},
			},
		}

		Expect(findDirectMessageImage(msg)).To(Equal(imgURL))
		Expect(findImageMessages([]discord.Message{*msg})).To(Equal(imgURL))
	})

	It("checks all embeds for Image.URL before falling back to Thumbnail.URL", func() {
		thumbURL := "https://example.com/thumb.png"
		fullURL := "https://example.com/full.jpg?size=orig"

		msgWithBoth := &discord.Message{
			Embeds: []discord.Embed{
				{Thumbnail: &discord.EmbedResource{URL: thumbURL}},
				{Image: &discord.EmbedResource{URL: fullURL}},
			},
		}
		Expect(findDirectMessageImage(msgWithBoth)).To(Equal(fullURL))

		msgThumbOnly := &discord.Message{
			Embeds: []discord.Embed{
				{Title: "no image"},
				{Thumbnail: &discord.EmbedResource{URL: thumbURL}},
			},
		}
		Expect(findDirectMessageImage(msgThumbOnly)).To(Equal(thumbURL))
	})

	It("renders a single external URL and puts bullet separators outside markdown links", func() {
		single := sauceNAOEmbeds([]*sengoku.Sauce{
			{
				Title:      "Single",
				Similarity: 95.5,
				Pretty:     true,
				URLs: &sengoku.SauceURLs{
					Source:       "https://pixiv.net/artworks/123",
					ExternalURLs: []string{"https://twitter.com/artist/status/1"},
				},
			},
		})
		Expect(single).To(HaveLen(1))

		var extField string
		for _, f := range single[0].Fields {
			if f.Name == "External links" {
				extField = f.Value
			}
		}
		Expect(extField).To(Equal("[Twitter](https://twitter.com/artist/status/1)"))

		multi := sauceNAOEmbeds([]*sengoku.Sauce{
			{
				Title:      "Multi",
				Similarity: 95.5,
				Pretty:     true,
				URLs: &sengoku.SauceURLs{
					ExternalURLs: []string{
						"https://twitter.com/artist/status/1",
						"https://danbooru.donmai.us/posts/2",
						"https://example.com/3",
					},
				},
			},
		})
		Expect(multi).To(HaveLen(1))

		extField = ""
		for _, f := range multi[0].Fields {
			if f.Name == "External links" {
				extField = f.Value
			}
		}
		Expect(extField).To(Equal("[Twitter](https://twitter.com/artist/status/1) • [Danbooru](https://danbooru.donmai.us/posts/2) • [URL 3](https://example.com/3)"))
	})

	It("caps External links at 1024 chars without slicing markdown links", func() {
		urls := make([]string, 30)
		for i := range urls {
			urls[i] = fmt.Sprintf("https://example.com/very/long/artwork/path/number/%040d", i)
		}

		res := sauceNAOEmbeds([]*sengoku.Sauce{
			{
				Title:      "Many links",
				Similarity: 90,
				Pretty:     true,
				URLs:       &sengoku.SauceURLs{ExternalURLs: urls},
			},
		})

		var extField string
		for _, f := range res[0].Fields {
			if f.Name == "External links" {
				extField = f.Value
			}
		}

		Expect(extField).NotTo(BeEmpty())
		Expect(len(extField)).To(BeNumerically("<=", sauceMaxExtLinksLen))
		Expect(extField).To(HaveSuffix(")"))
		Expect(strings.Count(extField, "[")).To(Equal(strings.Count(extField, "]")))
	})

	DescribeTable("extractImageURL handles delimiters, query strings, and non-image paths",
		func(input, want string) {
			Expect(extractImageURL(input)).To(Equal(want))
		},
		Entry("plain URL", "https://example.com/a.png", "https://example.com/a.png"),
		Entry("signed Discord CDN URL",
			"https://cdn.discordapp.com/attachments/1/2/art.png?ex=6789&is=6788&hm=deadbeef",
			"https://cdn.discordapp.com/attachments/1/2/art.png?ex=6789&is=6788&hm=deadbeef",
		),
		Entry("markdown link excludes closing paren",
			"[art](https://cdn.discordapp.com/attachments/1/2/art.png?ex=6789&hm=abc)",
			"https://cdn.discordapp.com/attachments/1/2/art.png?ex=6789&hm=abc",
		),
		Entry("parenthesized URL excludes closing paren",
			"(https://example.com/a.jpg?w=100)",
			"https://example.com/a.jpg?w=100",
		),
		Entry("path segment after extension does not match",
			"https://example.com/a.png/not-an-image",
			"",
		),
		Entry("fragment is excluded",
			"https://example.com/a.png?ex=1#frag",
			"https://example.com/a.png?ex=1",
		),
	)

	It("accepts extensionless HTTP(S) embed image and thumbnail URLs and falls back to ProxyURL", func() {
		bskyURL := "https://cdn.bsky.app/img/feed_fullsize/plain/did:plc:abc123/bafkreihdwdcefgh4dqkjv67uzcmw7ojee6xedzdetojuzjevtenxquvyku@jpeg"
		pbsURL := "https://pbs.twimg.com/media/AbCdEfG?format=jpg&name=large"
		proxyURL := "https://media.discordapp.net/attachments/1/2/art?format=webp"

		Expect(findDirectMessageImage(&discord.Message{
			Embeds: []discord.Embed{{Image: &discord.EmbedResource{URL: bskyURL}}},
		})).To(Equal(bskyURL))

		Expect(findDirectMessageImage(&discord.Message{
			Embeds: []discord.Embed{{Thumbnail: &discord.EmbedResource{URL: pbsURL}}},
		})).To(Equal(pbsURL))

		Expect(findDirectMessageImage(&discord.Message{
			Embeds: []discord.Embed{{Image: &discord.EmbedResource{ProxyURL: proxyURL}}},
		})).To(Equal(proxyURL))

		Expect(findDirectMessageImage(&discord.Message{
			Embeds: []discord.Embed{{Image: &discord.EmbedResource{URL: "javascript:alert(1)"}}},
		})).To(BeEmpty())
	})

	It("guards whitespace-only source.Author and caps title, Artist, and URL fields", func() {
		longName := strings.Repeat("a", 1200)
		longURL := "https://example.com/" + strings.Repeat("x", 1200)

		res := sauceNAOEmbeds([]*sengoku.Sauce{
			{
				Title:      strings.Repeat("あ", 300),
				Similarity: 91.2,
				Pretty:     true,
				Author:     &sengoku.SauceAuthor{Name: "   ", URL: "\t"},
			},
			{
				Title:      "URL only author",
				Similarity: 88.0,
				Pretty:     true,
				Author:     &sengoku.SauceAuthor{Name: "   ", URL: "  https://pixiv.net/users/42  "},
			},
			{
				Title:      "Oversized fields",
				Similarity: 90.0,
				Pretty:     true,
				Author:     &sengoku.SauceAuthor{Name: longName, URL: "https://pixiv.net/users/1"},
				URLs:       &sengoku.SauceURLs{Source: longURL},
			},
		})

		Expect(res).To(HaveLen(3))
		Expect(utf8.RuneCountInString(res[0].Title)).To(BeNumerically("<=", sauceMaxTitleRunes))

		for _, f := range res[0].Fields {
			Expect(f.Name).NotTo(Equal("Artist"))
		}

		var artistVal string
		for _, f := range res[1].Fields {
			if f.Name == "Artist" {
				artistVal = f.Value
			}
		}
		Expect(artistVal).To(Equal("[Unknown](https://pixiv.net/users/42)"))

		var cappedArtist, cappedURL string
		for _, f := range res[2].Fields {
			switch f.Name {
			case "Artist":
				cappedArtist = f.Value
			case "URL":
				cappedURL = f.Value
			}
		}
		Expect(utf16Len(cappedArtist)).To(BeNumerically("<=", maxEmbedFieldValueLen))
		Expect(cappedArtist).To(HaveSuffix("…"))
		Expect(utf16Len(cappedURL)).To(BeNumerically("<=", maxEmbedFieldValueLen))
		Expect(cappedURL).To(HaveSuffix("…"))
	})
})
