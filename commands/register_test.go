package commands

import (
	"time"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/artworks/bluesky"
	"github.com/VTGare/boe-tea-go/artworks/deviant"
	"github.com/VTGare/boe-tea-go/artworks/pixiv"
	"github.com/VTGare/boe-tea-go/artworks/twitter"
	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/gumi/v2"
	"github.com/disgoorg/disgo/discord"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// realProviders are the providers main registers.
func realProviders() []artworks.Provider {
	return []artworks.Provider{twitter.New(), deviant.New(), bluesky.New(), pixiv.New("")}
}

var _ = Describe("RegisterCommands", func() {
	It("registers every command without validation errors", func() {
		b := &bot.Bot{Router: gumi.New(gumi.Config{}), ArtworkProviders: realProviders()}

		Expect(func() { RegisterCommands(b) }).NotTo(Panic())
		Expect(b.Router.Commands()).NotTo(BeEmpty())
	})

	It("gives every provider a /set toggle under its key and aliases", func() {
		b := &bot.Bot{Router: gumi.New(gumi.Config{}), ArtworkProviders: realProviders()}
		RegisterCommands(b)

		for _, p := range b.ArtworkProviders {
			info := p.Info()
			Expect(b.Router.Lookup("set", info.Key)).NotTo(BeNil(), info.Key)

			for _, alias := range info.Aliases {
				Expect(b.Router.Lookup("set", alias)).To(BeIdenticalTo(b.Router.Lookup("set", info.Key)))
			}
		}
	})

	It("keeps the old prefix names of merged commands", func() {
		b := &bot.Bot{Router: gumi.New(gumi.Config{}), ArtworkProviders: realProviders()}
		RegisterCommands(b)

		for _, name := range []string{
			"share", "si", "shareexclude", "ex", "crosspostexclude", "cp",
			"unbookmark", "unfav", "userset", "ls",
		} {
			Expect(b.Router.Lookup(name)).NotTo(BeNil(), name)
		}
	})

	It("registers only the merged slash commands", func() {
		b := &bot.Bot{Router: gumi.New(gumi.Config{}), ArtworkProviders: realProviders()}
		RegisterCommands(b)

		global, _ := b.Router.ApplicationCommands()
		names := make([]string, 0, len(global))
		for _, c := range global {
			names = append(names, c.CommandName())
		}

		Expect(names).To(ContainElements("share", "groups", "bookmarks", "profile", "Find Sauce", "Find Sauce (Private)"))
		for _, old := range []string{"shareexclude", "crosspostexclude", "newgroup", "unbookmark", "userset", "reply", "cake"} {
			Expect(names).NotTo(ContainElement(old))
		}
	})

	It("sets guild contexts, permissions, defers, cooldowns, and prefix-only metadata", func() {
		b := &bot.Bot{Router: gumi.New(gumi.Config{}), ArtworkProviders: realProviders()}
		RegisterCommands(b)

		guildOnly := []discord.InteractionContextType{discord.InteractionContextTypeGuild}

		settingsCmd := b.Router.Lookup("settings")
		Expect(settingsCmd).NotTo(BeNil())
		Expect(settingsCmd.Contexts).To(Equal(guildOnly))
		Expect(settingsCmd.DefaultMemberPermissions).To(BeNil())
		Expect(settingsCmd.Defer).To(BeTrue())
		Expect(settingsCmd.Ephemeral).To(BeTrue())

		setCmd := b.Router.Lookup("set")
		Expect(setCmd).NotTo(BeNil())
		Expect(setCmd.Contexts).To(Equal(guildOnly))
		Expect(setCmd.DefaultMemberPermissions).NotTo(BeNil())
		Expect(*setCmd.DefaultMemberPermissions).To(Equal(discord.PermissionManageGuild))

		channelsCmd := b.Router.Lookup("channels")
		Expect(channelsCmd).NotTo(BeNil())
		Expect(channelsCmd.Contexts).To(Equal(guildOnly))
		Expect(channelsCmd.DefaultMemberPermissions).To(BeNil())

		channelsList := b.Router.Lookup("channels", "list")
		Expect(channelsList).NotTo(BeNil())
		Expect(channelsList.Defer).To(BeTrue())

		replyCmd := b.Router.Lookup("reply")
		Expect(replyCmd).NotTo(BeNil())
		Expect(replyCmd.DisableSlash).To(BeTrue())

		Expect(b.Router.Lookup("cake")).To(BeNil())

		feedbackCmd := b.Router.Lookup("feedback")
		Expect(feedbackCmd).NotTo(BeNil())
		Expect(feedbackCmd.Defer).To(BeTrue())
		Expect(feedbackCmd.Cooldown).NotTo(BeNil())
		Expect(feedbackCmd.Cooldown.Per).To(Equal(60 * time.Second))
		Expect(feedbackCmd.Options).NotTo(BeEmpty())
		Expect(feedbackCmd.Options[0].MinLength).NotTo(BeNil())
		Expect(*feedbackCmd.Options[0].MinLength).To(Equal(1))
		Expect(feedbackCmd.Options[0].MaxLength).NotTo(BeNil())
		Expect(*feedbackCmd.Options[0].MaxLength).To(Equal(4096))
	})
})
