package commands

import (
	"context"
	"errors"

	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/internal/widget"
	"github.com/VTGare/gumi/v2"
	disgobot "github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// serveWidget sends the first page and serves button clicks in the background
// until the widget stops, times out, or b.Context ends.
func serveWidget(ctx *gumi.Context, b *bot.Bot, w *widget.Widget) error {
	pages := w.Pages
	if len(pages) == 0 || pages[0] == nil {
		if ctx.IsInteraction() {
			return ctx.Reply(gumi.Text("No artworks found."))
		}

		return nil
	}

	serveCtx := b.Context
	if serveCtx == nil {
		serveCtx = context.Background()
	}

	var detach func()
	if len(pages) > 1 && b.WidgetDispatcher != nil {
		detach = w.Attach(serveCtx, b.WidgetDispatcher)
	}

	var err error
	if ctx.IsInteraction() {
		err = ctx.Reply(&gumi.Response{Embeds: widget.Embeds(pages[:1]), Components: w.Controls()})
	} else {
		_, err = b.Sender.SendComplex(ctx.Context(), ctx.ChannelID(), discord.MessageCreate{
			Embeds:     widget.Embeds(pages[:1]),
			Components: w.Controls(),
		})
	}
	if err != nil {
		if detach != nil {
			detach()
		}

		return err
	}

	if len(pages) > 1 && b.WidgetDispatcher != nil {
		go func() {
			_ = w.Serve(serveCtx, b.WidgetDispatcher)
		}()
	}

	return nil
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

func cachedChannel(c *disgobot.Client, id snowflake.ID) (discord.Channel, bool) {
	if c == nil || c.Caches == nil {
		return nil, false
	}

	return c.Caches.Channel(id)
}

func fetchChannel(c *disgobot.Client, id snowflake.ID) (discord.Channel, error) {
	if c == nil {
		return nil, errors.New("missing discord client")
	}

	if ch, ok := cachedChannel(c, id); ok {
		return ch, nil
	}

	if c.Rest == nil {
		return nil, errors.New("missing discord rest client")
	}

	return c.Rest.GetChannel(id)
}

func channelWithoutREST(ctx *gumi.Context) (discord.Channel, bool) {
	if ctx == nil {
		return nil, false
	}

	if ch, ok := cachedChannel(ctx.Client, ctx.ChannelID()); ok {
		return ch, true
	}

	if ctx.Interaction != nil {
		if ch := ctx.Interaction.Channel().MessageChannel; ch != nil {
			return ch, true
		}
	}

	return nil, false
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

func channelNSFW(ch discord.Channel) bool {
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

// isNSFWChannelCached reports whether ch is NSFW without making a REST call.
// The second return value is false only for threads whose parent isn't cached.
func isNSFWChannelCached(ctx *gumi.Context, ch discord.Channel) (bool, bool) {
	if th, isThread := asGuildThread(ch); isThread {
		if th == nil {
			return false, true
		}

		parentID := th.ParentID()
		if parentID == nil || ctx == nil {
			return false, true
		}

		parent, ok := cachedChannel(ctx.Client, *parentID)
		if !ok {
			return false, false
		}

		ch = parent
	}

	return channelNSFW(ch), true
}

// isNSFWChannel reports whether ch is marked NSFW. Threads inherit the
// flag from their parent channel because Discord omits it on threads.
func isNSFWChannel(ctx *gumi.Context, ch discord.Channel) bool {
	if nsfw, ok := isNSFWChannelCached(ctx, ch); ok {
		return nsfw
	}

	th, _ := asGuildThread(ch)
	parent, err := fetchChannel(ctx.Client, *th.ParentID())
	if err != nil {
		return false
	}

	return channelNSFW(parent)
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}

	return n
}

func truncateUTF16(s string, maxUnits int) string {
	if maxUnits <= 0 {
		return ""
	}

	if utf16Len(s) <= maxUnits {
		return s
	}

	if maxUnits == 1 {
		return "…"
	}

	limit := maxUnits - 1
	used := 0
	for i, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}

		if used+w > limit {
			return s[:i] + "…"
		}

		used += w
	}

	return s
}
