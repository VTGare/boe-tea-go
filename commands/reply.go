package commands

import (
	"errors"

	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/internal/widget"
	"github.com/VTGare/gumi/v2"
	disgobot "github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// serveWidget sends the first page and serves button clicks until the
// widget stops, times out, or ctx ends.
func serveWidget(ctx *gumi.Context, b *bot.Bot, w *widget.Widget) error {
	pages := w.Pages
	if len(pages) == 0 {
		if ctx.IsInteraction() {
			return ctx.Reply(gumi.Text("No artworks found."))
		}

		return nil
	}

	if ctx.IsInteraction() {
		if err := ctx.Reply(&gumi.Response{Embeds: widget.Embeds(pages[:1]), Components: w.Controls()}); err != nil {
			return err
		}
	} else {
		if _, err := b.Sender.SendComplex(ctx.Context(), ctx.ChannelID(), discord.MessageCreate{
			Embeds:     widget.Embeds(pages[:1]),
			Components: w.Controls(),
		}); err != nil {
			return err
		}
	}

	return w.Serve(ctx.Context(), b.WidgetDispatcher)
}

// replyPages sends the pages as one message with page buttons.
func replyPages(ctx *gumi.Context, b *bot.Bot, pages []discord.Embed) error {
	pointers := make([]*discord.Embed, len(pages))
	for i := range pages {
		pointers[i] = &pages[i]
	}

	return serveWidget(ctx, b, widget.New(ctx.AuthorID(), pointers))
}

// runMessage returns the message that triggered the command, or a
// stand-in for slash commands, which have none.
func runMessage(ctx *gumi.Context) *discord.Message {
	if ctx.Message != nil {
		return ctx.Message
	}

	msg := &discord.Message{
		ID:        ctx.Interaction.ID(),
		ChannelID: ctx.ChannelID(),
		Member:    ctx.Member(),
	}

	if author := ctx.Author(); author != nil {
		msg.Author = *author
	}

	if guildID := ctx.GuildID(); guildID != 0 {
		msg.GuildID = &guildID
	}

	return msg
}

func fetchChannel(c *disgobot.Client, id snowflake.ID) (discord.Channel, error) {
	if c == nil {
		return nil, errors.New("missing discord client")
	}

	if c.Caches != nil {
		if ch, ok := c.Caches.Channel(id); ok {
			return ch, nil
		}
	}

	if c.Rest == nil {
		return nil, errors.New("missing discord rest client")
	}

	return c.Rest.GetChannel(id)
}

func asGuildThread(ch discord.Channel) (*discord.GuildThread, bool) {
	switch t := ch.(type) {
	case discord.GuildThread:
		return &t, true
	case *discord.GuildThread:
		return t, true
	}

	return nil, false
}

// isNSFWChannel reports whether ch is marked NSFW. Threads inherit the
// flag from their parent channel because Discord omits it on threads.
func isNSFWChannel(ctx *gumi.Context, ch discord.Channel) bool {
	if th, isThread := asGuildThread(ch); isThread {
		if th == nil {
			return false
		}

		parentID := th.ParentID()
		if parentID == nil || ctx == nil {
			return false
		}

		parent, err := fetchChannel(ctx.Client, *parentID)
		if err != nil {
			return false
		}

		ch = parent
	}

	switch c := ch.(type) {
	case discord.GuildMessageChannel:
		return c.NSFW()
	case discord.GuildForumChannel:
		return c.NSFW
	case *discord.GuildForumChannel:
		return c != nil && c.NSFW
	case discord.GuildMediaChannel:
		return c.NSFW
	case *discord.GuildMediaChannel:
		return c != nil && c.NSFW
	default:
		return false
	}
}
