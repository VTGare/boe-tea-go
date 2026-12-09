package sender

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/VTGare/boe-tea-go/internal/dgoutils"
	"github.com/VTGare/boe-tea-go/internal/spool"
	"github.com/disgoorg/disgo/bot"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/disgo/rest"
	"github.com/disgoorg/snowflake/v2"
	"go.uber.org/zap"
)

const (
	defaultRetries      = 3
	defaultBackoff      = 500 * time.Millisecond
	spoolAcquireTimeout = 60 * time.Second
)

var nonceSeq atomic.Uint64

func nextNonce() string {
	id := uint64(snowflake.New(time.Now())) | (nonceSeq.Add(1) & 0x3fffff)

	return snowflake.ID(id).String()
}

var _ Sender = (*DiscordSender)(nil)

type DiscordSender struct {
	ctx    context.Context
	client *bot.Client
	log    *zap.SugaredLogger

	retries int
	backoff time.Duration
}

func NewDiscordSender(ctx context.Context, client *bot.Client, log *zap.SugaredLogger) *DiscordSender {
	if ctx == nil {
		ctx = context.Background()
	}

	if log == nil {
		log = zap.NewNop().Sugar()
	}

	return &DiscordSender{
		ctx:     ctx,
		client:  client,
		log:     log,
		retries: defaultRetries,
		backoff: defaultBackoff,
	}
}

func (d *DiscordSender) SendComplex(ctx context.Context, channelID snowflake.ID, message discord.MessageCreate) (*discord.Message, error) {
	if len(message.Files) > 0 {
		defer spool.RemoveFiles(message.Files)
	}

	if err := d.checkRest(); err != nil {
		return nil, err
	}

	required := SendPermissions
	if len(message.Files) > 0 {
		required |= discord.PermissionAttachFiles
	}

	if ok, err := d.channelPerms(channelID, required); !ok {
		d.log.With("channel_id", channelID).Warn("skipping send, missing permissions")

		return nil, ErrSkipped
	} else if err != nil {
		d.log.With("error", err).Debug("permission lookup failed, attempting send")
	}

	ctx, cancel := d.linkCtx(ctx)
	defer cancel()

	if len(message.Files) > 0 {
		acquireCtx, acquireCancel := context.WithTimeout(ctx, spoolAcquireTimeout)
		release, err := spool.Acquire(acquireCtx)
		acquireCancel()
		if err != nil {
			return nil, err
		}
		defer release()
	}

	if message.Nonce == "" {
		message.Nonce = nextNonce()
		message.EnforceNonce = true
	}

	var msg *discord.Message
	err := d.retry(ctx, func() error {
		rewind(message.Files)

		var err error
		msg, err = d.client.Rest.CreateMessage(channelID, message, rest.WithCtx(ctx))

		return err
	})
	if err != nil {
		return nil, fmt.Errorf("failed to send message: %w", err)
	}

	return msg, nil
}

func (d *DiscordSender) DeleteMessage(ctx context.Context, channelID, messageID snowflake.ID) error {
	if err := d.checkRest(); err != nil {
		return err
	}

	ctx, cancel := d.linkCtx(ctx)
	defer cancel()

	err := d.retry(ctx, func() error {
		return d.client.Rest.DeleteMessage(channelID, messageID, rest.WithCtx(ctx))
	})
	if err != nil {
		return fmt.Errorf("failed to delete message: %w", err)
	}

	return nil
}

func (d *DiscordSender) AddReaction(ctx context.Context, channelID, messageID snowflake.ID, emoji string) error {
	if err := d.checkRest(); err != nil {
		return err
	}

	ctx, cancel := d.linkCtx(ctx)
	defer cancel()

	err := d.retry(ctx, func() error {
		return d.client.Rest.AddReaction(channelID, messageID, emoji, rest.WithCtx(ctx))
	})
	if err != nil {
		return fmt.Errorf("failed to add reaction: %w", err)
	}

	return nil
}

func (d *DiscordSender) ChannelGuildID(ctx context.Context, channelID snowflake.ID) (snowflake.ID, error) {
	ctx, cancel := d.linkCtx(ctx)
	defer cancel()

	channel, err := d.fetchChannel(ctx, channelID)
	if err != nil {
		return 0, fmt.Errorf("failed to get channel: %w", err)
	}

	if ch, ok := channel.(discord.GuildChannel); ok {
		return ch.GuildID(), nil
	}

	return 0, nil
}

func (d *DiscordSender) IsMember(ctx context.Context, guildID, userID snowflake.ID) (bool, error) {
	if err := d.checkRest(); err != nil {
		return false, err
	}

	ctx, cancel := d.linkCtx(ctx)
	defer cancel()

	err := d.retry(ctx, func() error {
		_, err := d.client.Rest.GetMember(guildID, userID, rest.WithCtx(ctx))

		return err
	})
	if err != nil {
		if dgoutils.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("failed to get member: %w", err)
	}

	return true, nil
}

func (d *DiscordSender) HasChannelPerms(_ context.Context, guildID, channelID snowflake.ID, permissions discord.Permissions) (bool, error) {
	// DMs have no guild permissions.
	if guildID == 0 {
		return true, nil
	}

	return d.channelPerms(channelID, permissions)
}

func (d *DiscordSender) CanMemberPost(ctx context.Context, channelID, userID snowflake.ID) bool {
	if d.client == nil || d.client.Caches == nil || channelID == 0 || userID == 0 {
		return false
	}

	ctx, cancel := d.linkCtx(ctx)
	defer cancel()

	ch, err := d.fetchChannel(ctx, channelID)
	if err != nil {
		return false
	}

	targetCh, ok := ch.(discord.GuildMessageChannel)
	if !ok {
		return false
	}

	var permCh discord.GuildChannel = targetCh
	required := discord.PermissionViewChannel | discord.PermissionSendMessages

	var privateThread *discord.GuildThread
	if th, isThread := asGuildThread(targetCh); isThread {
		if th == nil {
			return false
		}

		parentID := th.ParentID()
		if parentID == nil || *parentID == 0 {
			return false
		}

		parent, err := d.fetchChannel(ctx, *parentID)
		if err != nil {
			return false
		}

		parentGuildCh, ok := parent.(discord.GuildChannel)
		if !ok || parentGuildCh.GuildID() != targetCh.GuildID() {
			return false
		}

		permCh = parentGuildCh
		required = discord.PermissionViewChannel | discord.PermissionSendMessagesInThreads
		if th.ThreadMetadata.Locked {
			required |= discord.PermissionManageThreads
		}

		if th.Type() == discord.ChannelTypeGuildPrivateThread {
			privateThread = th
		}
	}

	member, ok := d.fetchMember(ctx, targetCh.GuildID(), userID)
	if !ok {
		return false
	}

	perms := d.client.Caches.MemberPermissionsInChannel(permCh, member)
	if !perms.Has(required) {
		return false
	}

	if privateThread != nil && !perms.Has(discord.PermissionManageThreads) {
		return d.isThreadMember(ctx, privateThread.ID(), userID)
	}

	return true
}

func (d *DiscordSender) ChannelNSFW(ctx context.Context, channelID snowflake.ID) bool {
	if d.client == nil || channelID == 0 {
		return false
	}

	ctx, cancel := d.linkCtx(ctx)
	defer cancel()

	ch, err := d.fetchChannel(ctx, channelID)
	if err != nil {
		return false
	}

	if th, isThread := asGuildThread(ch); isThread {
		if th == nil {
			return false
		}

		parentID := th.ParentID()
		if parentID == nil || *parentID == 0 {
			return false
		}

		parent, err := d.fetchChannel(ctx, *parentID)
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

func (d *DiscordSender) fetchChannel(ctx context.Context, channelID snowflake.ID) (discord.Channel, error) {
	if d.client == nil {
		return nil, errors.New("missing discord client")
	}

	if d.client.Caches != nil {
		if ch, ok := d.client.Caches.Channel(channelID); ok {
			return ch, nil
		}
	}

	if d.client.Rest == nil {
		return nil, errors.New("missing discord rest client")
	}

	ctx = d.callCtx(ctx)

	var channel discord.Channel
	err := d.retry(ctx, func() error {
		var err error
		channel, err = d.client.Rest.GetChannel(channelID, rest.WithCtx(ctx))

		return err
	})
	if err != nil {
		return nil, err
	}

	return channel, nil
}

func (d *DiscordSender) fetchMember(ctx context.Context, guildID, userID snowflake.ID) (discord.Member, bool) {
	if d.client == nil || d.client.Rest == nil {
		return discord.Member{}, false
	}

	ctx = d.callCtx(ctx)

	var fetched *discord.Member
	err := d.retry(ctx, func() error {
		var err error
		fetched, err = d.client.Rest.GetMember(guildID, userID, rest.WithCtx(ctx))

		return err
	})
	if err != nil || fetched == nil {
		return discord.Member{}, false
	}

	// Discord omits guild_id from GET /guilds/{id}/members/{user}.
	member := *fetched
	if member.GuildID == 0 {
		member.GuildID = guildID
	}

	if member.User.ID == 0 {
		member.User.ID = userID
	}

	return member, true
}

func (d *DiscordSender) isThreadMember(ctx context.Context, threadID, userID snowflake.ID) bool {
	if d.client == nil {
		return false
	}

	if d.client.Caches != nil {
		if _, ok := d.client.Caches.ThreadMember(threadID, userID); ok {
			return true
		}
	}

	if d.client.Rest == nil {
		return false
	}

	ctx = d.callCtx(ctx)
	err := d.retry(ctx, func() error {
		_, err := d.client.Rest.GetThreadMember(threadID, userID, false, rest.WithCtx(ctx))

		return err
	})

	return err == nil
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

func (d *DiscordSender) Expire(message *discord.Message, after ...time.Duration) {
	if message == nil {
		return
	}

	wait := 15 * time.Second
	if len(after) > 0 {
		wait = after[0]
	}

	go func() {
		timer := time.NewTimer(wait)
		defer timer.Stop()

		select {
		case <-d.baseCtx().Done():
			return
		case <-timer.C:
		}

		if err := d.DeleteMessage(d.baseCtx(), message.ChannelID, message.ID); err != nil {
			d.log.With(
				"channel_id", message.ChannelID,
				"message_id", message.ID,
				"error", err,
			).Warn("failed to expire message")
		}
	}()
}

// channelPerms reports whether the bot has the given permissions in a
// channel. If the lookup fails it returns true along with the error, so
// the caller can still try to send.
func (d *DiscordSender) channelPerms(channelID snowflake.ID, permissions discord.Permissions) (bool, error) {
	if d.client == nil || d.client.Caches == nil {
		return true, errors.New("discord cache is unavailable")
	}

	ch, ok := d.client.Caches.Channel(channelID)
	if !ok {
		return true, fmt.Errorf("channel %v is not cached", channelID)
	}

	permCh := ch
	if th, isThread := asGuildThread(ch); isThread {
		if th == nil || th.ParentID() == nil || *th.ParentID() == 0 {
			return true, fmt.Errorf("thread %v has no parent", channelID)
		}

		parentCh, ok := d.client.Caches.Channel(*th.ParentID())
		if !ok {
			return true, fmt.Errorf("parent channel %v for thread %v is not cached", *th.ParentID(), channelID)
		}

		permCh = parentCh
		if permissions.Has(discord.PermissionSendMessages) {
			permissions = (permissions &^ discord.PermissionSendMessages) | discord.PermissionSendMessagesInThreads
		}
	}

	selfID := d.client.ID()
	if selfID == 0 {
		selfID = d.client.ApplicationID
	}

	member, ok := d.client.Caches.Member(permCh.GuildID(), selfID)
	if !ok {
		return true, fmt.Errorf("bot member in guild %v is not cached", permCh.GuildID())
	}

	return d.client.Caches.MemberPermissionsInChannel(permCh, member).Has(permissions), nil
}

func (d *DiscordSender) checkRest() error {
	if d.client == nil {
		return errors.New("missing discord client")
	}

	if d.client.Rest == nil {
		return errors.New("missing discord rest client")
	}

	return nil
}

func (d *DiscordSender) linkCtx(ctx context.Context) (context.Context, func()) {
	base := d.baseCtx()
	if ctx == nil {
		return base, func() {}
	}

	if d.ctx == nil || base.Done() == nil || ctx == base {
		return ctx, func() {}
	}

	linked, cancel := context.WithCancel(ctx)
	if base.Err() != nil {
		cancel()

		return linked, func() {}
	}

	stop := context.AfterFunc(base, cancel)

	return linked, func() {
		stop()
		cancel()
	}
}

func (d *DiscordSender) callCtx(ctx context.Context) context.Context {
	if ctx != nil {
		return ctx
	}

	return d.baseCtx()
}

func (d *DiscordSender) baseCtx() context.Context {
	if d.ctx != nil {
		return d.ctx
	}

	return context.Background()
}

// retry repeats Discord's 5xx errors, which often pass on a second try.
// DisGo itself only retries rate limits.
func (d *DiscordSender) retry(ctx context.Context, do func() error) error {
	ctx = d.callCtx(ctx)
	baseCtx := d.baseCtx()
	backoff := d.backoff

	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}

		if err := baseCtx.Err(); err != nil {
			return err
		}

		err := do()
		if err == nil || attempt >= d.retries || !isServerError(err) {
			return err
		}

		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()

			return ctx.Err()
		case <-baseCtx.Done():
			timer.Stop()

			return baseCtx.Err()
		case <-timer.C:
		}

		backoff *= 2
	}
}

// A failed attempt may have read files partway, and a retry would upload
// only what's left.
func rewind(files []*discord.File) {
	for _, f := range files {
		if f == nil {
			continue
		}

		if s, ok := f.Reader.(io.Seeker); ok {
			_, _ = s.Seek(0, io.SeekStart)
		}
	}
}

func isServerError(err error) bool {
	return statusCode(err) >= http.StatusInternalServerError
}

// statusCode is the HTTP status of a Discord error, or 0 for other errors.
func statusCode(err error) int {
	var restErr *rest.Error
	if !errors.As(err, &restErr) || restErr == nil || restErr.Response == nil {
		return 0
	}

	return restErr.Response.StatusCode
}
