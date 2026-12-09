package post

import (
	"context"
	"errors"
	"fmt"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/artworks/render"
	"github.com/VTGare/boe-tea-go/artworks/twitter"
	"github.com/VTGare/boe-tea-go/internal/cache"
	"github.com/VTGare/boe-tea-go/internal/dgoutils"
	"github.com/VTGare/boe-tea-go/internal/sender"
	"github.com/VTGare/boe-tea-go/internal/spool"
	"github.com/VTGare/boe-tea-go/messages"
	"github.com/VTGare/boe-tea-go/repost"
	"github.com/VTGare/boe-tea-go/store"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
	"golang.org/x/sync/errgroup"
)

type fetchedItem struct {
	artwork   artworks.Artwork
	provider  artworks.Provider
	sourceKey string
	url       string
}

// fetchResults holds what a fetch found, in the order of the input URLs.
type fetchResults struct {
	items         []fetchedItem
	reposts       []repostHit
	toRecord      []recordCandidate
	matched       int
	originTwitter bool
}

func (f fetchResults) empty() bool {
	return len(f.items) == 0 && len(f.reposts) == 0 && len(f.toRecord) == 0
}

type fetchJob struct {
	url       string
	id        string
	sourceKey string
	provider  artworks.Provider
}

// fetchSlot is the result for one URL. It can have both a repost and an artwork.
type fetchSlot struct {
	artwork       artworks.Artwork
	provider      artworks.Provider
	url           string
	sourceKey     string
	providerLabel string
	rep           *repostHit
	needsRecord   bool
	userMsgOnly   bool
	err           error
}

// fetch looks up every URL, keeping input order. Reposts are checked here
// and recorded after delivery succeeds.
func (r *Poster) fetch(ctx context.Context, guild *store.Guild, channelID snowflake.ID, urls []string, opts runOpts) (fetchResults, error) {
	if err := ctx.Err(); err != nil {
		return fetchResults{}, err
	}

	log := r.log.With(
		"guild_id", guild.ID,
		"channel_id", channelID,
	)

	if ok, err := r.deps.Sender.HasChannelPerms(ctx, dgoutils.ParseID(guild.ID), channelID, sender.SendPermissions); !ok {
		log.Warn("skipping fetch, missing send permissions")

		return fetchResults{}, nil
	} else if err != nil {
		log.With("error", err).Debug("permission lookup failed, attempting fetch")
	}

	matched := make(map[string]struct{})
	jobs := make([]fetchJob, 0, len(urls))

	for _, url := range urls {
		id, provider := r.match(url)
		if provider == nil {
			continue
		}

		sourceKey := provider.Info().Key + ":" + id
		if _, ok := matched[sourceKey]; ok {
			continue
		}

		matched[sourceKey] = struct{}{}

		jobs = append(jobs, fetchJob{
			url:       url,
			id:        id,
			sourceKey: sourceKey,
			provider:  provider,
		})
	}

	slots := make([]fetchSlot, len(jobs))

	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(r.maxConc)

	for i := range jobs {
		g.Go(func() error {
			slots[i] = r.doFetch(ctx, guild, channelID, jobs[i], opts)

			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return fetchResults{}, err
	}

	results := fetchResults{
		items:    make([]fetchedItem, 0, len(jobs)),
		reposts:  make([]repostHit, 0),
		toRecord: make([]recordCandidate, 0, len(jobs)),
		matched:  len(matched),
	}

	errs := make([]error, 0)

	for _, slot := range slots {
		if slot.rep != nil {
			results.reposts = append(results.reposts, *slot.rep)
		}

		if slot.needsRecord {
			results.toRecord = append(results.toRecord, recordCandidate{
				sourceKey:     slot.sourceKey,
				url:           slot.url,
				providerLabel: slot.providerLabel,
				userMsgOnly:   slot.userMsgOnly,
			})
		}

		switch {
		case slot.artwork != nil:
			results.items = append(results.items, fetchedItem{
				artwork:   slot.artwork,
				provider:  slot.provider,
				sourceKey: slot.sourceKey,
				url:       slot.url,
			})

			if _, ok := slot.provider.(*twitter.Twitter); ok && slot.artwork.Len() > 0 {
				results.originTwitter = true
			}
		case slot.err != nil:
			errs = append(errs, slot.err)
		}
	}

	return results, errors.Join(errs...)
}

func (r *Poster) match(url string) (string, artworks.Provider) {
	if r.deps.Match == nil {
		return "", nil
	}

	return r.deps.Match(url)
}

func (r *Poster) hasMatch(urls []string) bool {
	for _, url := range urls {
		if _, provider := r.match(url); provider != nil {
			return true
		}
	}

	return false
}

func (r *Poster) doFetch(ctx context.Context, guild *store.Guild, channelID snowflake.ID, job fetchJob, opts runOpts) fetchSlot {
	log := r.log.With(
		"guild_id", guild.ID,
		"channel_id", channelID,
		"provider", fmt.Sprintf("%T", job.provider),
		"url", job.url,
	)

	log.Debug("matched a url")

	slot := fetchSlot{
		url:           job.url,
		sourceKey:     job.sourceKey,
		providerLabel: job.provider.Info().Label,
	}

	if r.repostEnabled(guild) {
		rec, err := r.deps.Reposts.Find(ctx, repost.Lookup{
			GuildID:   guild.ID,
			ChannelID: channelID.String(),
			SourceKey: job.sourceKey,
			Scope:     repostScope(guild),
			TTL:       guild.Repost.TTL,
		})
		if err != nil && !errors.Is(err, repost.ErrNotFound) {
			log.With("error", err).Error("failed to find a repost")
		}

		if rec != nil {
			slot.rep = &repostHit{record: rec, providerLabel: job.provider.Info().Label}

			if opts.isCrosspost || guild.Repost.Mode == store.RepostStrict {
				return slot
			}
		} else if err == nil || errors.Is(err, repost.ErrNotFound) {
			slot.needsRecord = true
		}
	}

	_, isTwitter := job.provider.(*twitter.Twitter)

	// Twitter crossposts bypass guild settings by design.
	if !guild.ProviderEnabled(job.provider.Info().Key) && !opts.isCommand && !(opts.isCrosspost && isTwitter) {
		if slot.needsRecord && !opts.isCrosspost && !opts.isInteraction {
			slot.userMsgOnly = true
		} else {
			slot.needsRecord = false
		}

		return slot
	}

	artwork, err := r.getOrFetch(ctx, job.provider, job.id)
	if err != nil {
		slot.needsRecord = false
		slot.err = err

		return slot
	}

	// Auto-posts should drop imageless tweets.
	if !opts.isCommand {
		if tweet, ok := artwork.(*twitter.Artwork); ok && tweet.Len() == 0 {
			log.Debug("skipping imageless tweet outside commands")
			slot.needsRecord = false

			return slot
		}
	}

	slot.artwork = artwork
	slot.provider = job.provider

	return slot
}

func (r *Poster) getOrFetch(ctx context.Context, provider artworks.Provider, id string) (artworks.Artwork, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	key := provider.Info().Key + ":" + id

	if r.deps.ArtworkCache != nil {
		if cached, ok := r.deps.ArtworkCache.Get(key); ok && cached != nil {
			return cached, nil
		}
	}

	artwork, err := provider.Find(ctx, id)
	if err != nil {
		return nil, err
	}

	if r.deps.ArtworkCache != nil {
		r.deps.ArtworkCache.Set(key, artwork)
	}

	return artwork, nil
}

type sentPage struct {
	info     *cache.MessageInfo
	msg      *discord.Message
	embedURL string
}

type deliverResult struct {
	pages          []sentPage
	firstMsgByKey  map[string]snowflake.ID
	skippedAllKeys map[string]bool
}

type builtMessages struct {
	bundles        []render.Bundle
	skippedAllKeys map[string]bool
	files          []*discord.File
}

func (b *builtMessages) Close() {
	spool.RemoveFiles(b.files)
	b.files = nil
}

// deliver renders and sends every page. A failed page doesn't stop the
// rest; all errors are returned together.
func (r *Poster) deliver(ctx context.Context, guild *store.Guild, channelID snowflake.ID, items []fetchedItem, run Post, opts runOpts) (deliverResult, error) {
	res := deliverResult{
		firstMsgByKey:  make(map[string]snowflake.ID),
		skippedAllKeys: make(map[string]bool),
	}

	built, err := r.buildMessages(ctx, guild, items, run, opts)
	if err != nil {
		return res, &renderError{err}
	}
	defer built.Close()

	res.skippedAllKeys = built.skippedAllKeys

	if len(built.bundles) == 0 {
		return res, nil
	}

	bundles := built.bundles

	// Only the first bundle is filtered since this code path can only be reached through a command.
	bundles[0].Sends = applySkip(bundles[0].Sends, run.Skip)
	bundles = applyLimit(bundles, guild.Posting.Limit)

	if opts.isCrosspost && len(bundles) > 0 && len(bundles[0].Sends) > 0 {
		first := bundles[0].Sends[0]
		if first != nil && len(first.Embeds) > 0 {
			first.Content = first.Embeds[0].URL + "\n" + first.Content
		}
	}

	log := r.log.With(
		"guild_id", guild.ID,
		"channel_id", channelID,
		"crosspost", opts.isCrosspost,
	)

	pages := make([]sentPage, 0)
	errs := make([]error, 0)

	for _, bundle := range bundles {
		for _, message := range bundle.Sends {
			if message == nil {
				continue
			}

			if err := ctx.Err(); err != nil {
				errs = append(errs, err)
				res.pages = pages

				return res, errors.Join(errs...)
			}

			msg, err := r.deps.Sender.SendComplex(ctx, channelID, *message)
			if err != nil {
				if errors.Is(err, sender.ErrSkipped) {
					continue
				}

				if kind := classify(err); kind == KindNoPerms {
					log.With("channel_id", channelID).Debug("skipping send, missing permissions")
				} else {
					log.With("error", err).Warn("failed to send artwork message")
				}

				errs = append(errs, &Error{Kind: classify(err), Cause: err})
				if ctx.Err() != nil {
					res.pages = pages

					return res, errors.Join(errs...)
				}

				continue
			}

			if bundle.SourceKey != "" && res.firstMsgByKey[bundle.SourceKey] == 0 {
				res.firstMsgByKey[bundle.SourceKey] = msg.ID
			}

			var embedURL string
			if len(message.Embeds) > 0 {
				embedURL = message.Embeds[0].URL
			}

			pages = append(pages, sentPage{
				info:     &cache.MessageInfo{MessageID: msg.ID.String(), ChannelID: msg.ChannelID.String(), ArtworkID: bundle.ID},
				msg:      msg,
				embedURL: embedURL,
			})
		}
	}

	res.pages = pages

	return res, errors.Join(errs...)
}

func (r *Poster) buildMessages(ctx context.Context, guild *store.Guild, items []fetchedItem, run Post, opts runOpts) (builtMessages, error) {
	inputs := make([]render.Input, 0, len(items))
	skippedAll := make(map[string]bool)
	allFiles := make([]*discord.File, 0)

	ok := false
	defer func() {
		if !ok {
			spool.RemoveFiles(allFiles)
		}
	}()

	for _, item := range items {
		if item.artwork == nil {
			continue
		}

		var quote string
		if guild.Posting.Quotes && r.deps.RandomQuote != nil {
			quote = r.deps.RandomQuote(guild.Posting.NSFWQuotes)
		}

		rendered, err := item.artwork.Render(ctx)
		if err != nil {
			return builtMessages{}, err
		}

		allFiles = append(allFiles, rendered.Files...)
		for _, img := range rendered.Images {
			if img.File != nil {
				allFiles = append(allFiles, img.File)
			}
		}

		skip := skipFirst(guild, item.artwork, opts)
		if skip && len(rendered.Images) == 1 && len(rendered.Files) == 0 && item.sourceKey != "" {
			skippedAll[item.sourceKey] = true
		}

		inputs = append(inputs, render.Input{
			ID:            item.artwork.ID(),
			SourceKey:     item.sourceKey,
			Footer:        quote,
			Rendered:      rendered,
			SkipFirstPage: skip,
		})
	}

	if len(inputs) == 0 {
		ok = true

		return builtMessages{skippedAllKeys: skippedAll, files: allFiles}, nil
	}

	bundles := render.Build(inputs, renderOptions(guild, run, opts))
	ok = true

	return builtMessages{
		bundles:        bundles,
		skippedAllKeys: skippedAll,
		files:          allFiles,
	}, nil
}

func renderOptions(guild *store.Guild, run Post, opts runOpts) render.Options {
	renderOpts := render.Options{
		TagsEnabled: guild.Posting.Tags,
		Crosspost:   opts.isCrosspost,
	}

	if opts.isCrosspost {
		renderOpts.AuthorName = messages.CrosspostBy(run.AuthorName)
		renderOpts.AuthorIconURL = run.AuthorAvatar
	} else if !run.IsInteraction {
		renderOpts.Reference = &discord.MessageReference{
			ChannelID: &run.ChannelID,
			MessageID: &run.MessageID,
		}

		if run.GuildID != 0 {
			renderOpts.Reference.GuildID = &run.GuildID
		}
	}

	return renderOpts
}

func skipFirst(guild *store.Guild, a artworks.Artwork, opts runOpts) bool {
	if !guild.Posting.SkipFirstTweet {
		return false
	}

	if opts.isCommand {
		return false
	}

	tweet, isTwitter := a.(*twitter.Artwork)
	if !isTwitter {
		return false
	}

	if a.Len() == 0 {
		return true
	}

	if len(tweet.Videos) > 0 || opts.isCrosspost {
		return false
	}

	return true
}

func applySkip(sends []*discord.MessageCreate, skip SkipFilter) []*discord.MessageCreate {
	if skip.Mode == SkipModeNone || len(skip.Indices) == 0 {
		return sends
	}

	filtered := make([]*discord.MessageCreate, 0, len(sends))

	switch skip.Mode {
	case SkipModeExclude:
		for ind, val := range sends {
			if _, ok := skip.Indices[ind+1]; !ok {
				filtered = append(filtered, val)
			}
		}
	case SkipModeInclude:
		for ind, val := range sends {
			if _, ok := skip.Indices[ind+1]; ok {
				filtered = append(filtered, val)
			}
		}
	default:
		return sends
	}

	return filtered
}

// applyLimit truncates over-limit albums.
func applyLimit(bundles []render.Bundle, limit int) []render.Bundle {
	count := 0
	for _, bundle := range bundles {
		count += len(bundle.Sends)
	}

	if count <= limit {
		return bundles
	}

	if len(bundles) == 0 || len(bundles[0].Sends) == 0 || bundles[0].Sends[0] == nil {
		return bundles
	}

	if limit < 0 {
		limit = 0
	}

	bundles[0].Sends[0].Content = messages.LimitExceeded(limit, len(bundles), count)

	if len(bundles) == 1 {
		if limit < len(bundles[0].Sends) {
			bundles[0].Sends = bundles[0].Sends[:limit]
		}

		return bundles
	}

	filtered := make([]render.Bundle, 0, limit)
	for _, bundle := range bundles {
		if len(bundle.Sends) > 0 {
			filtered = append(filtered, render.Bundle{
				ID:        bundle.ID,
				SourceKey: bundle.SourceKey,
				Sends:     []*discord.MessageCreate{bundle.Sends[0]},
			})
		}
	}

	return filtered
}

// finalize does the follow-up after sending: stats and bookmark reactions.
func (r *Poster) finalize(ctx context.Context, guild *store.Guild, channelID snowflake.ID, run Post, pages []sentPage, fetched fetchResults, opts runOpts) error {
	r.recordArtworkStats(fetched.items)

	if !guild.Posting.Reactions {
		return nil
	}

	reactOrigin := !opts.isCommand && !opts.isCrosspost && fetched.originTwitter
	reactPages := len(pages) > 0 && hasReactableMedia(fetched.items)

	if !reactOrigin && !reactPages {
		return nil
	}

	if !r.canReact(ctx, guild, channelID) {
		return nil
	}

	errs := make([]error, 0)

	if reactOrigin {
		if err := r.addBookmarkReactions(ctx, run.ChannelID, run.MessageID); err != nil {
			switch {
			case dgoutils.IsReactionBlocked(err):
				// The author blocked the bot. Reactions on the bot's own pages still work.
				r.log.With("channel_id", run.ChannelID, "message_id", run.MessageID).Debug("origin reaction blocked by author")
			case dgoutils.IsForbidden(err):
				r.log.With("channel_id", run.ChannelID, "error", err).Debug("stopping reactions after 403")

				return nil
			default:
				r.log.With("error", err).Debug("failed to add bookmark reactions")

				errs = append(errs, fmt.Errorf("failed to add bookmark reactions: %w", err))
			}
		}
	}

	if reactPages {
		errs = append(errs, r.reactToPages(ctx, pages)...)
	}

	return errors.Join(errs...)
}

func (r *Poster) recordArtworkStats(items []fetchedItem) {
	if r.deps.RecordArtwork == nil {
		return
	}

	for _, item := range items {
		if item.provider == nil {
			continue
		}

		r.deps.RecordArtwork(item.provider)
	}
}

func hasReactableMedia(items []fetchedItem) bool {
	for _, item := range items {
		if item.artwork != nil && item.artwork.Len() > 0 {
			return true
		}
	}

	return false
}

func (r *Poster) canReact(ctx context.Context, guild *store.Guild, channelID snowflake.ID) bool {
	ok, err := r.deps.Sender.HasChannelPerms(
		ctx,
		dgoutils.ParseID(guild.ID),
		channelID,
		discord.PermissionViewChannel|discord.PermissionReadMessageHistory|discord.PermissionAddReactions,
	)
	if !ok && err == nil {
		r.log.With("guild_id", guild.ID, "channel_id", channelID).Debug("skipping reactions, missing add-reactions permission")

		return false
	}

	if err != nil {
		r.log.With("guild_id", guild.ID, "channel_id", channelID, "error", err).Debug("permission lookup failed, attempting reactions")
	}

	return true
}

func (r *Poster) reactToPages(ctx context.Context, pages []sentPage) []error {
	errs := make([]error, 0)

	for _, page := range pages {
		if page.msg == nil || page.embedURL == "" {
			continue
		}

		if ctx.Err() != nil {
			break
		}

		if err := r.addBookmarkReactions(ctx, page.msg.ChannelID, page.msg.ID); err != nil {
			if dgoutils.IsForbidden(err) {
				r.log.With("channel_id", page.msg.ChannelID, "error", err).Debug("stopping reactions after 403")

				break
			}

			wrapped := fmt.Errorf("failed to add reactions: %w", err)

			errs = append(errs, &Error{Kind: classify(wrapped), Cause: wrapped})
		}
	}

	return errs
}

func (r *Poster) addBookmarkReactions(ctx context.Context, channelID, messageID snowflake.ID) error {
	for _, reaction := range []string{"💖", "🤤"} {
		if err := r.deps.Sender.AddReaction(ctx, channelID, messageID, reaction); err != nil {
			return err
		}
	}

	return nil
}

type crossSlot struct {
	infos []*cache.MessageInfo
	err   error
}

func (r *Poster) crosspostOne(ctx context.Context, run Post, userID snowflake.ID, groupName string, channelID snowflake.ID, sourceNSFW bool) crossSlot {
	log := r.log.With(
		"user_id", userID,
		"group", groupName,
		"channel_id", channelID,
	)

	guildID, err := r.deps.Sender.ChannelGuildID(ctx, channelID)
	if err != nil {
		log.With("error", err).Info("failed to crosspost")

		return crossSlot{}
	}

	member, err := r.deps.Sender.IsMember(ctx, guildID, userID)
	if err != nil {
		log.With("error", err).Info("failed to check membership, keeping crosspost channel")

		return crossSlot{}
	}

	if !member {
		log.Debug("member left the server, removing crosspost channel")

		if _, err := r.deps.Users.DeleteCrosspostChannel(ctx, userID.String(), groupName, channelID.String()); err != nil {
			log.With("error", err).Error("failed to remove a channel from user's group")
		}

		return crossSlot{}
	}

	if !r.deps.Sender.CanMemberPost(ctx, channelID, userID) {
		log.Debug("skipping crosspost, member cannot post in target channel")

		return crossSlot{}
	}

	if sourceNSFW && !r.deps.Sender.ChannelNSFW(ctx, channelID) {
		log.Debug("skipping crosspost from NSFW channel to SFW channel")

		return crossSlot{}
	}

	guild, err := r.deps.Guilds.Guild(ctx, dgoutils.IDString(guildID))
	if err != nil {
		log.With("error", err).Info("failed to find guild")

		return crossSlot{}
	}

	if guild == nil {
		log.Info("failed to find guild")

		return crossSlot{}
	}

	if !guild.Posting.Crosspost {
		return crossSlot{}
	}

	if !guild.PostsIn(channelID.String()) {
		return crossSlot{}
	}

	opts := run.crosspostOpts()
	errs := make([]error, 0)

	fetched, err := r.fetch(ctx, guild, channelID, run.URLs, opts)
	if err != nil {
		log.With("error", err).Error("failed to fetch artworks")

		errs = append(errs, fmt.Errorf("failed to fetch artworks: %w", err))
		if ctx.Err() != nil && fetched.empty() {
			return crossSlot{err: errors.Join(errs...)}
		}
	}

	writeCtx, cancelWrite := r.writeContext(ctx)
	defer cancelWrite()

	delivered, err := r.deliver(writeCtx, guild, channelID, fetched.items, run, opts)
	if err != nil {
		if _, ok := errors.AsType[*renderError](err); ok {
			log.With("error", err).Error("failed to render artworks")

			errs = append(errs, err)

			return crossSlot{err: errors.Join(errs...)}
		}

		log.With("error", err).Error("failed to send messages")

		errs = append(errs, err)
	}

	r.recordReposts(writeCtx, guild, channelID, run, opts, fetched, delivered)

	if err := r.finalize(writeCtx, guild, channelID, run, delivered.pages, fetched, opts); err != nil {
		errs = append(errs, err)
	}

	return crossSlot{
		infos: pagesToInfos(delivered.pages),
		err:   errors.Join(errs...),
	}
}
