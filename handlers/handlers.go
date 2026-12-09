package handlers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/artworks/twitter"
	"github.com/VTGare/boe-tea-go/bot"
	"github.com/VTGare/boe-tea-go/internal/cache"
	"github.com/VTGare/boe-tea-go/internal/dgoutils"
	"github.com/VTGare/boe-tea-go/internal/embeds"
	"github.com/VTGare/boe-tea-go/messages"
	"github.com/VTGare/boe-tea-go/post"
	"github.com/VTGare/boe-tea-go/store"
	"github.com/VTGare/gumi/v2"

	disgobot "github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/events"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"go.uber.org/zap"
	"mvdan.cc/xurls/v2"
)

func RegisterHandlers(b *bot.Bot) {
	b.AddHandler(disgobot.NewListenerFunc(OnReady(b)))
	b.AddHandler(disgobot.NewListenerFunc(func(e *events.GuildReady) { onGuild(b, e.Guild.Guild) }))
	b.AddHandler(disgobot.NewListenerFunc(func(e *events.GuildAvailable) { onGuild(b, e.Guild.Guild) }))
	b.AddHandler(disgobot.NewListenerFunc(func(e *events.GuildJoin) { onGuild(b, e.Guild.Guild) }))
	b.AddHandler(disgobot.NewListenerFunc(OnGuildLeave(b)))
	b.AddHandler(disgobot.NewListenerFunc(OnGuildUnavailable(b)))
	b.AddHandler(disgobot.NewListenerFunc(OnGuildBan(b)))
	b.AddHandler(disgobot.NewListenerFunc(OnChannelDelete(b)))
	b.AddHandler(disgobot.NewListenerFunc(OnThreadDelete(b)))
	b.AddHandler(disgobot.NewListenerFunc(OnReactionAdd(b)))
	b.AddHandler(disgobot.NewListenerFunc(OnReactionRemove(b)))
	b.AddHandler(disgobot.NewListenerFunc(OnMessageRemove(b)))
}

// PrefixResolver returns the guild's command prefixes. Bot mentions are
// handled by the router itself.
func PrefixResolver(b *bot.Bot) gumi.PrefixResolver {
	return func(_ *disgobot.Client, guildID, _ snowflake.ID) []string {
		ctx, cancel := context.WithTimeout(b.Context, 5*time.Second)
		defer cancel()

		g, _ := b.Store.Guild(ctx, dgoutils.IDString(guildID))

		return guildPrefixes(g)
	}
}

func guildPrefixes(g *store.Guild) []string {
	if g == nil || g.Prefix == "bt!" {
		return []string{"bt!", "bt ", "bt.", "bt?"}
	}

	return []string{g.Prefix}
}

// hasPrefix reports whether content starts with one of the guild's prefixes.
// Users put a prefix before a link to stop the bot from posting it.
func hasPrefix(g *store.Guild, content string) bool {
	for _, p := range guildPrefixes(g) {
		if len(content) >= len(p) && strings.EqualFold(content[:len(p)], p) {
			return true
		}
	}

	return false
}

// ObserveStats counts every executed command for bt!stats.
func ObserveStats(b *bot.Bot) gumi.Middleware {
	return func(next gumi.Handler) gumi.Handler {
		return func(ctx *gumi.Context) error {
			err := next(ctx)

			if b.Stats != nil && ctx.Command != nil {
				b.Stats.IncrementCommand(ctx.Command.QualifiedName())
			}

			return err
		}
	}
}

// OnMessage runs artwork auto-posting for every message that isn't a command.
func OnMessage(b *bot.Bot) gumi.FallbackHandler {
	return func(e *events.MessageCreate) {
		m := e.Message

		urls := matchURLs(b, xurls.Strict().FindAllString(m.Content, -1))
		if len(urls) == 0 {
			return
		}

		ctx, cancel := botContext(b, 30*time.Second)
		defer cancel()

		var guildID snowflake.ID
		if m.GuildID != nil {
			guildID = *m.GuildID
		}

		guild, created, err := store.GetOrCreateGuild(ctx, b.Store, dgoutils.IDString(guildID))
		if err != nil {
			b.Log.With("error", err).Error("fallback message handling failed")

			return
		}

		if created {
			b.Log.With("guild_id", guildID).Info("guild missing from store, creating it")
		}

		if guild == nil {
			return
		}

		if !guild.PostsIn(m.ChannelID.String()) || hasPrefix(guild, m.Content) {
			return
		}

		p := post.NewPoster(post.DepsFromBot(b))
		run := post.RunFromMessage(&m, urls, false)

		sent, err := p.Send(ctx, run)
		post.CacheResult(b.EmbedCache, run.AuthorID, run.ChannelID, run.MessageID, sent)

		if err != nil {
			var artworkErr *artworks.Error
			if errors.As(err, &artworkErr) {
				reactionErr := b.Sender.AddReaction(ctx, m.ChannelID, m.ID, "😵‍💫")
				if reactionErr != nil && !dgoutils.IsForbidden(reactionErr) {
					b.Log.With("error", reactionErr).Error("failed to add artwork error reaction")
				}
			}

			b.Log.With("error", err).Warn("fallback message handling failed")
		}
	}
}

// OnReady logs that a shard is up.
func OnReady(b *bot.Bot) func(*events.Ready) {
	return func(e *events.Ready) {
		b.Log.With(
			"shard_id", e.ShardID(),
			"user", e.User.Username,
			"session_id", e.SessionID,
			"guilds", len(e.Guilds),
		).Info("shard is connected")
	}
}

// onGuild makes sure every guild the bot sees has settings. Guilds arrive
// on startup, after outages and when the bot joins.
func onGuild(b *bot.Bot, g discord.Guild) {
	ctx, cancel := context.WithTimeout(b.Context, 5*time.Second)
	defer cancel()

	_, created, err := store.GetOrCreateGuild(ctx, b.Store, g.ID.String())
	if err != nil {
		b.Log.With(
			"error", err,
			"guild_id", g.ID,
		).Error("failed to ensure a new guild")

		return
	}

	if created {
		b.Log.With("guild", g.Name, "guild_id", g.ID).Info("invited to a new server")
	}
}

func OnGuildLeave(b *bot.Bot) func(*events.GuildLeave) {
	return func(e *events.GuildLeave) {
		b.Log.With("guild_id", e.GuildID).Info("bot kicked/banned from guild")

		if b.Reposts != nil {
			ctx, cancel := botContext(b, 5*time.Second)
			defer cancel()

			if err := b.Reposts.DeleteByGuild(ctx, e.GuildID.String()); err != nil {
				b.Log.With("guild_id", e.GuildID, "error", err).Warn("failed to remove guild reposts")
			}
		}
	}
}

func OnGuildUnavailable(b *bot.Bot) func(*events.GuildUnavailable) {
	return func(e *events.GuildUnavailable) {
		b.Log.With("guild_id", e.GuildID).Info("guild outage")
	}
}

func bannedUserKey(guildID, userID snowflake.ID) string {
	return guildID.String() + ":" + userID.String()
}

func isBannedInGuild(b *bot.Bot, guildID *snowflake.ID, userID snowflake.ID) bool {
	if guildID == nil || b.BannedUsers == nil {
		return false
	}

	_, ok := b.BannedUsers.Get(bannedUserKey(*guildID, userID))

	return ok
}

// OnGuildBan caches recently banned guild members so reaction removals
// triggered by Discord on ban don't wipe their bookmarks.
func OnGuildBan(b *bot.Bot) func(*events.GuildBan) {
	return func(e *events.GuildBan) {
		if b.BannedUsers == nil {
			return
		}

		b.BannedUsers.Set(bannedUserKey(e.GuildID, e.User.ID), struct{}{})
	}
}

func OnChannelDelete(b *bot.Bot) func(*events.GuildChannelDelete) {
	return func(e *events.GuildChannelDelete) {
		cleanupDeletedChannel(b, e.GuildID, e.ChannelID)
	}
}

func OnThreadDelete(b *bot.Bot) func(*events.ThreadDelete) {
	return func(e *events.ThreadDelete) {
		cleanupDeletedChannel(b, e.GuildID, e.ThreadID)
	}
}

func cleanupDeletedChannel(b *bot.Bot, guildID, channelID snowflake.ID) {
	id := channelID.String()
	log := b.Log.With("channel_id", id, "guild_id", guildID)

	ctx, cancel := botContext(b, 5*time.Second)
	defer cancel()

	if b.Reposts != nil {
		if err := b.Reposts.DeleteByChannel(ctx, id); err != nil {
			log.With("error", err).Warn("failed to remove channel reposts")
		}
	}

	if b.Store == nil {
		return
	}

	guild, err := b.Store.Guild(ctx, guildID.String())
	if err != nil {
		log.With("error", err).Warn("failed to find guild")
		return
	}

	if guild == nil || len(guild.ArtChannels) == 0 {
		return
	}

	if slices.Contains(guild.ArtChannels, id) {
		_, err = b.Store.DeleteArtChannels(
			ctx,
			guild.ID,
			[]string{id},
		)
		if err != nil {
			log.With("error", err).Warn("failed to delete art channel")
		}
	}
}

const deleteCallTimeout = 10 * time.Second

func OnMessageRemove(b *bot.Bot) func(*events.MessageDelete) {
	return func(e *events.MessageDelete) {
		log := b.Log.With("channel_id", e.ChannelID, "parent_id", e.MessageID)

		deleteReposts(b, e.ChannelID.String(), []string{e.MessageID.String()}, log)

		if b.EmbedCache == nil {
			return
		}

		msg, ok := b.EmbedCache.Take(
			e.ChannelID.String(), e.MessageID.String(),
		)
		if !ok {
			return
		}

		if !msg.IsParent {
			return
		}

		log.With("user_id", msg.AuthorID).Info("removing children messages")

		for _, child := range msg.Children {
			log.With("user_id", msg.AuthorID, "message_id", child.MessageID).Info("removing a child message")

			err := deleteMessage(b, dgoutils.ParseID(child.ChannelID), dgoutils.ParseID(child.MessageID))
			if err != nil && !dgoutils.IsNotFound(err) {
				log.With("error", err, "message_id", child.MessageID).Warn("failed to delete child message")
				continue
			}

			b.EmbedCache.Remove(child.ChannelID, child.MessageID)
			deleteReposts(b, child.ChannelID, []string{child.MessageID}, log)
		}
	}
}

func botContext(b *bot.Bot, timeout time.Duration) (context.Context, context.CancelFunc) {
	parent := b.Context
	if parent == nil {
		parent = context.Background()
	}

	return context.WithTimeout(parent, timeout)
}

func deleteMessage(b *bot.Bot, channelID, messageID snowflake.ID) error {
	ctx, cancel := botContext(b, deleteCallTimeout)
	defer cancel()

	return b.Sender.DeleteMessage(ctx, channelID, messageID)
}

func matchURLs(b *bot.Bot, rawURLs []string) []string {
	urls := make([]string, 0, len(rawURLs))
	for _, u := range rawURLs {
		if _, p := b.Match(u); p != nil {
			urls = append(urls, u)
		}
	}

	return urls
}

func OnReactionAdd(b *bot.Bot) func(*events.MessageReactionAdd) {
	return func(r *events.MessageReactionAdd) {
		if r.UserID == r.Client().ID() {
			return
		}

		log := b.Log.With(
			"guild_id", r.GuildID,
			"channel_id", r.ChannelID,
			"message_id", r.MessageID,
			"user_id", r.UserID,
		)

		name := emojiName(r.Emoji)
		switch {
		case name == "❌":
			if err := deleteEmbed(b, r, log); err != nil {
				log.With("error", err).Error("failed to delete an embed on reaction")
			}
		case name == "💖" || name == "🤤":
			ctx, cancel := botContext(b, 30*time.Second)
			defer cancel()

			if err := addBookmark(ctx, b, r, log); err != nil {
				log.With("error", err).Error("failed to add a bookmark")
			}
		case name == "📫" || name == "📩":
			ctx, cancel := botContext(b, 30*time.Second)
			defer cancel()

			if err := crosspost(ctx, b, r); err != nil {
				log.With("error", err).Error("failed to crosspost artwork on reaction")
			}
		}
	}
}

func deleteEmbed(b *bot.Bot, r *events.MessageReactionAdd, log *zap.SugaredLogger) error {
	if b.EmbedCache == nil {
		return nil
	}

	msg, ok := b.EmbedCache.TakeForAuthor(r.ChannelID.String(), r.MessageID.String(), r.UserID.String())
	if !ok {
		return nil
	}

	log.Infof("deleting a message from reaction event")

	if !msg.IsParent {
		return deleteSingleEmbed(b, r.ChannelID, r.MessageID, msg.AuthorID, log)
	}

	parentErr := deleteMessage(b, r.ChannelID, r.MessageID)
	parentDeleted := parentErr == nil || dgoutils.IsNotFound(parentErr)
	parentForbidden := dgoutils.IsForbidden(parentErr)

	if parentDeleted {
		deleteReposts(b, r.ChannelID.String(), []string{r.MessageID.String()}, log)
	}

	remaining := deleteChildren(b, r, msg.Children, log)

	// Re-cache the parent only while it still exists and work remains.
	if !parentDeleted && !(parentForbidden && len(remaining) == 0) {
		b.EmbedCache.Set(msg.AuthorID, r.ChannelID.String(), r.MessageID.String(), true, remaining...)
	}

	if !parentDeleted && !parentForbidden {
		return parentErr
	}

	return nil
}

func deleteSingleEmbed(b *bot.Bot, channelID, messageID snowflake.ID, authorID string, log *zap.SugaredLogger) error {
	err := deleteMessage(b, channelID, messageID)
	if err != nil && !dgoutils.IsNotFound(err) {
		b.EmbedCache.Set(authorID, channelID.String(), messageID.String(), false)
		return err
	}

	deleteReposts(b, channelID.String(), []string{messageID.String()}, log)

	return nil
}

func deleteChildren(
	b *bot.Bot,
	r *events.MessageReactionAdd,
	children []*cache.MessageInfo,
	log *zap.SugaredLogger,
) []*cache.MessageInfo {
	log.Infof("removing children messages")

	deletedByChannel := make(map[string][]string)
	var remaining []*cache.MessageInfo

	for _, child := range children {
		log.With(
			"parent_id", r.MessageID,
			"channel_id", child.ChannelID,
			"message_id", child.MessageID,
			"user_id", r.UserID,
		).Infof("removing a child message")

		err := deleteMessage(b, dgoutils.ParseID(child.ChannelID), dgoutils.ParseID(child.MessageID))
		if err != nil && !dgoutils.IsNotFound(err) {
			log.With("error", err, "message_id", child.MessageID).Warn("failed to delete child message")
			remaining = append(remaining, child)
			continue
		}

		b.EmbedCache.Remove(child.ChannelID, child.MessageID)
		deletedByChannel[child.ChannelID] = append(deletedByChannel[child.ChannelID], child.MessageID)
	}

	for channelID, ids := range deletedByChannel {
		deleteReposts(b, channelID, ids, log)
	}

	return remaining
}

func deleteReposts(b *bot.Bot, channelID string, messageIDs []string, log *zap.SugaredLogger) {
	if b.Reposts == nil || len(messageIDs) == 0 {
		return
	}

	ctx, cancel := botContext(b, deleteCallTimeout)
	defer cancel()

	if err := b.Reposts.DeleteByMessages(ctx, channelID, messageIDs...); err != nil {
		log.With("error", err, "channel_id", channelID).Warn("failed to remove repost")
	}
}

func crosspost(ctx context.Context, b *bot.Bot, r *events.MessageReactionAdd) error {
	restClient := r.Client().Rest

	msg, err := restClient.GetMessage(r.ChannelID, r.MessageID, rest.WithCtx(ctx))
	if err != nil {
		return err
	}

	urls := matchURLs(b, extractMessageURLs(msg))
	if len(urls) == 0 {
		return nil
	}

	var reactor discord.User
	if r.Member != nil {
		reactor = r.Member.User
	} else {
		dgUser, err := restClient.GetUser(r.UserID, rest.WithCtx(ctx))
		if err != nil {
			return err
		}

		reactor = *dgUser
	}

	if reactor.Bot {
		return nil
	}

	// REST messages don't say which guild they're in.
	msg.GuildID = r.GuildID
	msg.Author = reactor
	run := post.RunFromMessage(msg, urls, false)

	p := post.NewPoster(post.DepsFromBot(b))

	if user, _ := b.Store.User(ctx, r.UserID.String()); user != nil {
		if group, ok := user.FindGroup(r.ChannelID.String()); ok {
			sent, err := p.Crosspost(ctx, run, r.UserID, group)
			post.CacheCrossposts(b.EmbedCache, r.UserID, sent)

			if err != nil {
				return err
			}
		}
	}

	return nil
}

func addBookmark(ctx context.Context, b *bot.Bot, r *events.MessageReactionAdd, log *zap.SugaredLogger) error {
	restClient := r.Client().Rest

	msg, err := restClient.GetMessage(r.ChannelID, r.MessageID, rest.WithCtx(ctx))
	if err != nil {
		return fmt.Errorf("failed to get a discord message: %w", err)
	}

	if r.Member != nil {
		if r.Member.User.Bot {
			return nil
		}
	} else {
		dgUser, err := restClient.GetUser(r.UserID, rest.WithCtx(ctx))
		if err != nil {
			return fmt.Errorf("failed to get a discord user: %w", err)
		}

		if dgUser.Bot {
			return nil
		}
	}

	urls := extractMessageURLs(msg)
	if len(urls) == 0 {
		return nil
	}

	artworkDB, err := resolveBookmarkArtwork(ctx, b, urls)
	if err != nil {
		return err
	}

	if artworkDB == nil {
		return nil
	}

	var (
		nsfw = emojiName(r.Emoji) == "🤤"
		fav  = &store.Bookmark{
			UserID:    r.UserID.String(),
			ArtworkID: artworkDB.ID,
			NSFW:      nsfw,
			CreatedAt: time.Now(),
		}
		bLog = log.With(
			"user_id", r.UserID,
			"artwork_id", artworkDB.ID,
			"nsfw", nsfw,
		)
	)

	bLog.Info("inserting a bookmark")
	added, err := b.Store.AddBookmark(ctx, fav)
	if err != nil {
		return fmt.Errorf("failed to insert a bookmark: %w", err)
	}

	if !added {
		return nil
	}

	user, err := b.Store.User(ctx, r.UserID.String())
	if err != nil {
		return fmt.Errorf("failed to find or create a user: %w", err)
	}

	if user == nil {
		return fmt.Errorf("failed to find or create a user: not found")
	}

	if !user.DM {
		return nil
	}

	eb := embeds.NewBuilder()
	if len(artworkDB.Images) > 0 {
		eb.Thumbnail(artworkDB.Images[0])
	}

	eb.Title("💖 Successfully bookmarked an artwork").
		Description("If you dislike direct messages, disable them by running `/profile dm off`").
		AddField("ID", strconv.Itoa(artworkDB.ID), true).
		AddField("URL", messages.ClickHere(artworkDB.URL), true).
		AddField("NSFW", strconv.FormatBool(nsfw), true)

	if err := dgoutils.SendDM(r.Client(), r.UserID, eb.Finalize()); err != nil {
		bLog.With("error", err).Debug("failed to send a bookmark DM")
	}

	return nil
}

func resolveBookmarkArtwork(ctx context.Context, b *bot.Bot, urls []string) (*store.Artwork, error) {
	for _, url := range urls {
		artworkDB, err := b.FindArtwork(ctx, url)
		if err == nil && artworkDB != nil {
			return artworkDB, nil
		}

		if err != nil && !errors.Is(err, store.ErrArtworkNotFound) {
			return nil, fmt.Errorf("failed to find an artwork: %w", err)
		}

		id, provider := b.Match(url)
		if provider == nil {
			continue
		}

		art, err := fetchBookmarkArtwork(ctx, b, provider, id)
		if err != nil {
			return nil, err
		}

		if art == nil || art.Len() == 0 {
			continue
		}

		if art.URL() != url {
			artworkDB, err = b.FindArtwork(ctx, art.URL())
			if err == nil && artworkDB != nil {
				return artworkDB, nil
			}

			if err != nil && !errors.Is(err, store.ErrArtworkNotFound) {
				return nil, fmt.Errorf("failed to find an artwork: %w", err)
			}
		}

		toStore := art.StoreArtwork()
		key := b.SourceKey(art.URL())
		if key == "" {
			key = provider.Info().Key + ":" + id
		}

		toStore.SourceKey = key

		artworkDB, err = b.Store.CreateArtwork(ctx, toStore)
		if err != nil {
			return nil, fmt.Errorf("failed to find or create an artwork: %w", err)
		}

		return artworkDB, nil
	}

	return nil, nil
}

func fetchBookmarkArtwork(ctx context.Context, b *bot.Bot, provider artworks.Provider, id string) (artworks.Artwork, error) {
	cacheKey := provider.Info().Key + ":" + id
	if b.ArtworkCache != nil {
		if cached, ok := b.ArtworkCache.Get(cacheKey); ok && cached != nil {
			return cached, nil
		}
	}

	art, err := provider.Find(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("failed to find an artwork: %w", err)
	}

	if b.ArtworkCache != nil && art != nil {
		b.ArtworkCache.Set(cacheKey, art)
	}

	return art, nil
}

func extractMessageURLs(msg *discord.Message) []string {
	contentURLs := xurls.Strict().FindAllString(msg.Content, -1)
	urls := make([]string, 0, len(msg.Embeds)+len(contentURLs))
	seen := make(map[string]struct{}, len(msg.Embeds)+len(contentURLs))

	add := func(u string) {
		if u == "" {
			return
		}

		if _, ok := seen[u]; ok {
			return
		}

		seen[u] = struct{}{}
		urls = append(urls, u)
	}

	for _, emb := range msg.Embeds {
		add(emb.URL)
	}

	for _, u := range contentURLs {
		add(u)
	}

	return urls
}

func OnReactionRemove(b *bot.Bot) func(*events.MessageReactionRemove) {
	return func(r *events.MessageReactionRemove) {
		if r.UserID == r.Client().ID() {
			return
		}

		name := emojiName(r.Emoji)
		if name != "💖" && name != "🤤" {
			return
		}

		if isBannedInGuild(b, r.GuildID, r.UserID) {
			return
		}

		log := b.Log.With(
			"guild_id", r.GuildID,
			"channel_id", r.ChannelID,
			"message_id", r.MessageID,
			"user_id", r.UserID,
		)

		ctx, cancel := botContext(b, 10*time.Second)
		defer cancel()

		removeBookmark(ctx, b, r, log)
	}
}

func removeBookmark(ctx context.Context, b *bot.Bot, r *events.MessageReactionRemove, log *zap.SugaredLogger) {
	restClient := r.Client().Rest

	msg, err := restClient.GetMessage(r.ChannelID, r.MessageID, rest.WithCtx(ctx))
	if err != nil {
		log.With("error", err).Error("failed to get discord message")
		return
	}

	urls := extractMessageURLs(msg)
	if len(urls) == 0 {
		return
	}

	artworkDB, err := findExistingArtwork(ctx, b, urls)
	if err != nil {
		log.With("error", err).Error("failed to find an artwork")
		return
	}

	if artworkDB == nil {
		return
	}

	dgUser, err := restClient.GetUser(r.UserID, rest.WithCtx(ctx))
	if err != nil {
		log.With("error", err).Error("failed to get discord user")
		return
	}

	if dgUser.Bot {
		return
	}

	hasRemaining, err := hasBookmarkReaction(ctx, restClient, msg, r.ChannelID, r.MessageID, r.UserID)
	if err != nil {
		log.With("error", err).Warn("failed to check remaining bookmark reaction")
		return
	}

	if hasRemaining {
		return
	}

	// Re-check after REST and store calls to narrow the async race with OnGuildBan.
	if isBannedInGuild(b, r.GuildID, r.UserID) {
		return
	}

	log.With("user_id", r.UserID, "artwork_id", artworkDB.ID).Info("removing a bookmark")

	deleted, err := b.Store.DeleteBookmark(ctx, &store.Bookmark{UserID: r.UserID.String(), ArtworkID: artworkDB.ID})
	if err != nil {
		log.With("error", err).Error("failed to remove a bookmark")
		return
	}

	if !deleted {
		return
	}

	sendBookmarkRemovedDM(ctx, b, r, artworkDB, log)
}

func findArtworkIfExists(ctx context.Context, b *bot.Bot, url string) (*store.Artwork, error) {
	found, err := b.FindArtwork(ctx, url)
	if errors.Is(err, store.ErrArtworkNotFound) {
		return nil, nil
	}

	return found, err
}

func cachedArtwork(b *bot.Bot, provider artworks.Provider, id string) artworks.Artwork {
	if b.ArtworkCache == nil {
		return nil
	}

	cached, _ := b.ArtworkCache.Get(provider.Info().Key + ":" + id)

	return cached
}

func findFallbackArtwork(ctx context.Context, b *bot.Bot, provider artworks.Provider, id, rawURL string) (*store.Artwork, error) {
	art, err := fetchBookmarkArtwork(ctx, b, provider, id)
	if errors.Is(err, artworks.ErrArtworkNotFound) {
		return nil, nil
	}

	if err != nil || art == nil || art.URL() == "" || art.URL() == rawURL {
		return nil, err
	}

	return findArtworkIfExists(ctx, b, art.URL())
}

func findExistingArtwork(ctx context.Context, b *bot.Bot, urls []string) (*store.Artwork, error) {
	type fallbackCandidate struct {
		url      string
		id       string
		provider artworks.Provider
	}

	var fallbacks []fallbackCandidate

	for _, url := range urls {
		found, err := findArtworkIfExists(ctx, b, url)
		if err != nil || found != nil {
			return found, err
		}

		id, provider := b.Match(url)
		if provider == nil {
			continue
		}

		if cached := cachedArtwork(b, provider, id); cached != nil {
			if cached.URL() != "" && cached.URL() != url {
				found, err = findArtworkIfExists(ctx, b, cached.URL())
				if err != nil || found != nil {
					return found, err
				}
			}

			continue
		}

		// Bluesky handle URLs can resolve to a different DID key than the raw handle.
		if provider.Info().Key == "bluesky" && !strings.HasPrefix(id, "did:") {
			fallbacks = append(fallbacks, fallbackCandidate{url: url, id: id, provider: provider})
		}
	}

	for _, cand := range fallbacks {
		found, err := findFallbackArtwork(ctx, b, cand.provider, cand.id, cand.url)
		if err != nil || found != nil {
			return found, err
		}
	}

	return nil, nil
}

func sendBookmarkRemovedDM(ctx context.Context, b *bot.Bot, r *events.MessageReactionRemove, artworkDB *store.Artwork, log *zap.SugaredLogger) {
	user, err := b.Store.User(ctx, r.UserID.String())
	if err != nil {
		log.With("error", err, "user_id", r.UserID).Error("failed to find or create a user")
		return
	}

	if user == nil || !user.DM {
		return
	}

	eb := embeds.NewBuilder()
	eb.Title("💔 Successfully removed a bookmark.").
		Description("If you dislike direct messages, disable them by running `/profile dm off`").
		AddField("ID", strconv.Itoa(artworkDB.ID), true).
		AddField("URL", messages.ClickHere(artworkDB.URL), true)

	if len(artworkDB.Images) > 0 {
		eb.Thumbnail(artworkDB.Images[0])
	}

	if err := dgoutils.SendDM(r.Client(), r.UserID, eb.Finalize()); err != nil {
		log.With("error", err).Debug("failed to send a bookmark DM")
	}
}

func hasBookmarkReaction(
	ctx context.Context,
	restClient rest.Rest,
	msg *discord.Message,
	channelID, messageID, userID snowflake.ID,
) (bool, error) {
	// Discord's after parameter is exclusive, so userID-1 returns userID first when present.
	after := 0
	if userID > 0 {
		after = int(userID - 1)
	}

	for _, emoji := range []string{"💖", "🤤"} {
		rxn := findReaction(msg.Reactions, emoji)
		if rxn == nil || rxn.Count == 0 {
			continue
		}

		present, err := hasUserReaction(ctx, restClient, channelID, messageID, userID, after, emoji, rxn)
		if err != nil || present {
			return present, err
		}
	}

	return false, nil
}

func findReaction(reactions []discord.MessageReaction, emoji string) *discord.MessageReaction {
	for i := range reactions {
		if reactions[i].Emoji.ID == 0 && reactions[i].Emoji.Name == emoji {
			return &reactions[i]
		}
	}

	return nil
}

func hasUserReaction(
	ctx context.Context,
	restClient rest.Rest,
	channelID, messageID, userID snowflake.ID,
	after int,
	emoji string,
	rxn *discord.MessageReaction,
) (bool, error) {
	checkNormal := false
	checkBurst := false
	if rxn.CountDetails.Normal > 0 || rxn.CountDetails.Burst > 0 {
		checkNormal = rxn.CountDetails.Normal > 0 && !(rxn.CountDetails.Normal == 1 && rxn.Me)
		checkBurst = rxn.CountDetails.Burst > 0 && !(rxn.CountDetails.Burst == 1 && rxn.MeBurst)
	} else {
		checkNormal = !(rxn.Count == 1 && rxn.Me)
	}

	if checkNormal {
		users, err := restClient.GetReactions(channelID, messageID, emoji, discord.MessageReactionTypeNormal, after, 1, rest.WithCtx(ctx))
		if err != nil {
			return true, err
		}

		if len(users) > 0 && users[0].ID == userID {
			return true, nil
		}
	}

	if checkBurst {
		users, err := restClient.GetReactions(channelID, messageID, emoji, discord.MessageReactionTypeBurst, after, 1, rest.WithCtx(ctx))
		if err != nil {
			return true, err
		}

		if len(users) > 0 && users[0].ID == userID {
			return true, nil
		}
	}

	return false, nil
}

// emojiName is the emoji itself for Unicode emojis.
func emojiName(e discord.PartialEmoji) string {
	if e.Name == nil {
		return ""
	}

	return *e.Name
}

const unexpectedCommandError = "Something went wrong while running this command."

// OnError replies to command failures and logs the rest.
func OnError(b *bot.Bot) gumi.ErrorHandler {
	return func(ctx *gumi.Context, err error) {
		if ctx == nil {
			b.Log.With("error", err).Error("error with nil context")

			return
		}

		var (
			panicErr    *gumi.PanicError
			checkErr    *gumi.CheckError
			cooldownErr *gumi.CooldownError
			cmdErr      *messages.IncorrectCmd
			usrErr      *messages.UserErr
			artworkErr  *artworks.Error
		)

		switch {
		case errors.As(err, &panicErr):
			fields := []any{"error", panicErr, "panic", panicErr.Value, "stacktrace", string(panicErr.Stack)}
			if ctx.Command != nil {
				fields = append(fields, "command", ctx.Command.QualifiedName())
			}

			b.Log.With(fields...).Error("recovered from a panic in handler")
			replyInteractionFailure(b, ctx, unexpectedCommandError)
		case errors.As(err, &checkErr):
			onCheckError(b, ctx, checkErr)
		case errors.As(err, &cooldownErr):
			replyFailure(b, ctx, messages.RateLimit(cooldownErr.Remaining))
		case errors.As(err, &cmdErr):
			onCommandError(b, ctx, cmdErr)
		case errors.As(err, &usrErr):
			onUserError(b, ctx, usrErr)
		case errors.As(err, &artworkErr):
			onArtworkError(b, ctx, artworkErr)
		default:
			if msg, ok := gumi.UserMessageOf(err); ok {
				replyFailure(b, ctx, msg)

				return
			}

			name := ""
			if ctx.Command != nil {
				name = ctx.Command.QualifiedName()
			}

			b.Log.With("error", err, "command", name).Warn("failed to execute command due to an unexpected error")
			replyInteractionFailure(b, ctx, unexpectedCommandError)
		}
	}
}

func onCheckError(b *bot.Bot, ctx *gumi.Context, err *gumi.CheckError) {
	if err.Silent {
		replyInteractionFailure(b, ctx, "You don't have permission to use this command.")

		return
	}

	switch err.Check {
	case "permissions", "bot_permissions":
		replyFailure(b, ctx, messages.NoPerms())
	case "nsfw":
		name := ""
		if ctx.Command != nil {
			name = ctx.Command.QualifiedName()
		}

		replyFailure(b, ctx, messages.NSFWCommand(name))
	case "guild_only":
		replyInteractionFailure(b, ctx, "This command can only be used in a server.")
	case "dm_only":
		replyInteractionFailure(b, ctx, "This command can only be used in DMs.")
	default:
		replyFailure(b, ctx, err.UserMessage())
	}
}

func replyFailure(b *bot.Bot, ctx *gumi.Context, msg string) {
	eb := embeds.NewBuilder()
	eb.FailureTemplate(msg)

	if err := ctx.Reply(gumi.Embed(eb.Finalize())); err != nil {
		b.Log.With("error", err).Error("failed to reply in error handler")
	}
}

// replyInteractionFailure finishes a slash interaction that would otherwise
// stay stuck on "thinking..." or fail with "The application did not respond".
func replyInteractionFailure(b *bot.Bot, ctx *gumi.Context, msg string) {
	if !ctx.IsInteraction() {
		return
	}

	eb := embeds.NewBuilder()
	eb.FailureTemplate(msg)

	if err := ctx.Reply(gumi.Embed(eb.Finalize()).Private()); err != nil {
		b.Log.With("error", err).Error("failed to reply in error handler")
	}
}

func onCommandError(b *bot.Bot, ctx *gumi.Context, err *messages.IncorrectCmd) {
	name := err.Name
	raw := ""

	if ctx.Command != nil {
		name = ctx.Command.QualifiedName()
	}

	if ctx.Message != nil {
		raw = ctx.Message.Content
	}

	b.Log.With("error", err, "command", name, "arguments", raw).Debug("failed to execute command due to a command error")

	lead := ctx.DisplayPrefix()
	if lead == "" {
		lead = "/"
	}

	eb := embeds.NewBuilder()
	eb.FailureTemplate(err.Error() + "\n" + err.Description)

	if ctx.Command != nil {
		eb.AddField(err.Embed.Usage, fmt.Sprintf("`%v`", ctx.Command.Usage(lead)))
	}

	if len(err.Examples) > 0 {
		examples := make([]string, 0, len(err.Examples))
		for _, ex := range err.Examples {
			examples = append(examples, "`"+lead+ex+"`")
		}

		eb.AddField(err.Embed.Example, strings.Join(examples, "\n"))
	}

	if rerr := ctx.Reply(gumi.Embed(eb.Finalize())); rerr != nil {
		b.Log.With("error", rerr).Error("failed to reply in error handler")
	}
}

func onUserError(b *bot.Bot, ctx *gumi.Context, err *messages.UserErr) {
	if uerr := err.Unwrap(); uerr != nil {
		name := ""
		raw := ""

		if ctx.Command != nil {
			name = ctx.Command.QualifiedName()
		}

		if ctx.Message != nil {
			raw = ctx.Message.Content
		}

		b.Log.With("error", uerr, "command", name, "arguments", raw).Info("failed to execute command due to an user error")
	}

	eb := embeds.NewBuilder()
	eb.FailureTemplate(err.Error())

	if rerr := ctx.Reply(gumi.Embed(eb.Finalize())); rerr != nil {
		b.Log.With("error", rerr).Error("failed to reply in error handler")
	}
}

func onArtworkError(b *bot.Bot, ctx *gumi.Context, err *artworks.Error) {
	content := ""
	if ctx.Message != nil {
		content = ctx.Message.Content
	}

	b.Log.With(
		"guild", ctx.GuildID(),
		"channel", ctx.ChannelID(),
		"content", content,
		"err", err,
	).Info("artwork error occurred")

	eb := embeds.NewBuilder().FailureTemplate("")
	eb.Title("❎ Failed to embed artwork")

	switch {
	// Common errors
	case errors.Is(err, artworks.ErrArtworkNotFound):
		eb.Description("Artwork has been removed or is invalid.")
	case errors.Is(err, artworks.ErrRateLimited):
		eb.Description("Boe Tea was rate limited. Please try again later.")

	// Twitter errors
	case errors.Is(err, twitter.ErrTweetNotFound):
		eb.Description("Tweet not found or is NSFW. NSFW tweets can't be embedded due to API changes.")
	case errors.Is(err, twitter.ErrPrivateAccount):
		eb.Description("Unable to view this tweet because this account owner limits who can view their tweets.")

	default:
		name := ""
		if ctx.Command != nil {
			name = ctx.Command.QualifiedName()
		}

		b.Log.With("error", err, "command", name).Warn("failed to execute command due to an unexpected error")
		replyInteractionFailure(b, ctx, unexpectedCommandError)

		return
	}

	msg, ferr := ctx.Followup(gumi.Embed(eb.Finalize()))
	if ferr != nil {
		b.Log.With("error", ferr).Error("failed to reply in error handler")

		return
	}

	b.Sender.Expire(msg)
}
