package commands

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/internal/arrays"
	"github.com/VTGare/boe-tea-go/internal/dgoutils"
	"github.com/VTGare/boe-tea-go/internal/embeds"
	"github.com/VTGare/boe-tea-go/internal/sender"
	"github.com/VTGare/boe-tea-go/internal/widget"
	"github.com/VTGare/boe-tea-go/messages"
	"github.com/VTGare/boe-tea-go/store"
	"github.com/VTGare/gumi/v2"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

const (
	maxGroupNameLen       = 64
	maxGroupsPerPage      = 10
	maxGroupPageChars     = 5500
	maxEmbedTitleLen      = 256
	maxEmbedFieldNameLen  = 256
	maxEmbedFieldValueLen = 1024
	maxEmbedDescLen       = 4096
)

// userGroup registers user group commands.
func userGroup(b *bot.Bot) []*gumi.Command {
	userCooldown := func() *gumi.Cooldown {
		return gumi.NewCooldown(gumi.CooldownUser, 1, 10*time.Second)
	}

	groupCommands := []*gumi.Command{
		{
			Name:        "list",
			Description: "Shows all crosspost groups.",
			Examples:    []string{"groups list"},
			Handler:     groups(b),
		},
		{
			Name:        "create",
			Description: "Creates a new crosspost group.",
			Options: []*gumi.Option{
				gumi.String("name", "Group name").Require().WithLength(1, maxGroupNameLen),
				gumi.Channel("parent", "Parent channel").Require(),
			},
			Examples: []string{"groups create lewds #nsfw"},
			Handler:  newGroup(b),
		},
		{
			Name:        "pair",
			Description: "Creates a new crosspost pair.",
			Options: []*gumi.Option{
				gumi.String("name", "Pair name").Require().WithLength(1, maxGroupNameLen),
				gumi.Channel("first", "First channel").Require().
					WithChannelTypes(discord.ChannelTypeGuildText),
				gumi.Channel("second", "Second channel").Require().
					WithChannelTypes(discord.ChannelTypeGuildText),
			},
			Examples: []string{"groups pair lewds #nsfw #nsfw-pics"},
			Handler:  newPair(b),
		},
		{
			Name:        "delete",
			Description: "Deletes a crosspost group.",
			Options: []*gumi.Option{
				gumi.String("name", "Group name").Require(),
			},
			Examples: []string{"groups delete schooldays"},
			Handler:  delGroup(b),
		},
		{
			Name:        "add",
			Description: "Adds channels to a crosspost group.",
			Options: []*gumi.Option{
				gumi.String("group", "Group name").Require(),
				gumi.String("channels", "Channels to add").Require().Greedy(),
			},
			Examples: []string{"groups add myCoolGroup #coolchannel #coolerchannel"},
			Handler:  push(b),
		},
		{
			Name:        "remove",
			Description: "Removes channels from a crosspost group.",
			Options: []*gumi.Option{
				gumi.String("group", "Group name").Require(),
				gumi.String("channels", "Channels to remove").Require().Greedy(),
			},
			Examples: []string{"groups remove cuteAnimeGirls #nsfw-channel #cat-pics"},
			Handler:  remove(b),
		},
		{
			Name:        "parent",
			Description: "Changes the parent channel of a crosspost group.",
			Options: []*gumi.Option{
				gumi.String("group", "Group name").Require(),
				gumi.Channel("parent", "New parent channel").Require(),
			},
			Examples: []string{"groups parent cuteAnimeGirls #anime-pics"},
			Handler:  editParent(b),
		},
		{
			Name:        "rename",
			Description: "Renames a crosspost group.",
			Options: []*gumi.Option{
				gumi.String("from", "Current name").Require(),
				gumi.String("to", "New name").Require().WithLength(1, maxGroupNameLen),
			},
			Examples: []string{"groups rename cuteAnimeGirls AnimeGirls"},
			Handler:  rename(b),
		},
		{
			Name:        "copy",
			Description: "Copies a crosspost group with a different parent channel.",
			Options: []*gumi.Option{
				gumi.String("from", "Source group").Require(),
				gumi.String("to", "New group").Require().WithLength(1, maxGroupNameLen),
				gumi.Channel("parent", "New parent channel").Require(),
			},
			Examples: []string{"groups copy sfw1 sfw2 #za-warudo"},
			Handler:  copyGroup(b),
		},
	}

	bookmarkCommands := []*gumi.Command{
		{
			Name:        "list",
			Description: "Shows your bookmarks.",
			Cooldown:    userCooldown(),
			Options: []*gumi.Option{
				gumi.String("sort", "How to sort bookmarks").WithChoices(
					gumi.Choice{Name: "time", Value: "time"},
					gumi.Choice{Name: "popularity", Value: "popularity"},
				),
				gumi.String("order", "Sort direction").WithChoices(
					gumi.Choice{Name: "asc", Value: "asc"},
					gumi.Choice{Name: "desc", Value: "desc"},
				),
				gumi.String("mode", "Which bookmarks to show").WithChoices(
					gumi.Choice{Name: "all", Value: "all"},
					gumi.Choice{Name: "sfw", Value: "sfw"},
					gumi.Choice{Name: "nsfw", Value: "nsfw"},
				),
				gumi.String("during", "Only include recent bookmarks").WithChoices(
					gumi.Choice{Name: "day", Value: "day"},
					gumi.Choice{Name: "week", Value: "week"},
					gumi.Choice{Name: "month", Value: "month"},
				),
			},
			Examples: []string{"bookmarks list popularity asc"},
			Handler:  bookmarks(b),
		},
		{
			Name:        "remove",
			Description: "Removes a bookmark by its ID or URL.",
			Cooldown:    gumi.NewCooldown(gumi.CooldownUser, 1, 15*time.Second),
			Options: []*gumi.Option{
				gumi.String("query", "Artwork ID or URL").Require(),
			},
			Examples: []string{"bookmarks remove 69"},
			Handler:  unfav(b),
		},
	}

	profileCommands := []*gumi.Command{
		{
			Name:        "show",
			Description: "Shows your settings and stats.",
			Examples:    []string{"profile"},
			Handler:     showUserProfile(b),
		},
		userToggle(b, "dm", "Sends you a DM when you add or remove a bookmark."),
		userToggle(b, "crosspost", "Crossposts artworks you share to your crosspost groups."),
		userToggle(b, "ignore", "Makes Boe Tea ignore artwork links you post."),
	}

	for _, sub := range slices.Concat(groupCommands, profileCommands) {
		sub.Cooldown = userCooldown()
	}

	return []*gumi.Command{
		{
			Name:        "groups",
			Category:    "User",
			Aliases:     []string{"ls", "list"},
			Description: "Shows or changes your crosspost groups.",
			Default:     "list",
			Subcommands: groupCommands,
		},
		{
			Name:        "bookmarks",
			Category:    "User",
			Aliases:     []string{"favorites", "favourites", "favs"},
			Description: "Shows or removes your bookmarks.",
			Default:     "list",
			Subcommands: bookmarkCommands,
		},
		{
			Name:        "profile",
			Category:    "User",
			Aliases:     []string{"userset"},
			Description: "Shows or changes your settings.",
			Default:     "show",
			Subcommands: profileCommands,
		},
		oldPrefixCommand(bookmarkCommands[1], "unbookmark", "unfav", "unfavourite", "unfavorite"),
	}
}

// oldPrefixCommand copies a subcommand into a hidden, prefix-only root
// command under the name it had before it moved into a group.
func oldPrefixCommand(sub *gumi.Command, name string, aliases ...string) *gumi.Command {
	return &gumi.Command{
		Name:         name,
		Category:     "User",
		Aliases:      aliases,
		Description:  sub.Description,
		Cooldown:     sub.Cooldown,
		Options:      sub.Options,
		Handler:      sub.Handler,
		DisableSlash: true,
		Hidden:       true,
	}
}

func userToggle(b *bot.Bot, setting, description string) *gumi.Command {
	return &gumi.Command{
		Name:        setting,
		Description: description,
		Options: []*gumi.Option{
			gumi.Boolean("value", "On or off").Require(),
		},
		Examples: []string{"profile " + setting + " off"},
		Handler: func(ctx *gumi.Context) error {
			return changeUserSettings(b, ctx, setting, ctx.Options.Bool("value"))
		},
	}
}

func groups(b *bot.Bot) gumi.Handler {
	type groupField struct {
		Name  string
		Value string
	}

	return func(ctx *gumi.Context) error {
		user, err := initUser(b, ctx)
		if err != nil {
			return err
		}

		locale := messages.UserGroupsEmbed(ctx.Author().Username)

		var pairs, regular []groupField
		for _, group := range user.Groups {
			var category, header string
			if group.IsPair {
				category = locale.Pair
			} else {
				category = locale.Group
				header = fmt.Sprintf(
					"**%v:** <#%v> | `%v`\n**%v:**\n",
					locale.Parent, group.Parent, group.Parent,
					locale.Children,
				)
			}

			field := groupField{
				Name:  truncateUTF16(fmt.Sprintf("%v «%v»", category, group.Name), maxEmbedFieldNameLen),
				Value: formatGroupFieldValue(header, group.Children),
			}

			if group.IsPair {
				pairs = append(pairs, field)
			} else {
				regular = append(regular, field)
			}
		}

		fields := slices.Concat(pairs, regular)
		if len(fields) == 0 {
			eb := embeds.NewBuilder()
			eb.Title(locale.Title).Description(locale.Description)

			return replyPages(ctx, b, []discord.Embed{eb.Finalize()})
		}

		baseChars := utf16Len(locale.Title) + utf16Len(locale.Description)

		var chunks [][]groupField
		var cur []groupField
		curChars := baseChars
		for _, f := range fields {
			fieldChars := utf16Len(f.Name) + utf16Len(f.Value)
			if len(cur) > 0 && (len(cur) >= maxGroupsPerPage || curChars+fieldChars > maxGroupPageChars) {
				chunks = append(chunks, cur)
				cur = nil
				curChars = baseChars
			}

			cur = append(cur, f)
			curChars += fieldChars
		}
		if len(cur) > 0 {
			chunks = append(chunks, cur)
		}

		pages := make([]discord.Embed, 0, len(chunks))
		for i, chunk := range chunks {
			eb := embeds.NewBuilder()
			eb.Title(locale.Title).Description(locale.Description)
			for _, f := range chunk {
				eb.AddField(f.Name, f.Value)
			}

			if len(chunks) > 1 {
				eb.Footer(fmt.Sprintf("Page %d/%d", i+1, len(chunks)), "")
			}

			pages = append(pages, eb.Finalize())
		}

		return replyPages(ctx, b, pages)
	}
}

func formatGroupFieldValue(header string, children []string) string {
	if len(children) == 0 {
		return truncateUTF16(header+"None", maxEmbedFieldValueLen)
	}

	var sb strings.Builder
	sb.WriteString(header)
	used := utf16Len(header)

	for i, ch := range children {
		line := fmt.Sprintf("<#%v> | `%v`", ch, ch)
		prefix := ""
		if i > 0 {
			prefix = "\n"
		}

		remaining := len(children) - i - 1
		reserve := 0
		if remaining > 0 {
			reserve = utf16Len(fmt.Sprintf("\n(+%d more)", remaining))
		}

		needed := utf16Len(prefix) + utf16Len(line)
		if used+needed+reserve > maxEmbedFieldValueLen {
			more := len(children) - i
			suffix := fmt.Sprintf("(+%d more)", more)
			if i > 0 {
				suffix = "\n" + suffix
			}

			if used+utf16Len(suffix) <= maxEmbedFieldValueLen {
				sb.WriteString(suffix)
			}

			return truncateUTF16(sb.String(), maxEmbedFieldValueLen)
		}

		sb.WriteString(prefix)
		sb.WriteString(line)
		used += needed
	}

	val := sb.String()
	if strings.TrimSpace(val) == "" {
		return "None"
	}

	return truncateUTF16(val, maxEmbedFieldValueLen)
}

// newGroup creates a new crosspost group.
func newGroup(b *bot.Bot) gumi.Handler {
	return func(ctx *gumi.Context) error {
		user, err := initUser(b, ctx)
		if err != nil {
			return err
		}

		name := ctx.Options.String("name")
		parent := ctx.Options.ID("parent").String()
		parentCh, err := channelByID(ctx.Client, parent)
		if err != nil {
			return messages.ErrChannelNotFound(err, parent)
		}

		if err := authorizeCrosspostChannel(ctx, b, parentCh); err != nil {
			return err
		}

		if _, ok := user.FindGroupByName(name); ok {
			return messages.ErrGroupAlreadyExists(name)
		}

		// Checks if parent is already used.
		if _, ok := user.FindGroup(parent); ok {
			return messages.ErrNewGroup(name, parent)
		}

		reqCtx, cancel := context.WithTimeout(ctx.Context(), 5*time.Second)
		defer cancel()

		_, err = b.Store.CreateCrosspostGroup(reqCtx, user.ID, &store.Group{
			Name:     name,
			Parent:   parent,
			Children: []string{},
			IsPair:   false,
		})
		if errors.Is(err, store.ErrGroupAlreadyExists) {
			return messages.ErrGroupAlreadyExists(name)
		}

		if err := handleStoreError(err, messages.ErrNewGroup(name, parent)); err != nil {
			return err
		}

		return successMessage(ctx, messages.UserCreateGroupSuccess(name, parent))
	}
}

// newPair creates a new crosspost pair.
func newPair(b *bot.Bot) gumi.Handler {
	return func(ctx *gumi.Context) error {
		user, err := initUser(b, ctx)
		if err != nil {
			return err
		}

		name := ctx.Options.String("name")
		children := []string{ctx.Options.ID("first").String(), ctx.Options.ID("second").String()}

		// Checks if crosspost channel is not parent channel.
		if children[0] == children[1] {
			return messages.ErrIncorrectCmd(ctx.Command)
		}

		if _, ok := user.FindGroupByName(name); ok {
			return messages.ErrGroupAlreadyExists(name)
		}

		nsfw := make([]bool, len(children))
		for i, child := range children {
			ch, err := channelByID(ctx.Client, child)
			if err != nil {
				return messages.ErrChannelNotFound(err, child)
			}

			if ch.Type() != discord.ChannelTypeGuildText {
				return messages.ErrIncorrectCmd(ctx.Command)
			}

			if err := authorizeCrosspostChannel(ctx, b, ch); err != nil {
				return err
			}

			if _, ok := user.FindGroup(child); ok {
				return messages.ErrNewPair(name, children)
			}

			nsfw[i] = isNSFWChannel(ctx, ch)
		}

		if nsfw[0] && !nsfw[1] {
			return messages.ErrCrosspostNSFWToSFW(children[0], children[1])
		}

		if nsfw[1] && !nsfw[0] {
			return messages.ErrCrosspostNSFWToSFW(children[1], children[0])
		}

		slices.Sort(children)

		reqCtx, cancel := context.WithTimeout(ctx.Context(), 5*time.Second)
		defer cancel()

		_, err = b.Store.CreateCrosspostPair(reqCtx, user.ID, &store.Group{
			Name:     name,
			Children: children,
			IsPair:   true,
		})
		if errors.Is(err, store.ErrGroupAlreadyExists) {
			return messages.ErrGroupAlreadyExists(name)
		}

		if err := handleStoreError(err, messages.ErrNewPair(name, children)); err != nil {
			return err
		}

		return successMessage(ctx, messages.UserCreatePairSuccess(name, children))
	}
}

// delGroup deletes a crosspost group.
func delGroup(b *bot.Bot) gumi.Handler {
	return func(ctx *gumi.Context) error {
		user, err := initUser(b, ctx)
		if err != nil {
			return err
		}

		name := ctx.Options.String("name")
		if _, ok := user.FindGroupByName(name); !ok {
			return messages.ErrGroupExistFail(name)
		}

		reqCtx, cancel := context.WithTimeout(ctx.Context(), 5*time.Second)
		defer cancel()

		_, err = b.Store.DeleteCrosspostGroup(reqCtx, user.ID, name)
		if errors.Is(err, store.ErrGroupNotFound) {
			return messages.ErrGroupExistFail(name)
		}

		if err := handleStoreError(err, messages.ErrDeleteGroup(name)); err != nil {
			return err
		}

		return successMessage(ctx, fmt.Sprintf("Removed a group named `%v`", name))
	}
}

// push adds one or more crosspost channels to a group.
func push(b *bot.Bot) gumi.Handler {
	return func(ctx *gumi.Context) error {
		user, err := initUser(b, ctx)
		if err != nil {
			return err
		}

		name := ctx.Options.String("group")
		group, ok := user.FindGroupByName(name)
		if !ok {
			return messages.ErrGroupExistFail(name)
		}

		if group.IsPair {
			return messages.ErrUserPairFail(name)
		}

		parentNSFW := false
		if parentCh, err := channelByID(ctx.Client, group.Parent); err == nil {
			parentNSFW = isNSFWChannel(ctx, parentCh)
		}

		reqCtx, cancel := context.WithTimeout(ctx.Context(), 15*time.Second)
		defer cancel()

		targets := strings.Fields(ctx.Options.String("channels"))
		toAdd := make([]string, 0, len(targets))
		for _, arg := range targets {
			channelID := dgoutils.TrimmerRaw(arg)
			ch, err := channelByID(ctx.Client, channelID)
			if err != nil {
				return messages.ErrChannelNotFound(err, channelID)
			}

			// Only accept guild text channels.
			if ch.Type() != discord.ChannelTypeGuildText {
				continue
			}

			if err := authorizeCrosspostChannel(ctx, b, ch); err != nil {
				return err
			}

			if parentNSFW && !isNSFWChannel(ctx, ch) {
				return messages.ErrCrosspostNSFWToSFW(group.Parent, channelID)
			}

			if group.Parent == channelID {
				continue
			}

			if _, ok := user.FindGroup(channelID); ok {
				continue
			}

			if slices.Contains(group.Children, channelID) || slices.Contains(toAdd, channelID) {
				continue
			}

			toAdd = append(toAdd, channelID)
		}

		inserted := make([]string, 0, len(toAdd))
		for _, channelID := range toAdd {
			_, err = b.Store.AddCrosspostChannel(
				reqCtx,
				user.ID,
				name,
				channelID,
			)

			if err := handleStoreError(err); err != nil {
				return err
			}

			inserted = append(inserted, channelID)
		}

		if len(inserted) == 0 {
			return messages.ErrUserPushFail(name)
		}

		return successMessage(ctx, messages.UserPushSuccess(name, inserted))
	}
}

// remove deletes one or more crosspost channels from a group.
func remove(b *bot.Bot) gumi.Handler {
	return func(ctx *gumi.Context) error {
		user, err := initUser(b, ctx)
		if err != nil {
			return err
		}

		name := ctx.Options.String("group")
		group, ok := user.FindGroupByName(name)
		if !ok {
			return messages.ErrGroupExistFail(name)
		}

		if group.IsPair {
			return messages.ErrUserPairFail(name)
		}

		reqCtx, cancel := context.WithTimeout(ctx.Context(), 15*time.Second)
		defer cancel()

		targets := strings.Fields(ctx.Options.String("channels"))
		removed := make([]string, 0, len(targets))
		for _, arg := range targets {
			channelID := dgoutils.TrimmerRaw(arg)

			if !slices.Contains(group.Children, channelID) {
				continue
			}

			_, err = b.Store.DeleteCrosspostChannel(
				reqCtx,
				user.ID,
				name,
				channelID,
			)

			if err := handleStoreError(err); err != nil {
				return err
			}

			removed = append(removed, channelID)
		}

		if len(removed) == 0 {
			return messages.ErrUserRemoveFail(name)
		}

		return successMessage(ctx, messages.UserRemoveSuccess(name, removed))
	}
}

// editParent changes the parent channel of a group
func editParent(b *bot.Bot) gumi.Handler {
	return func(ctx *gumi.Context) error {
		user, err := initUser(b, ctx)
		if err != nil {
			return err
		}

		name := ctx.Options.String("group")
		group, ok := user.FindGroupByName(name)
		if !ok {
			return messages.ErrGroupExistFail(name)
		}

		dest := ctx.Options.ID("parent").String()
		destCh, err := channelByID(ctx.Client, dest)
		if err != nil {
			return messages.ErrChannelNotFound(err, dest)
		}

		if err := authorizeCrosspostChannel(ctx, b, destCh); err != nil {
			return err
		}

		if group.IsPair {
			return messages.ErrUserPairFail(name)
		}

		if _, ok := user.FindGroup(dest); ok {
			return messages.ErrGroupAlreadyExists(dest)
		}

		if slices.Contains(group.Children, dest) {
			return messages.ErrUserEditParentFail(group.Parent, dest)
		}

		if isNSFWChannel(ctx, destCh) {
			for _, childID := range group.Children {
				childCh, err := channelByID(ctx.Client, childID)
				if err != nil || !isNSFWChannel(ctx, childCh) {
					return messages.ErrCrosspostNSFWToSFW(dest, childID)
				}
			}
		}

		reqCtx, cancel := context.WithTimeout(ctx.Context(), 15*time.Second)
		defer cancel()

		_, err = b.Store.EditCrosspostParent(reqCtx, user.ID, name, dest)
		if errors.Is(err, store.ErrGroupNotFound) {
			return messages.ErrGroupExistFail(name)
		}

		if err := handleStoreError(err, messages.ErrUserEditParentFail(group.Parent, dest)); err != nil {
			return err
		}

		return successMessage(ctx, messages.UserEditParentSuccess(group.Parent, dest))
	}
}

// rename changes the name of a group
func rename(b *bot.Bot) gumi.Handler {
	return func(ctx *gumi.Context) error {
		user, err := initUser(b, ctx)
		if err != nil {
			return err
		}

		var (
			src  = ctx.Options.String("from")
			dest = ctx.Options.String("to")
		)

		if _, ok := user.FindGroupByName(src); !ok {
			return messages.ErrGroupExistFail(src)
		}

		if _, ok := user.FindGroupByName(dest); ok {
			return messages.ErrGroupAlreadyExists(dest)
		}

		reqCtx, cancel := context.WithTimeout(ctx.Context(), 5*time.Second)
		defer cancel()

		_, err = b.Store.RenameCrosspostGroup(reqCtx, user.ID, src, dest)
		if err != nil {
			switch {
			case errors.Is(err, store.ErrGroupAlreadyExists):
				return messages.ErrGroupAlreadyExists(dest)
			case errors.Is(err, store.ErrGroupNotFound):
				return messages.ErrGroupExistFail(src)
			default:
				return err
			}
		}

		return successMessage(ctx, messages.UserRenameSuccess(src, dest))
	}
}

// copyGroup copies a crosspost group with a new name and parent channel.
func copyGroup(b *bot.Bot) gumi.Handler {
	return func(ctx *gumi.Context) error {
		user, err := initUser(b, ctx)
		if err != nil {
			return err
		}

		var (
			src  = ctx.Options.String("from")
			dest = ctx.Options.String("to")
		)

		group, ok := user.FindGroupByName(src)
		if !ok {
			return messages.ErrGroupExistFail(src)
		}

		if _, ok := user.FindGroupByName(dest); ok {
			return messages.ErrGroupAlreadyExists(dest)
		}

		if group.IsPair {
			return messages.ErrUserPairFail(src)
		}

		parent := ctx.Options.ID("parent").String()
		parentCh, err := channelByID(ctx.Client, parent)
		if err != nil {
			return messages.ErrChannelNotFound(err, parent)
		}

		if err := authorizeCrosspostChannel(ctx, b, parentCh); err != nil {
			return err
		}

		if _, ok := user.FindGroup(parent); ok {
			return messages.ErrUserChannelAlreadyParent(parent)
		}

		children := arrays.Filter(group.Children, func(s string) bool {
			return s != parent
		})

		parentNSFW := isNSFWChannel(ctx, parentCh)
		for _, childID := range children {
			childCh, err := channelByID(ctx.Client, childID)
			if err != nil {
				return messages.ErrChannelNotFound(err, childID)
			}

			if err := authorizeCrosspostChannel(ctx, b, childCh); err != nil {
				return err
			}

			if parentNSFW && !isNSFWChannel(ctx, childCh) {
				return messages.ErrCrosspostNSFWToSFW(parent, childID)
			}
		}

		newGroup := &store.Group{
			Name:     dest,
			Parent:   parent,
			Children: children,
		}

		reqCtx, cancel := context.WithTimeout(ctx.Context(), 5*time.Second)
		defer cancel()

		_, err = b.Store.CreateCrosspostGroup(reqCtx, user.ID, newGroup)
		if err != nil {
			switch {
			case errors.Is(err, store.ErrGroupAlreadyExists):
				return messages.ErrGroupAlreadyExists(dest)
			default:
				return err
			}
		}

		return successMessage(
			ctx,
			messages.UserCopyGroupSuccess(src, dest, newGroup.Children),
		)
	}
}

func bookmarks(b *bot.Bot) gumi.Handler {
	return func(ctx *gumi.Context) error {
		ch, hasCh := channelWithoutREST(ctx)
		var allowNSFW, resolved bool
		if hasCh {
			if ch.Type() == discord.ChannelTypeDM {
				allowNSFW, resolved = true, true
			} else {
				allowNSFW, resolved = isNSFWChannelCached(ctx, ch)
			}
		}

		if !resolved {
			if ctx.IsInteraction() {
				if err := ctx.Defer(); err != nil {
					return err
				}
			}

			if !hasCh {
				var err error
				ch, err = ctx.Channel()
				if err != nil {
					return err
				}
			}

			allowNSFW = ch.Type() == discord.ChannelTypeDM || isNSFWChannel(ctx, ch)
		}

		mode, err := parseBookmarkFilter(ctx.Options.String("mode"), allowNSFW)
		if err != nil {
			return err
		}

		order := store.Descending
		if ctx.Options.String("order") == "asc" {
			order = store.Ascending
		}

		sortBy := store.ByTime
		if ctx.Options.String("sort") == "popularity" {
			sortBy = store.ByPopularity
		}

		during := parseDuring(ctx.Options.String("during"))

		if ctx.IsInteraction() {
			if err := ctx.Defer(); err != nil {
				return err
			}
		}

		reqCtx, cancel := context.WithTimeout(ctx.Context(), 10*time.Second)
		defer cancel()

		bookmarks, err := b.Store.ListBookmarks(reqCtx, ctx.AuthorID().String(), mode, order, store.BookmarkListOptions{
			Sort: sortBy,
			Time: during,
		})
		if err != nil {
			return err
		}

		if len(bookmarks) == 0 {
			return messages.ErrUserNoBookmarks(ctx.AuthorID().String())
		}

		bookmarks, firstArtwork, err := firstBookmarkArtwork(reqCtx, b.Store, bookmarks)
		if err != nil {
			return err
		}

		if firstArtwork == nil {
			return messages.ErrUserNoBookmarks(ctx.AuthorID().String())
		}

		pages := make([]*discord.Embed, len(bookmarks))
		firstPage := bookmarkToEmbed(firstArtwork, bookmarks[0], 0, len(bookmarks))
		pages[0] = &firstPage

		w := widget.New(ctx.AuthorID(), pages).
			WithLoader(func(loadCtx context.Context, page int) (*discord.Embed, error) {
				return loadBookmarkPage(loadCtx, b, bookmarks, page)
			}).
			WithErrorHandler(func(err error) {
				if b.Log != nil {
					b.Log.With("error", err, "user_id", ctx.AuthorID()).Warn("failed to load bookmark page")
				}
			})

		return serveWidget(ctx, b, w)
	}
}

func parseBookmarkFilter(raw string, allowNSFW bool) (store.BookmarkFilter, error) {
	switch raw {
	case "all":
		if !allowNSFW {
			return store.BookmarkFilterSafe, messages.ErrNSFWOnly()
		}

		return store.BookmarkFilterAll, nil
	case "sfw":
		return store.BookmarkFilterSafe, nil
	case "nsfw":
		if !allowNSFW {
			return store.BookmarkFilterSafe, messages.ErrNSFWOnly()
		}

		return store.BookmarkFilterUnsafe, nil
	default:
		if allowNSFW {
			return store.BookmarkFilterAll, nil
		}

		return store.BookmarkFilterSafe, nil
	}
}

func firstBookmarkArtwork(ctx context.Context, st store.Store, bookmarks []*store.Bookmark) ([]*store.Bookmark, *store.Artwork, error) {
	for len(bookmarks) > 0 {
		art, err := st.Artwork(ctx, bookmarks[0].ArtworkID, "")
		if errors.Is(err, store.ErrArtworkNotFound) || (err == nil && art == nil) {
			bookmarks = bookmarks[1:]
			continue
		}
		if err != nil {
			return nil, nil, err
		}

		return bookmarks, art, nil
	}

	return nil, nil, nil
}

func loadBookmarkPage(ctx context.Context, b *bot.Bot, bookmarks []*store.Bookmark, i int) (*discord.Embed, error) {
	artwork, err := b.Store.Artwork(ctx, bookmarks[i].ArtworkID, "")
	if errors.Is(err, store.ErrArtworkNotFound) {
		eb := embeds.NewBuilder()
		eb.FailureTemplate("Artwork not found.").
			AddField("ID", strconv.Itoa(bookmarks[i].ArtworkID))

		page := eb.Finalize()

		_, err := b.Store.DeleteBookmark(ctx, bookmarks[i])
		if err != nil {
			return nil, fmt.Errorf("failed to delete unknown bookmark: %w", err)
		}

		return &page, nil
	}
	if err != nil {
		return nil, err
	}

	if artwork == nil {
		return nil, messages.ErrArtworkNotFound(strconv.Itoa(bookmarks[i].ArtworkID))
	}

	page := bookmarkToEmbed(artwork, bookmarks[i], i, len(bookmarks))

	return &page, nil
}

func bookmarkToEmbed(artwork *store.Artwork, bookmark *store.Bookmark, ind, length int) discord.Embed {
	page := artworkToEmbed(artwork, firstArtworkImage(artwork), ind, length)
	page.Fields = append(page.Fields, discord.EmbedField{
		Name:   "NSFW",
		Value:  strconv.FormatBool(bookmark.NSFW),
		Inline: new(true),
	})

	return page
}

func showUserProfile(b *bot.Bot) gumi.Handler {
	return func(ctx *gumi.Context) error {
		reqCtx, cancel := context.WithTimeout(ctx.Context(), 20*time.Second)
		defer cancel()

		user, err := b.Store.User(reqCtx, ctx.AuthorID().String())
		if err != nil {
			return err
		}

		bookmarks, err := b.Store.CountBookmarks(reqCtx, ctx.AuthorID().String())
		if err != nil {
			return err
		}

		locale := messages.UserProfileEmbed(ctx.Author().Username)
		eb := embeds.NewBuilder()
		eb.Title(locale.Title)
		eb.Thumbnail(ctx.Author().EffectiveAvatarURL())

		eb.AddField(
			locale.Settings,
			fmt.Sprintf(
				"**%v:** %v | **%v:** %v",
				locale.Crosspost, messages.FormatBool(user.Crosspost),
				locale.DM, messages.FormatBool(user.DM),
			),
		)

		eb.AddField(
			locale.Stats,
			fmt.Sprintf(
				"**%v:** %v | **%v:** %v",
				locale.Groups, len(user.Groups),
				locale.Bookmarks, bookmarks,
			),
		)

		return ctx.Reply(gumi.Embed(eb.Finalize()))
	}
}

func changeUserSettings(b *bot.Bot, ctx *gumi.Context, settingName string, value bool) error {
	reqCtx, cancel := context.WithTimeout(ctx.Context(), 15*time.Second)
	defer cancel()

	user, err := b.Store.User(reqCtx, ctx.AuthorID().String())
	if err != nil {
		return err
	}

	var setting *bool
	switch settingName {
	case "dm":
		setting = &user.DM
	case "crosspost":
		setting = &user.Crosspost
	case "ignore":
		setting = &user.Ignore
	default:
		return messages.ErrUnknownUserSetting(settingName)
	}

	old := *setting
	*setting = value

	_, err = b.Store.UpdateUser(reqCtx, user)
	if err != nil {
		return err
	}

	eb := embeds.NewBuilder()
	eb.InfoTemplate("Successfully changed user setting.")
	eb.AddField("Setting name", settingName, true)
	eb.AddField("Old setting", strconv.FormatBool(old), true)
	eb.AddField("New setting", strconv.FormatBool(value), true)

	return ctx.Reply(gumi.Embed(eb.Finalize()))
}

func unfav(b *bot.Bot) gumi.Handler {
	return func(ctx *gumi.Context) error {
		var (
			id    int
			url   string
			err   error
			query = ctx.Options.String("query")
		)

		// If ID is not an integer assign query to the URL.
		if id, err = strconv.Atoi(query); err != nil {
			url = query
		}

		if url == "" && id <= 0 {
			return messages.ErrArtworkNotFound(query)
		}

		reqCtx, cancel := context.WithTimeout(ctx.Context(), 15*time.Second)
		defer cancel()

		var artwork *store.Artwork
		if url != "" {
			artwork, err = b.FindArtwork(reqCtx, url)
			if err != nil {
				return messages.ErrArtworkNotFound(query)
			}

			if artwork == nil {
				return messages.ErrArtworkNotFound(query)
			}

			id = artwork.ID
		}

		deleted, err := b.Store.DeleteBookmark(reqCtx, &store.Bookmark{UserID: ctx.AuthorID().String(), ArtworkID: id})
		if err != nil {
			return messages.ErrUserUnbookmarkFail(query, err)
		}

		if !deleted {
			return messages.ErrArtworkNotFound(query)
		}

		if artwork == nil {
			artwork, err = b.Store.Artwork(reqCtx, id, "")
			if err != nil || artwork == nil {
				eb := embeds.NewBuilder()
				locale := messages.BookmarkRemovedEmbed()

				eb.Title(locale.Title).
					Description(locale.Description).
					AddField("ID", strconv.Itoa(id), true)

				return ctx.Reply(gumi.Embed(eb.Finalize()))
			}
		}

		eb := embeds.NewBuilder()
		locale := messages.BookmarkRemovedEmbed()

		eb.Title(locale.Title).
			Description(locale.Description).
			AddField("ID", strconv.Itoa(artwork.ID), true).
			AddField("URL", messages.ClickHere(artwork.URL), true)

		if len(artwork.Images) > 0 {
			eb.Thumbnail(artwork.Images[0])
		}

		return ctx.Reply(gumi.Embed(eb.Finalize()))
	}
}

func firstArtworkImage(artwork *store.Artwork) string {
	if artwork == nil || len(artwork.Images) == 0 {
		return ""
	}

	return artwork.Images[0]
}

func artworkToEmbed(artwork *store.Artwork, image string, ind, length int) discord.Embed {
	author := artwork.Author
	if strings.TrimSpace(author) == "" {
		author = "Unknown"
	}

	title := artwork.Title
	if strings.TrimSpace(title) == "" {
		title = author
	}

	if length > 1 {
		title = fmt.Sprintf("[%v/%v] %v", ind+1, length, title)
	}

	title = truncateUTF16(title, maxEmbedTitleLen)

	eb := embeds.NewBuilder()
	eb.Title(title).URL(artwork.URL)
	if image != "" {
		eb.Image(image)
	}

	eb.AddField("ID", strconv.Itoa(artwork.ID), true).
		AddField("Author", truncateUTF16(author, maxEmbedFieldValueLen), true).
		AddField("Bookmarks", strconv.Itoa(artwork.Favorites), true).
		AddField("URL", messages.ClickHere(artwork.URL)).
		Timestamp(artwork.CreatedAt)

	return eb.Finalize()
}

func capEmbedDescription(msg string) string {
	if utf16Len(msg) <= maxEmbedDescLen {
		return msg
	}

	cut := truncateUTF16(msg, maxEmbedDescLen)
	if idx := strings.LastIndex(cut, " • "); idx > 0 {
		return cut[:idx] + " …"
	}

	return cut
}

func authorizeCrosspostChannel(ctx *gumi.Context, b *bot.Bot, ch discord.Channel) error {
	if ch == nil {
		return messages.ErrCrosspostAccessDenied("")
	}

	if !canMemberPost(ctx, b, ch.ID()) {
		return messages.ErrCrosspostAccessDenied(ch.ID().String())
	}

	return nil
}

func canMemberPost(ctx *gumi.Context, b *bot.Bot, channelID snowflake.ID) bool {
	if ctx == nil {
		return false
	}

	if b != nil && b.Sender != nil {
		return b.Sender.CanMemberPost(ctx.Context(), channelID, ctx.AuthorID())
	}

	if ctx.Client == nil {
		return false
	}

	return sender.NewDiscordSender(ctx.Context(), ctx.Client, nil).CanMemberPost(ctx.Context(), channelID, ctx.AuthorID())
}

func initUser(b *bot.Bot, ctx *gumi.Context) (*store.User, error) {
	reqCtx, cancel := context.WithTimeout(ctx.Context(), 5*time.Second)
	defer cancel()

	return b.Store.User(reqCtx, ctx.AuthorID().String())
}

// handleStoreError returns an error if any store error is raised.
// If no error message is provided, handleStoreError will return the provided error or as nil.
func handleStoreError(err error, message ...error) error {
	if err == nil {
		return nil
	}

	switch {
	case errors.Is(err, store.ErrUserNotFound):
		if message != nil {
			return message[0]
		}

		return nil
	default:
		return err
	}
}

func successMessage(ctx *gumi.Context, message string) error {
	eb := embeds.NewBuilder()
	eb.SuccessTemplate(capEmbedDescription(message))

	return ctx.Reply(gumi.Embed(eb.Finalize()))
}
