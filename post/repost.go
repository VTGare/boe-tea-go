package post

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/VTGare/boe-tea-go/internal/dgoutils"
	"github.com/VTGare/boe-tea-go/internal/sender"
	"github.com/VTGare/boe-tea-go/messages"
	"github.com/VTGare/boe-tea-go/repost"
	"github.com/VTGare/boe-tea-go/store"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

const (
	repostWarnColor   = 0xf0b232
	maxEmbedDescChars = 4096
)

type repostHit struct {
	record        *repost.Record
	providerLabel string
}

type recordCandidate struct {
	sourceKey     string
	url           string
	providerLabel string
	// userMsgOnly marks links from disabled providers, where no bot
	// embed is sent and the user's own message is the post.
	userMsgOnly bool
}

func repostScope(guild *store.Guild) repost.Scope {
	if guild != nil && guild.Repost.EffectiveScope() == store.RepostScopeServer {
		return repost.ScopeServer
	}

	return repost.ScopeChannel
}

func (r *Poster) repostEnabled(guild *store.Guild) bool {
	return r.deps.Reposts != nil && guild != nil && guild.ID != "" && guild.Repost.Mode != store.RepostOff
}

// CheckStrictRepost checks whether rawURL is blocked by strict repost
// mode without fetching the artwork. Used by /share before deferring so
// blocked reposts can reply ephemerally.
func (r *Poster) CheckStrictRepost(ctx context.Context, guildID, channelID snowflake.ID, rawURL string) (discord.Embed, bool) {
	if r.deps.Reposts == nil || guildID == 0 || r.deps.Guilds == nil {
		return discord.Embed{}, false
	}

	guild, err := r.deps.Guilds.Guild(ctx, dgoutils.IDString(guildID))
	if err != nil || guild == nil || guild.Repost.Mode != store.RepostStrict {
		return discord.Embed{}, false
	}

	id, provider := r.match(rawURL)
	if provider == nil {
		return discord.Embed{}, false
	}

	rec, err := r.deps.Reposts.Find(ctx, repost.Lookup{
		GuildID:   guild.ID,
		ChannelID: channelID.String(),
		SourceKey: provider.Info().Key + ":" + id,
		Scope:     repostScope(guild),
		TTL:       guild.Repost.TTL,
	})
	if err != nil || rec == nil {
		return discord.Embed{}, false
	}

	hit := repostHit{record: rec, providerLabel: provider.Info().Label}

	return buildRepostEmbed(channelID, []repostHit{hit}, false), true
}

func (r *Poster) recordReposts(
	ctx context.Context,
	guild *store.Guild,
	channelID snowflake.ID,
	run Post,
	opts runOpts,
	fetched fetchResults,
	delivered deliverResult,
) []repostHit {
	if !r.repostEnabled(guild) || len(fetched.toRecord) == 0 {
		return nil
	}

	var raced []repostHit

	for _, cand := range fetched.toRecord {
		msgID := recordMessageID(cand, run, opts, delivered)
		if msgID == 0 {
			continue
		}

		rec := repost.Record{
			GuildID:   guild.ID,
			ChannelID: channelID.String(),
			SourceKey: cand.sourceKey,
			URL:       cand.url,
			MessageID: msgID.String(),
		}

		existing, recorded, err := r.deps.Reposts.Record(ctx, rec, repostScope(guild), guild.Repost.TTL)
		if err != nil {
			r.log.With(
				"guild_id", guild.ID,
				"channel_id", channelID,
				"source_key", cand.sourceKey,
				"url", cand.url,
				"error", err,
			).Error("failed to record repost")

			continue
		}

		if !recorded && existing != nil {
			raced = append(raced, repostHit{record: existing, providerLabel: cand.providerLabel})
		}
	}

	return raced
}

func recordMessageID(cand recordCandidate, run Post, opts runOpts, delivered deliverResult) snowflake.ID {
	if opts.isCrosspost || run.IsInteraction {
		return delivered.firstMsgByKey[cand.sourceKey]
	}

	if cand.userMsgOnly || delivered.firstMsgByKey[cand.sourceKey] != 0 || delivered.skippedAllKeys[cand.sourceKey] {
		return run.MessageID
	}

	return 0
}

func (r *Poster) notifyReposts(ctx context.Context, guild *store.Guild, run Post, hits []repostHit, matched int) error {
	if len(hits) == 0 {
		return nil
	}

	log := r.log.With(
		"guild_id", guild.ID,
		"channel_id", run.ChannelID,
		"user_id", run.AuthorID,
	)

	errs := make([]error, 0)
	deleted := false

	if guild.Repost.Mode == store.RepostStrict && !run.IsInteraction && matched == len(hits) {
		perm, err := r.deps.Sender.HasChannelPerms(
			ctx,
			run.GuildID,
			run.ChannelID,
			discord.PermissionViewChannel|discord.PermissionManageMessages,
		)
		if err != nil {
			log.With("error", err).Warn("failed to check delete message perms")
		}

		if perm {
			if err := r.deps.Sender.DeleteMessage(ctx, run.ChannelID, run.MessageID); err != nil {
				log.With("message_id", run.MessageID, "error", err).Warn("failed to delete original repost message")

				errs = append(errs, fmt.Errorf("failed to delete original repost message: %w", err))
			} else {
				deleted = true
			}
		}
	}

	embed := buildRepostEmbed(run.ChannelID, hits, true)
	msg := discord.MessageCreate{Embeds: []discord.Embed{embed}}

	switch {
	case !deleted && !run.IsInteraction && run.MessageID != 0:
		msg.MessageReference = &discord.MessageReference{
			ChannelID:       &run.ChannelID,
			MessageID:       &run.MessageID,
			FailIfNotExists: false,
		}
		if run.GuildID != 0 {
			msg.MessageReference.GuildID = &run.GuildID
		}
	case run.AuthorID != 0:
		msg.Content = fmt.Sprintf("<@%d>", run.AuthorID)
		msg.AllowedMentions = &discord.AllowedMentions{
			Users: []snowflake.ID{run.AuthorID},
		}
	}

	repostMsg, err := r.deps.Sender.SendComplex(ctx, run.ChannelID, msg)
	if err != nil {
		if errors.Is(err, sender.ErrSkipped) {
			return errors.Join(errs...)
		}

		log.With("error", err).Warn("failed to send repost message")

		return errors.Join(append(errs, fmt.Errorf("failed to send repost message: %w", err))...)
	}

	r.deps.Sender.Expire(repostMsg)

	return errors.Join(errs...)
}

func buildRepostEmbed(currentChannelID snowflake.ID, hits []repostHit, autoExpires bool) discord.Embed {
	var desc string
	if len(hits) == 1 {
		desc = formatSingleRepost(currentChannelID, hits[0], autoExpires)
	} else {
		desc = formatMultiReposts(currentChannelID, hits, autoExpires)
	}

	return discord.Embed{
		Color:       repostWarnColor,
		Description: desc,
	}
}

func formatSingleRepost(currentChannelID snowflake.ID, hit repostHit, autoExpires bool) string {
	rec := hit.record
	location := "Already posted here"
	if rec.ChannelID != "" && rec.ChannelID != currentChannelID.String() {
		location = fmt.Sprintf("Already posted in <#%s>", rec.ChannelID)
	}

	label := hit.providerLabel
	if label == "" {
		label = "Artwork"
	}

	meta := []string{messages.NamedLink(label, rec.URL)}
	if !rec.PostedAt.IsZero() {
		meta = append(meta, "posted "+messages.RelativeTimestamp(rec.PostedAt))
	}

	meta = append(meta, "expires "+messages.RelativeTimestamp(rec.ExpiresAt))
	if autoExpires {
		meta = append(meta, "disappears in 15s")
	}

	return fmt.Sprintf(
		"**%s** · %s\n-# %s",
		location,
		messages.NamedLink("Jump to original", jumpURL(rec)),
		strings.Join(meta, " · "),
	)
}

func formatMultiReposts(currentChannelID snowflake.ID, hits []repostHit, autoExpires bool) string {
	var b strings.Builder

	fmt.Fprintf(&b, "**%d reposts detected**", len(hits))

	tail := ""
	if autoExpires {
		tail = "\n-# Disappears in 15s"
	}

	const overflowReserve = 32
	limit := maxEmbedDescChars - len(tail) - overflowReserve

	for i, hit := range hits {
		rec := hit.record
		label := hit.providerLabel
		if label == "" {
			label = "Artwork"
		}

		where := ""
		if rec.ChannelID != "" && rec.ChannelID != currentChannelID.String() {
			where = fmt.Sprintf(" in <#%s>", rec.ChannelID)
		}

		parts := []string{
			fmt.Sprintf("%d. %s", i+1, messages.NamedLink(label, rec.URL)),
			messages.NamedLink("original", jumpURL(rec)) + where,
		}
		if !rec.PostedAt.IsZero() {
			parts = append(parts, "posted "+messages.RelativeTimestamp(rec.PostedAt))
		}

		parts = append(parts, "expires "+messages.RelativeTimestamp(rec.ExpiresAt))
		line := strings.Join(parts, " · ")

		if b.Len()+1+len(line) > limit {
			fmt.Fprintf(&b, "\n… and %d more", len(hits)-i)

			break
		}

		b.WriteByte('\n')
		b.WriteString(line)
	}

	b.WriteString(tail)

	return b.String()
}

func jumpURL(rec *repost.Record) string {
	return fmt.Sprintf("https://discord.com/channels/%s/%s/%s", rec.GuildID, rec.ChannelID, rec.MessageID)
}
