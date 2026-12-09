package cache

import (
	"fmt"
	"time"
)

const (
	embedCacheTTL        = 15 * time.Minute
	embedCacheMaxEntries = 10_000
)

type EmbedCache struct {
	cache *TTL[string, *CachedPost]
}

// MessageInfo is a message/channel ID pair.
type MessageInfo struct {
	MessageID string
	ChannelID string
	ArtworkID string
}

// CachedPost holds the author and bot-sent replies for a message so reaction
// handlers can delete a post or its whole gallery.
type CachedPost struct {
	AuthorID string
	IsParent bool
	Children []*MessageInfo
}

func (ec *EmbedCache) makeKey(channelID, messageID string) string {
	return fmt.Sprintf("channel:%v:message:%v", channelID, messageID)
}

func (ec *EmbedCache) Get(channelID, messageID string) (*CachedPost, bool) {
	return ec.cache.Get(ec.makeKey(channelID, messageID))
}

func (ec *EmbedCache) Set(userID, channelID, messageID string, isParent bool, children ...*MessageInfo) {
	ec.cache.Set(ec.makeKey(channelID, messageID), &CachedPost{
		AuthorID: userID,
		IsParent: isParent,
		Children: children,
	})
}

func (ec *EmbedCache) Remove(channelID, messageID string) bool {
	return ec.cache.Delete(ec.makeKey(channelID, messageID))
}

func (ec *EmbedCache) Take(channelID, messageID string) (*CachedPost, bool) {
	return ec.cache.Take(ec.makeKey(channelID, messageID))
}

func (ec *EmbedCache) TakeForAuthor(channelID, messageID, authorID string) (*CachedPost, bool) {
	return ec.cache.TakeIf(ec.makeKey(channelID, messageID), func(post *CachedPost) bool {
		return post != nil && post.AuthorID == authorID
	})
}

func NewEmbedCache() *EmbedCache {
	return &EmbedCache{
		cache: NewTTL[string, *CachedPost](embedCacheTTL, embedCacheMaxEntries),
	}
}
