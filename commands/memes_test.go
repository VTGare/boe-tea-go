package commands

import (
	"strings"
	"unicode/utf8"

	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/gumi/v2"
	"github.com/VTGare/gumi/v2/gumitest"
	disgobot "github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Meme commands", func() {
	var (
		client  *disgobot.Client
		rec     *gumitest.Recorder
		router  *gumi.Router
		lastErr error
	)

	BeforeEach(func() {
		client, rec = gumitest.NewClient()
		lastErr = nil

		router = gumi.New(gumi.Config{
			PrefixResolver: func(*disgobot.Client, snowflake.ID, snowflake.ID) []string {
				return []string{"bt!"}
			},
			ErrorHandler: func(_ *gumi.Context, err error) {
				lastErr = err
			},
			AllowedMentions: &discord.AllowedMentions{
				Parse: []discord.AllowedMentionType{},
			},
		})

		b := &bot.Bot{Router: router}
		router.MustRegister(memesGroup(b)...)
	})

	It("disables mentions and stays under 2000 chars for /nuggets", func() {
		ev := gumitest.Command(42, "nuggets",
			gumitest.String("person1", "@everyone"),
			gumitest.String("person2", "<@&123456>"),
		).Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).NotTo(HaveOccurred())
		resps := rec.Responses()
		Expect(resps).To(HaveLen(1))

		content, _ := resps[0]["content"].(string)
		Expect(content).To(ContainSubstring("@everyone"))
		Expect(utf8.RuneCountInString(content)).To(BeNumerically("<=", maxMessageLen))

		am, ok := resps[0]["allowed_mentions"].(map[string]any)
		Expect(ok).To(BeTrue())
		Expect(am["parse"]).To(BeEmpty())
	})

	It("rejects oversized /nuggets input", func() {
		ev := gumitest.Command(42, "nuggets",
			gumitest.String("person1", strings.Repeat("a", maxNuggetsNameLen+1)),
			gumitest.String("person2", "9S"),
		).Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).To(HaveOccurred())
		Expect(rec.Responses()).To(BeEmpty())
	})

	It("disables mentions and stays under 2000 chars for /whois", func() {
		ev := gumitest.Command(42, "whois",
			gumitest.String("person", "@everyone <@123>"),
		).Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).NotTo(HaveOccurred())
		resps := rec.Responses()
		Expect(resps).To(HaveLen(1))

		content, _ := resps[0]["content"].(string)
		Expect(content).To(ContainSubstring("@everyone"))
		Expect(utf8.RuneCountInString(content)).To(BeNumerically("<=", maxMessageLen))

		am, ok := resps[0]["allowed_mentions"].(map[string]any)
		Expect(ok).To(BeTrue())
		Expect(am["parse"]).To(BeEmpty())
	})

	It("rejects oversized /whois input", func() {
		ev := gumitest.Command(42, "whois",
			gumitest.String("person", strings.Repeat("b", maxWhoisNameLen+1)),
		).Event(client)

		router.HandleInteraction(ev)

		Expect(lastErr).To(HaveOccurred())
		Expect(rec.Responses()).To(BeEmpty())
	})

	It("rejects oversized prefix nuggets input and disables mentions on valid prefix replies", func() {
		router.HandleMessage(gumitest.Message(client, gumitest.GuildID, gumitest.ChannelID, 42, "bt!nuggets @everyone @here"))

		Expect(lastErr).NotTo(HaveOccurred())
		reqs := rec.Requests()
		Expect(reqs).To(HaveLen(1))

		am, ok := reqs[0].Body["allowed_mentions"].(map[string]any)
		Expect(ok).To(BeTrue())
		Expect(am["parse"]).To(BeEmpty())

		router.HandleMessage(gumitest.Message(client, gumitest.GuildID, gumitest.ChannelID, 42,
			"bt!nuggets "+strings.Repeat("x", maxNuggetsNameLen+1)+" 9S",
		))
		Expect(lastErr).To(HaveOccurred())
	})
})
