package store

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/VTGare/boe-tea-go/internal/cache"
)

const (
	defaultCacheTTL       = 30 * time.Minute
	defaultGuildCacheSize = 50_000
	defaultUserCacheSize  = 50_000
	defaultArtCacheSize   = 25_000
	genStripes            = 1024
)

type cacheStripe struct {
	mu  sync.Mutex
	gen atomic.Uint64
}

type StatefulStore struct {
	Store
	guilds     *cache.TTL[string, *Guild]
	users      *cache.TTL[string, *User]
	artworks   *cache.TTL[int, *Artwork]
	sourceKeys *cache.TTL[string, int]

	// Striped locks and generations prevent a slow read miss from caching
	// stale data after a concurrent write.
	stripes [genStripes]cacheStripe

	// artGen advances on every bookmark change so lookups without an ID
	// cannot cache stale favourite counts.
	artGen atomic.Uint64
}

func NewStatefulStore(s Store) Store {
	return &StatefulStore{
		Store:      s,
		guilds:     cache.NewTTL[string, *Guild](defaultCacheTTL, defaultGuildCacheSize),
		users:      cache.NewTTL[string, *User](defaultCacheTTL, defaultUserCacheSize),
		artworks:   cache.NewTTL[int, *Artwork](defaultCacheTTL, defaultArtCacheSize),
		sourceKeys: cache.NewTTL[string, int](defaultCacheTTL, defaultArtCacheSize),
	}
}

func (s *StatefulStore) stripe(kind byte, key string) *cacheStripe {
	var h uint32 = 2166136261
	h ^= uint32(kind)
	h *= 16777619

	for i := range len(key) {
		h ^= uint32(key[i])
		h *= 16777619
	}

	return &s.stripes[h&(genStripes-1)]
}

func (s *StatefulStore) artworkStripe(id int) *cacheStripe {
	var h uint32 = 2166136261
	h ^= 'a'
	h *= 16777619

	u := uint64(id)
	for range 8 {
		h ^= uint32(byte(u))
		h *= 16777619
		u >>= 8
	}

	return &s.stripes[h&(genStripes-1)]
}

func setIfFresh(st *cacheStripe, genBefore uint64, fn func()) {
	st.mu.Lock()
	if st.gen.Load() == genBefore {
		fn()
	}
	st.mu.Unlock()
}

func bumpAndApply(st *cacheStripe, fn func()) {
	st.mu.Lock()
	st.gen.Add(1)
	fn()
	st.mu.Unlock()
}

func cloneGuild(g *Guild) *Guild {
	if g == nil {
		return nil
	}

	c := *g
	c.ArtChannels = slices.Clone(g.ArtChannels)
	c.DisabledProviders = slices.Clone(g.DisabledProviders)

	return &c
}

func cloneArtwork(a *Artwork) *Artwork {
	if a == nil {
		return nil
	}

	c := *a
	c.Images = slices.Clone(a.Images)

	return &c
}

func cloneUser(u *User) *User {
	if u == nil {
		return nil
	}

	c := *u
	if u.Groups != nil {
		c.Groups = make([]*Group, len(u.Groups))
		for i, g := range u.Groups {
			if g == nil {
				continue
			}

			gc := *g
			gc.Children = slices.Clone(g.Children)
			c.Groups[i] = &gc
		}
	}

	return &c
}

func cacheGet[K comparable, E any](c *cache.TTL[K, *E], key K, clone func(*E) *E) (*E, bool) {
	v, ok := c.Get(key)
	if !ok || v == nil {
		return nil, false
	}

	return clone(v), true
}

func getOrFill[K comparable, E any](st *cacheStripe, c *cache.TTL[K, *E], key K, clone func(*E) *E, fill func() (*E, error)) (*E, error) {
	if v, ok := cacheGet(c, key, clone); ok {
		return v, nil
	}

	genBefore := st.gen.Load()

	v, err := fill()
	if err != nil {
		return nil, err
	}

	if v != nil {
		setIfFresh(st, genBefore, func() {
			c.Set(key, clone(v))
		})
	}

	return v, nil
}

// writeThrough always invalidates instead of populating the cache, so
// concurrent writes cannot install stale values out of order and writes that
// fail after committing cannot leave stale data cached.
func writeThrough[K comparable, E any](st *cacheStripe, c *cache.TTL[K, *E], key K, write func() (*E, error)) (*E, error) {
	v, err := write()

	bumpAndApply(st, func() {
		c.Delete(key)
	})

	if err != nil {
		return nil, err
	}

	return v, nil
}

func (s *StatefulStore) Guild(ctx context.Context, guildID string) (*Guild, error) {
	return getOrFill(s.stripe('g', guildID), s.guilds, guildID, cloneGuild, func() (*Guild, error) {
		return s.Store.Guild(ctx, guildID)
	})
}

func (s *StatefulStore) CreateGuild(ctx context.Context, guildID string) (*Guild, error) {
	return writeThrough(s.stripe('g', guildID), s.guilds, guildID, func() (*Guild, error) {
		return s.Store.CreateGuild(ctx, guildID)
	})
}

func (s *StatefulStore) UpdateGuild(ctx context.Context, guild *Guild) (*Guild, error) {
	if guild == nil {
		return s.Store.UpdateGuild(ctx, guild)
	}

	return writeThrough(s.stripe('g', guild.ID), s.guilds, guild.ID, func() (*Guild, error) {
		return s.Store.UpdateGuild(ctx, guild)
	})
}

func (s *StatefulStore) AddArtChannels(ctx context.Context, guildID string, channels []string) (*Guild, error) {
	return writeThrough(s.stripe('g', guildID), s.guilds, guildID, func() (*Guild, error) {
		return s.Store.AddArtChannels(ctx, guildID, channels)
	})
}

func (s *StatefulStore) DeleteArtChannels(ctx context.Context, guildID string, channels []string) (*Guild, error) {
	return writeThrough(s.stripe('g', guildID), s.guilds, guildID, func() (*Guild, error) {
		return s.Store.DeleteArtChannels(ctx, guildID, channels)
	})
}

func (s *StatefulStore) User(ctx context.Context, userID string) (*User, error) {
	return getOrFill(s.stripe('u', userID), s.users, userID, cloneUser, func() (*User, error) {
		return s.Store.User(ctx, userID)
	})
}

func (s *StatefulStore) CreateUser(ctx context.Context, userID string) (*User, error) {
	return writeThrough(s.stripe('u', userID), s.users, userID, func() (*User, error) {
		return s.Store.CreateUser(ctx, userID)
	})
}

func (s *StatefulStore) UpdateUser(ctx context.Context, user *User) (*User, error) {
	if user == nil {
		return s.Store.UpdateUser(ctx, user)
	}

	return writeThrough(s.stripe('u', user.ID), s.users, user.ID, func() (*User, error) {
		return s.Store.UpdateUser(ctx, user)
	})
}

func (s *StatefulStore) CreateCrosspostGroup(ctx context.Context, userID string, group *Group) (*User, error) {
	return writeThrough(s.stripe('u', userID), s.users, userID, func() (*User, error) {
		return s.Store.CreateCrosspostGroup(ctx, userID, group)
	})
}

func (s *StatefulStore) CreateCrosspostPair(ctx context.Context, userID string, pair *Group) (*User, error) {
	return writeThrough(s.stripe('u', userID), s.users, userID, func() (*User, error) {
		return s.Store.CreateCrosspostPair(ctx, userID, pair)
	})
}

func (s *StatefulStore) DeleteCrosspostGroup(ctx context.Context, userID, group string) (*User, error) {
	return writeThrough(s.stripe('u', userID), s.users, userID, func() (*User, error) {
		return s.Store.DeleteCrosspostGroup(ctx, userID, group)
	})
}

func (s *StatefulStore) EditCrosspostParent(ctx context.Context, userID, group, parent string) (*User, error) {
	return writeThrough(s.stripe('u', userID), s.users, userID, func() (*User, error) {
		return s.Store.EditCrosspostParent(ctx, userID, group, parent)
	})
}

func (s *StatefulStore) RenameCrosspostGroup(ctx context.Context, userID, name, newName string) (*User, error) {
	return writeThrough(s.stripe('u', userID), s.users, userID, func() (*User, error) {
		return s.Store.RenameCrosspostGroup(ctx, userID, name, newName)
	})
}

func (s *StatefulStore) AddCrosspostChannel(ctx context.Context, userID, group, child string) (*User, error) {
	return writeThrough(s.stripe('u', userID), s.users, userID, func() (*User, error) {
		return s.Store.AddCrosspostChannel(ctx, userID, group, child)
	})
}

func (s *StatefulStore) DeleteCrosspostChannel(ctx context.Context, userID, group, child string) (*User, error) {
	return writeThrough(s.stripe('u', userID), s.users, userID, func() (*User, error) {
		return s.Store.DeleteCrosspostChannel(ctx, userID, group, child)
	})
}

func (s *StatefulStore) Artwork(ctx context.Context, id int, url string) (*Artwork, error) {
	if id != 0 {
		if artwork, ok := cacheGet(s.artworks, id, cloneArtwork); ok {
			if url != "" && artwork.URL != url {
				return nil, ErrArtworkNotFound
			}

			return artwork, nil
		}
	}

	var (
		genBefore    uint64
		artGenBefore uint64
	)

	if id != 0 {
		genBefore = s.artworkStripe(id).gen.Load()
	} else {
		artGenBefore = s.artGen.Load()
	}

	artwork, err := s.Store.Artwork(ctx, id, url)
	if err != nil {
		return nil, err
	}

	if artwork != nil {
		if id != 0 {
			s.cacheArtworkIfFresh(artwork, genBefore)
		} else {
			s.cacheArtworkIfArtGenFresh(artwork, artGenBefore)
		}
	}

	return artwork, nil
}

func (s *StatefulStore) ArtworkByKey(ctx context.Context, key string) (*Artwork, error) {
	if key != "" {
		if id, ok := s.sourceKeys.Get(key); ok {
			if artwork, ok := cacheGet(s.artworks, id, cloneArtwork); ok {
				return artwork, nil
			}
		}
	}

	artGenBefore := s.artGen.Load()

	artwork, err := s.Store.ArtworkByKey(ctx, key)
	if err != nil {
		return nil, err
	}

	if artwork != nil {
		s.cacheArtworkIfArtGenFresh(artwork, artGenBefore)
	}

	return artwork, nil
}

func (s *StatefulStore) CreateArtwork(ctx context.Context, a *Artwork) (*Artwork, error) {
	artGenBefore := s.artGen.Load()

	artwork, err := s.Store.CreateArtwork(ctx, a)
	if err != nil {
		return nil, err
	}

	if artwork != nil {
		st := s.artworkStripe(artwork.ID)
		st.mu.Lock()
		st.gen.Add(1)

		if s.artGen.Load() == artGenBefore {
			s.artworks.Set(artwork.ID, cloneArtwork(artwork))
		} else {
			s.artworks.Delete(artwork.ID)
		}

		if artwork.SourceKey != "" {
			s.sourceKeys.Set(artwork.SourceKey, artwork.ID)
		}
		st.mu.Unlock()
	}

	return artwork, nil
}

func (s *StatefulStore) AddBookmark(ctx context.Context, fav *Bookmark) (bool, error) {
	won, err := s.Store.AddBookmark(ctx, fav)
	if err != nil {
		if fav != nil && fav.ArtworkID > 0 {
			s.invalidateArtwork(fav.ArtworkID)
		}

		return won, err
	}

	if won && fav != nil && fav.ArtworkID > 0 {
		s.invalidateArtwork(fav.ArtworkID)
	}

	return won, nil
}

func (s *StatefulStore) DeleteBookmark(ctx context.Context, fav *Bookmark) (bool, error) {
	deleted, err := s.Store.DeleteBookmark(ctx, fav)
	if err != nil {
		if fav != nil && fav.ArtworkID > 0 {
			s.invalidateArtwork(fav.ArtworkID)
		}

		return deleted, err
	}

	if deleted && fav != nil && fav.ArtworkID > 0 {
		s.invalidateArtwork(fav.ArtworkID)
	}

	return deleted, nil
}

func (s *StatefulStore) cacheArtworkIfFresh(artwork *Artwork, genBefore uint64) {
	st := s.artworkStripe(artwork.ID)
	st.mu.Lock()
	if st.gen.Load() == genBefore {
		s.artworks.Set(artwork.ID, cloneArtwork(artwork))
	}

	if artwork.SourceKey != "" {
		s.sourceKeys.Set(artwork.SourceKey, artwork.ID)
	}
	st.mu.Unlock()
}

func (s *StatefulStore) cacheArtworkIfArtGenFresh(artwork *Artwork, artGenBefore uint64) {
	st := s.artworkStripe(artwork.ID)
	st.mu.Lock()
	if s.artGen.Load() == artGenBefore {
		s.artworks.Set(artwork.ID, cloneArtwork(artwork))
	}

	if artwork.SourceKey != "" {
		s.sourceKeys.Set(artwork.SourceKey, artwork.ID)
	}
	st.mu.Unlock()
}

func (s *StatefulStore) invalidateArtwork(id int) {
	st := s.artworkStripe(id)
	st.mu.Lock()
	st.gen.Add(1)
	s.artGen.Add(1)
	s.artworks.Delete(id)
	st.mu.Unlock()
}

func isPureIDFilter(filter ArtworkFilter) bool {
	return len(filter.IDs) > 0 &&
		filter.Time == 0 &&
		filter.Query == "" &&
		filter.Author == "" &&
		filter.Title == "" &&
		filter.URL == ""
}

func (s *StatefulStore) SearchArtworks(ctx context.Context, filter ArtworkFilter, opts ...ArtworkSearchOptions) ([]*Artwork, error) {
	if !isPureIDFilter(filter) {
		return s.Store.SearchArtworks(ctx, filter, opts...)
	}

	opt := DefaultSearchOptions()
	if len(opts) != 0 {
		opt = opts[0]
	}

	if opt.Limit < 0 || opt.Skip < 0 {
		return s.Store.SearchArtworks(ctx, filter, opts...)
	}

	if opt.Limit == 0 {
		return make([]*Artwork, 0), nil
	}

	var (
		seen     = make(map[int]struct{}, len(filter.IDs))
		artworks = make([]*Artwork, 0, len(filter.IDs))
		missing  = make([]int, 0, len(filter.IDs))
	)

	for _, id := range filter.IDs {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		if artwork, ok := cacheGet(s.artworks, id, cloneArtwork); ok {
			artworks = append(artworks, artwork)

			continue
		}

		missing = append(missing, id)
	}

	if len(missing) != 0 {
		gens := make(map[int]uint64, len(missing))
		for _, id := range missing {
			gens[id] = s.artworkStripe(id).gen.Load()
		}

		fresh, err := s.Store.SearchArtworks(ctx, ArtworkFilter{IDs: missing}, ArtworkSearchOptions{
			Limit: int64(len(missing)),
			Skip:  0,
			Order: opt.Order,
			Sort:  opt.Sort,
		})
		if err != nil {
			return nil, err
		}

		for _, artwork := range fresh {
			if artwork == nil {
				continue
			}

			s.cacheArtworkIfFresh(artwork, gens[artwork.ID])
			artworks = append(artworks, cloneArtwork(artwork))
		}
	}

	sortArtworks(artworks, opt)

	if opt.Skip > 0 {
		if opt.Skip >= int64(len(artworks)) {
			return make([]*Artwork, 0), nil
		}

		artworks = artworks[opt.Skip:]
	}

	if opt.Limit > 0 && int64(len(artworks)) > opt.Limit {
		artworks = artworks[:opt.Limit]
	}

	return artworks, nil
}

func sortArtworks(artworks []*Artwork, opt ArtworkSearchOptions) {
	slices.SortFunc(artworks, func(a, b *Artwork) int {
		var diff int
		switch opt.Sort {
		case ByPopularity:
			diff = cmp.Compare(a.Favorites, b.Favorites)
		default:
			diff = a.CreatedAt.Compare(b.CreatedAt)
		}

		if diff == 0 {
			diff = cmp.Compare(a.ID, b.ID)
		}

		if opt.Order == Ascending {
			return diff
		}

		return -diff
	})
}
