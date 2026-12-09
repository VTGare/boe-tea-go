// Package sender does all the Discord writes for posting artwork, so the
// pipeline can be tested without Discord.
package sender

import (
	"context"
	"errors"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// ErrSkipped means a send was skipped because the bot lacks channel
// permissions. It isn't a failure: drop the message and move on.
var ErrSkipped = errors.New("sender: skipped, missing permissions")

// SendPermissions is the permission set for posting artwork.
const SendPermissions = discord.PermissionViewChannel | discord.PermissionSendMessages | discord.PermissionEmbedLinks

type Sender interface {
	// SendComplex sends a message, skipping with ErrSkipped when the
	// bot lacks the required permissions.
	SendComplex(ctx context.Context, channelID snowflake.ID, message discord.MessageCreate) (*discord.Message, error)

	// DeleteMessage deletes a message, e.g. a repost in strict mode.
	DeleteMessage(ctx context.Context, channelID, messageID snowflake.ID) error

	// AddReaction adds a bookmark reaction to a message.
	AddReaction(ctx context.Context, channelID, messageID snowflake.ID, emoji string) error

	// ChannelGuildID resolves which guild a channel belongs to.
	ChannelGuildID(ctx context.Context, channelID snowflake.ID) (snowflake.ID, error)

	// IsMember reports whether a user is in a guild.
	IsMember(ctx context.Context, guildID, userID snowflake.ID) (bool, error)

	// HasChannelPerms reports whether the bot holds permissions in a
	// channel.
	HasChannelPerms(ctx context.Context, guildID, channelID snowflake.ID, permissions discord.Permissions) (bool, error)

	// CanMemberPost reports whether a user can view and post in a channel.
	CanMemberPost(ctx context.Context, channelID, userID snowflake.ID) bool

	// ChannelNSFW reports whether a channel is marked NSFW.
	ChannelNSFW(ctx context.Context, channelID snowflake.ID) bool

	// Expire schedules a message for deletion after the given
	// duration, defaulting to 15 seconds.
	Expire(message *discord.Message, after ...time.Duration)
}
