package messages

import "fmt"

type BaseEmbed struct {
	Title       string
	Description string
}

type CommandHelp struct {
	Usage   string
	Example string
}

type About struct {
	Title         string
	Description   string
	SupportServer string
	InviteLink    string
	Patreon       string
}

type UserProfile struct {
	Title     string
	Settings  string
	DM        string
	Crosspost string
	Stats     string
	Groups    string
	Bookmarks string
}

type UserGroups struct {
	Title       string
	Description string
	Group       string
	Pair        string
	Parent      string
	Children    string
}

func SearchWarningEmbed() *BaseEmbed {
	return &BaseEmbed{
		Title:       "⚠ Warning!",
		Description: "Boe Tea's artworks database __may contain not safe for work results__, **there's no good way to filter them.** Use controls below to skip this warning.",
	}
}

func AboutEmbed() *About {
	return &About{
		Title: "ℹ About",
		Description: fmt.Sprintf(
			"Boe Tea is an artwork bot for all your artwork related needs. %v\n***%v:***\n%v\nYou guys are epic!",
			"If you want to copy the invite link, simply right-click it and press Copy Link.",
			"Many thanks to my early patrons",
			"• Nom\n• Danyo\n• tuba\n• Jeffrey\n• ... and other anonymous supporters!",
		),
		SupportServer: "Support server",
		InviteLink:    "Invite link",
		Patreon:       "Patreon",
	}
}

func BookmarkRemovedEmbed() *BaseEmbed {
	return &BaseEmbed{
		Title:       "💔 Successfully removed a bookmark",
		Description: "If you dislike direct messages, disable them by running `/profile dm off`",
	}
}
