package commands

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/stats"
	"github.com/VTGare/gumi/v2"
	"github.com/VTGare/gumi/v2/gumitest"
	disgobot "github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("commandStatsEmbed", func() {
	It("fits every registered command within Discord's embed limits", func() {
		b := &bot.Bot{Router: gumi.New(gumi.Config{}), ArtworkProviders: realProviders()}
		RegisterCommands(b)

		s := stats.New(b.Router, b.ArtworkProviders)
		items, _ := s.CommandStats()
		for i := range items {
			items[i].Count = 9_999_999
		}

		Expect(len(items)).To(BeNumerically(">", 25))

		embed := commandStatsEmbed(items)
		Expect(len(embed.Fields)).To(BeNumerically("<=", 25))
		Expect(len(embed.Description)).To(BeNumerically("<=", 4096))

		for _, item := range items {
			Expect(embed.Description).To(ContainSubstring(item.Name))
		}
	})

	It("lists the counts in the given order", func() {
		embed := commandStatsEmbed([]stats.Item{
			{Name: "share", Count: 2311},
			{Name: "Find Sauce", Count: 23},
		})

		Expect(embed.Description).To(Equal("```\nshare       2311\nFind Sauce  23\n```"))
	})
})

var _ = Describe("General helpers", func() {
	It("builds an invite URL with applications.commands and SendMessagesInThreads without ManageWebhooks", func() {
		raw := inviteURL()
		u, err := url.Parse(raw)
		Expect(err).NotTo(HaveOccurred())
		Expect(u.Scheme).To(Equal("https"))
		Expect(u.Host).To(Equal("discord.com"))
		Expect(u.Path).To(Equal("/oauth2/authorize"))
		Expect(raw).To(ContainSubstring("scope=bot%20applications.commands"))

		permVal, err := strconv.ParseInt(u.Query().Get("permissions"), 10, 64)
		Expect(err).NotTo(HaveOccurred())

		perms := discord.Permissions(permVal)
		Expect(perms.Has(discord.PermissionSendMessagesInThreads)).To(BeTrue())
		Expect(perms.Has(discord.PermissionManageWebhooks)).To(BeFalse())
	})

	It("matches image extensions case-insensitively including webp", func() {
		for _, name := range []string{"art.png", "ART.PNG", "photo.JPG", "pic.JPEG", "anim.Gif", "card.WebP"} {
			Expect(hasImageExtension(name)).To(BeTrue(), name)
		}
		for _, name := range []string{"clip.mp4", "archive.zip", "notapng", ""} {
			Expect(hasImageExtension(name)).To(BeFalse(), name)
		}
	})

	It("clamps oversized embed text by UTF-16 code units", func() {
		s := strings.Repeat("日", maxFeedbackDescRunes+50)
		clamped := truncateUTF16(s, maxFeedbackDescRunes)
		Expect(utf16Len(clamped)).To(Equal(maxFeedbackDescRunes))
		Expect(clamped).To(HaveSuffix("…"))

		emoji := strings.Repeat("😀", 10)
		clampedEmoji := truncateUTF16(emoji, 5)
		Expect(utf16Len(clampedEmoji)).To(BeNumerically("<=", 5))
		Expect(clampedEmoji).To(HaveSuffix("…"))
	})

	It("wraps owner /reply SendDM errors as user-facing errors", func() {
		client, _ := gumitest.NewClient()
		client.Rest.HTTPClient().Transport = &sauceTransport{
			handler: func(req *http.Request) (*http.Response, error) {
				return sauceJSONResp(req, http.StatusForbidden, map[string]any{
					"code":    50007,
					"message": "Cannot send messages to this user",
				}), nil
			},
		}

		var lastErr error
		router := gumi.New(gumi.Config{
			OwnerIDs: []snowflake.ID{1},
			PrefixResolver: func(*disgobot.Client, snowflake.ID, snowflake.ID) []string {
				return []string{"bt!"}
			},
			ErrorHandler: func(_ *gumi.Context, err error) {
				lastErr = err
			},
		})
		router.MustRegister(ownerGroup(&bot.Bot{Client: client, Router: router})...)

		msg := gumitest.Message(client, 2000, 3000, 1, "bt!reply 999999 thanks for reporting")
		router.HandleMessage(msg)

		var userErr *gumi.UserError
		Expect(errors.As(lastErr, &userErr)).To(BeTrue())
		Expect(userErr.Message).To(ContainSubstring("999999"))
	})
})
