package store

import (
	"context"
	"time"
)

type BookmarkStore interface {
	ListBookmarks(ctx context.Context, userID string, filter BookmarkFilter, order Order, opts ...BookmarkListOptions) ([]*Bookmark, error)
	CountBookmarks(ctx context.Context, userID string) (int64, error)
	AddBookmark(ctx context.Context, fav *Bookmark) (bool, error)
	DeleteBookmark(ctx context.Context, fav *Bookmark) (bool, error)
}

type Bookmark struct {
	UserID    string    `json:"user_id,omitempty"`
	ArtworkID int       `json:"artwork_id,omitempty"`
	NSFW      bool      `json:"nsfw,omitempty"`
	CreatedAt time.Time `json:"created_at,omitempty"`
}

type BookmarkListOptions struct {
	Limit int64
	Skip  int64
	Sort  ArtworkSort
	Time  time.Duration
}

type BookmarkFilter int

const (
	BookmarkFilterAll BookmarkFilter = iota
	BookmarkFilterSafe
	BookmarkFilterUnsafe
)
