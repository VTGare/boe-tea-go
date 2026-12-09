package store

import (
	"context"
	"time"
)

type ArtworkStore interface {
	Artwork(ctx context.Context, id int, url string) (*Artwork, error)
	ArtworkByKey(ctx context.Context, key string) (*Artwork, error)
	CreateArtwork(context.Context, *Artwork) (*Artwork, error)
	SearchArtworks(context.Context, ArtworkFilter, ...ArtworkSearchOptions) ([]*Artwork, error)
}

type Artwork struct {
	ID     int    `json:"id"`
	Title  string `json:"title"`
	Author string `json:"author"`
	URL    string `json:"url"`

	// SourceKey identifies the artwork on its provider, e.g. "twitter:123",
	// so the same post is found again after its URL changes.
	SourceKey string    `json:"source_key"`
	Images    []string  `json:"images"`
	Favorites int       `json:"favourites"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Order int

const (
	Descending Order = iota - 1
	_
	Ascending
)

type ArtworkSort int

const (
	ByTime ArtworkSort = iota
	ByPopularity
)

type ArtworkSearchOptions struct {
	Limit int64
	Skip  int64
	Order Order
	Sort  ArtworkSort
}

type ArtworkFilter struct {
	IDs    []int
	Title  string
	Author string
	Query  string
	URL    string
	Time   time.Duration
}

func DefaultSearchOptions() ArtworkSearchOptions {
	return ArtworkSearchOptions{
		Limit: 100,
		Order: Descending,
		Sort:  ByTime,
	}
}
