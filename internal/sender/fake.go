package sender

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"
)

// SentComplex records one SendComplex call.
type SentComplex struct {
	ChannelID snowflake.ID
	Message   discord.MessageCreate
	Sent      *discord.Message
}

// DeletedMessage records one DeleteMessage call.
type DeletedMessage struct {
	ChannelID snowflake.ID
	MessageID snowflake.ID
}

// AddedReaction records one AddReaction call.
type AddedReaction struct {
	ChannelID snowflake.ID
	MessageID snowflake.ID
	Emoji     string
}

// MemberKey identifies one guild membership.
type MemberKey struct {
	GuildID snowflake.ID
	UserID  snowflake.ID
}

// ChannelMemberKey identifies one user's access to a channel.
type ChannelMemberKey struct {
	ChannelID snowflake.ID
	UserID    snowflake.ID
}

var _ Sender = (*FakeSender)(nil)

// FakeSender is a Sender for tests. It records every call and answers
// lookups from its fields. Create it with NewFake so permission checks
// pass by default.
type FakeSender struct {
	mu sync.Mutex

	Complex   []SentComplex
	Deleted   []DeletedMessage
	Reactions []AddedReaction
	Expired   []*discord.Message

	ChannelPerms    bool
	ChannelPermsErr error
	DeniedPerms     discord.Permissions

	// ChannelGuilds answers ChannelGuildID lookups. Missing channels
	// report an error unless ChannelErr is set.
	ChannelGuilds map[snowflake.ID]snowflake.ID
	ChannelErr    error

	// Members answers IsMember lookups. Absent keys report non-members.
	Members   map[MemberKey]bool
	MemberErr error

	// DeniedPost blocks CanMemberPost for specific (channel, user) pairs.
	DeniedPost map[ChannelMemberKey]bool

	// NSFWChannels marks channels as NSFW for ChannelNSFW lookups.
	NSFWChannels map[snowflake.ID]bool

	SendErr        error
	DeleteErr      error
	DeleteErrByMsg map[snowflake.ID]error
	ReactErr       error
	ReactErrByMsg  map[snowflake.ID]error

	// Skip makes every send return ErrSkipped, as if the bot lacked
	// permissions.
	Skip bool

	counter int
}

// NewFake returns a FakeSender that allows every permission check.
func NewFake() *FakeSender {
	return &FakeSender{
		ChannelPerms: true,
	}
}

// Sent messages get IDs 1, 2, 3 and so on.
func (f *FakeSender) nextMessage(channelID snowflake.ID) *discord.Message {
	f.counter++

	return &discord.Message{
		ID:        snowflake.ID(f.counter),
		ChannelID: channelID,
	}
}

func (f *FakeSender) SendComplex(_ context.Context, channelID snowflake.ID, message discord.MessageCreate) (*discord.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.SendErr != nil {
		return nil, f.SendErr
	}

	if f.Skip {
		return nil, ErrSkipped
	}

	f.Complex = append(f.Complex, SentComplex{
		ChannelID: channelID,
		Message:   message,
		Sent:      f.nextMessage(channelID),
	})

	return f.Complex[len(f.Complex)-1].Sent, nil
}

func (f *FakeSender) DeleteMessage(_ context.Context, channelID, messageID snowflake.ID) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.Deleted = append(f.Deleted, DeletedMessage{
		ChannelID: channelID,
		MessageID: messageID,
	})

	if err, ok := f.DeleteErrByMsg[messageID]; ok {
		return err
	}

	return f.DeleteErr
}

func (f *FakeSender) AddReaction(_ context.Context, channelID, messageID snowflake.ID, emoji string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.Reactions = append(f.Reactions, AddedReaction{
		ChannelID: channelID,
		MessageID: messageID,
		Emoji:     emoji,
	})

	if err, ok := f.ReactErrByMsg[messageID]; ok {
		return err
	}

	return f.ReactErr
}

func (f *FakeSender) HasChannelPerms(_ context.Context, _, _ snowflake.ID, perms discord.Permissions) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.ChannelPermsErr != nil {
		return f.ChannelPerms, f.ChannelPermsErr
	}

	if !f.ChannelPerms {
		return false, nil
	}

	return perms&f.DeniedPerms == 0, nil
}

func (f *FakeSender) ChannelGuildID(_ context.Context, channelID snowflake.ID) (snowflake.ID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.ChannelErr != nil {
		return 0, f.ChannelErr
	}

	guildID, ok := f.ChannelGuilds[channelID]
	if !ok {
		return 0, fmt.Errorf("sender: unknown test channel %v", channelID)
	}

	return guildID, nil
}

func (f *FakeSender) IsMember(_ context.Context, guildID, userID snowflake.ID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.MemberErr != nil {
		return false, f.MemberErr
	}

	return f.Members[MemberKey{GuildID: guildID, UserID: userID}], nil
}

func (f *FakeSender) CanMemberPost(_ context.Context, channelID, userID snowflake.ID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.DeniedPost[ChannelMemberKey{ChannelID: channelID, UserID: userID}] {
		return false
	}

	if f.ChannelErr != nil || f.MemberErr != nil {
		return false
	}

	if f.ChannelGuilds != nil {
		guildID, ok := f.ChannelGuilds[channelID]
		if !ok {
			return false
		}

		if f.Members != nil {
			return f.Members[MemberKey{GuildID: guildID, UserID: userID}]
		}
	}

	return true
}

func (f *FakeSender) ChannelNSFW(_ context.Context, channelID snowflake.ID) bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.NSFWChannels[channelID]
}

func (f *FakeSender) Expire(message *discord.Message, _ ...time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.Expired = append(f.Expired, message)
}

// ReactionsAdded returns a copy of the recorded AddReaction calls.
func (f *FakeSender) ReactionsAdded() []AddedReaction {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]AddedReaction(nil), f.Reactions...)
}

// ComplexSent returns a copy of the recorded SendComplex calls.
func (f *FakeSender) ComplexSent() []SentComplex {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]SentComplex(nil), f.Complex...)
}
