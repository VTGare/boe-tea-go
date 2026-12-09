package bluesky

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/store"
)

const (
	defaultBaseURL = "https://public.api.bsky.app"
	httpTimeout    = 15 * time.Second
)

type Bluesky struct {
	regex   *regexp.Regexp
	client  *http.Client
	baseURL string
}

type Response struct {
	Thread struct {
		Post *Post `json:"post"`
	} `json:"thread"`
}

type Post struct {
	URI    string `json:"uri,omitempty"`
	Author struct {
		DID         string    `json:"did,omitempty"`
		Handle      string    `json:"handle,omitempty"`
		DisplayName string    `json:"displayName,omitempty"`
		Avatar      string    `json:"avatar,omitempty"`
		CreatedAt   time.Time `json:"createdAt,omitempty"`
	} `json:"author,omitempty"`
	Embed  Embed `json:"embed,omitempty"`
	Record struct {
		Facets []struct {
			Features []struct {
				Type string `json:"$type,omitempty"`
				Tag  string `json:"tag,omitempty"`
			} `json:"features,omitempty"`
		} `json:"facets,omitempty"`
		Text      string    `json:"text,omitempty"`
		CreatedAt time.Time `json:"createdAt,omitempty"`
	} `json:"record,omitempty"`

	ReplyCount  int       `json:"replyCount,omitempty"`
	RepostCount int       `json:"repostCount,omitempty"`
	LikeCount   int       `json:"likeCount,omitempty"`
	IndexedAt   time.Time `json:"indexedAt,omitempty"`
}

type Embed struct {
	Type      EmbedType `json:"$type,omitempty"`
	Playlist  string    `json:"playlist,omitempty"`
	Thumbnail string    `json:"thumbnail,omitempty"`
	Images    []struct {
		Thumb    string `json:"thumb,omitempty"`
		Fullsize string `json:"fullsize,omitempty"`
	} `json:"images,omitempty"`
	Media *Embed `json:"media,omitempty"`
}

type EmbedType string

const (
	EmbedTypeVideo           EmbedType = "app.bsky.embed.video#view"
	EmbedTypeImage           EmbedType = "app.bsky.embed.images#view"
	EmbedTypeRecordWithMedia EmbedType = "app.bsky.embed.recordWithMedia#view"
)

type Artwork struct {
	id  string
	url string

	AuthorHandle      string
	AuthorDisplayName string
	Text              string
	Tags              []string
	Images            []string

	Likes       int
	Reposts     int
	Replies     int
	AIGenerated bool
	CreatedAt   time.Time
}

func New() *Bluesky {
	return &Bluesky{
		// Handles and DIDs (including did:web host:port using %3A) never contain
		// query, fragment, whitespace, or path characters.
		regex:   regexp.MustCompile(`(?i)^https://(?:www\.)?bsky\.app/profile/([A-Za-z0-9](?:[A-Za-z0-9._:-]|%3A)*)/post/([A-Za-z0-9_-]+)(?:[/?#]|$)`),
		client:  &http.Client{Timeout: httpTimeout},
		baseURL: defaultBaseURL,
	}
}

func (*Bluesky) Info() artworks.Info {
	return artworks.Info{Key: "bluesky", Label: "Bluesky"}
}

func splitID(id string) (string, string, bool) {
	idx := strings.LastIndex(id, ":")
	if idx <= 0 || idx == len(id)-1 {
		return "", "", false
	}

	return id[:idx], id[idx+1:], true
}

func (b *Bluesky) threadURL(did, key string) string {
	base := b.baseURL
	if base == "" {
		base = defaultBaseURL
	}

	params := make(url.Values, 2)
	params.Set("uri", fmt.Sprintf("at://%s/app.bsky.feed.post/%s", did, key))
	params.Set("depth", "0")

	return base + "/xrpc/app.bsky.feed.getPostThread?" + params.Encode()
}

func (b *Bluesky) Find(ctx context.Context, id string) (artworks.Artwork, error) {
	return artworks.WrapError(b, func() (artworks.Artwork, error) {
		did, key, ok := splitID(id)
		if !ok {
			return nil, artworks.ErrArtworkNotFound
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.threadURL(did, key), nil)
		if err != nil {
			return nil, fmt.Errorf("http request: %w", err)
		}

		resp, err := b.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("http get: %w", err)
		}
		defer resp.Body.Close()

		switch resp.StatusCode {
		case http.StatusOK:
			break
		case http.StatusBadRequest, http.StatusNotFound:
			return nil, artworks.ErrArtworkNotFound
		case http.StatusTooManyRequests:
			return nil, artworks.ErrRateLimited
		default:
			return nil, fmt.Errorf("unexpected response status: %v", resp.Status)
		}

		decoded := &Response{}
		if err := json.NewDecoder(resp.Body).Decode(decoded); err != nil {
			return nil, fmt.Errorf("decode: %w", err)
		}

		if decoded.Thread.Post == nil {
			return nil, artworks.ErrArtworkNotFound
		}

		tags := make([]string, 0)
		for _, facet := range decoded.Thread.Post.Record.Facets {
			for _, feature := range facet.Features {
				if feature.Type != "app.bsky.richtext.facet#tag" {
					continue
				}

				tags = append(tags, feature.Tag)
			}
		}

		images := extractEmbedImages(&decoded.Thread.Post.Embed)

		return &Artwork{
			id:  id,
			url: fmt.Sprintf("https://bsky.app/profile/%v/post/%v", did, key),

			AuthorHandle:      decoded.Thread.Post.Author.Handle,
			AuthorDisplayName: decoded.Thread.Post.Author.DisplayName,

			Tags:   tags,
			Images: images,

			Text:        decoded.Thread.Post.Record.Text,
			Likes:       decoded.Thread.Post.LikeCount,
			Reposts:     decoded.Thread.Post.RepostCount,
			Replies:     decoded.Thread.Post.ReplyCount,
			CreatedAt:   decoded.Thread.Post.Record.CreatedAt,
			AIGenerated: artworks.IsAIGenerated(tags...),
		}, nil
	})
}

func extractEmbedImages(embed *Embed) []string {
	if embed == nil {
		return nil
	}

	switch embed.Type {
	case EmbedTypeVideo:
		if embed.Thumbnail == "" {
			return nil
		}

		return []string{embed.Thumbnail}
	case EmbedTypeImage:
		images := make([]string, 0, len(embed.Images))
		for _, image := range embed.Images {
			if src := cmp.Or(image.Fullsize, image.Thumb); src != "" {
				images = append(images, src)
			}
		}

		return images
	case EmbedTypeRecordWithMedia:
		if embed.Media != nil && embed.Media.Type != EmbedTypeRecordWithMedia {
			return extractEmbedImages(embed.Media)
		}

		return nil
	default:
		return nil
	}
}

func (b *Bluesky) Match(rawURL string) (string, bool) {
	res := b.regex.FindStringSubmatch(rawURL)
	if res == nil || strings.Contains(res[1], "..") {
		return "", false
	}

	actor := strings.ToLower(res[1])
	if rest, ok := strings.CutPrefix(actor, "did%3a"); ok {
		actor = "did:" + rest
	}

	if rest, ok := strings.CutPrefix(actor, "did:plc%3a"); ok {
		actor = "did:plc:" + rest
	} else if rest, ok := strings.CutPrefix(actor, "did:web%3a"); ok {
		actor = "did:web:" + rest
	}

	// Only did:web host:port encoding uses %3A inside the DID itself.
	if rest, ok := strings.CutPrefix(actor, "did:web:"); ok {
		actor = "did:web:" + strings.ReplaceAll(rest, "%3a", "%3A")
	} else if strings.Contains(actor, "%") {
		return "", false
	}

	return actor + ":" + res[2], true
}

func (a *Artwork) Render(_ context.Context) (artworks.Rendered, error) {
	rendered := artworks.Rendered{
		Title:           fmt.Sprintf("%v (%v)", a.AuthorDisplayName, a.AuthorHandle),
		URL:             a.url,
		Timestamp:       a.CreatedAt,
		Description:     artworks.EscapeMarkdown(a.Text),
		Tags:            a.Tags,
		TagLinkTemplate: "[%v](https://bsky.app/hashtag/%v)",
		AIGenerated:     a.AIGenerated,
	}

	if a.Reposts > 0 {
		rendered.Fields = append(rendered.Fields, artworks.RenderedField{
			Name:   "Reposts",
			Value:  strconv.Itoa(a.Reposts),
			Inline: true,
		})
	}

	if a.Likes > 0 {
		rendered.Fields = append(rendered.Fields, artworks.RenderedField{
			Name:   "Likes",
			Value:  strconv.Itoa(a.Likes),
			Inline: true,
		})
	}

	for _, image := range a.Images {
		rendered.Images = append(rendered.Images, artworks.RenderedImage{Preview: image})
	}

	return rendered, nil
}

func (a *Artwork) ID() string {
	return a.id
}

func (a *Artwork) Len() int {
	return len(a.Images)
}

func (a *Artwork) StoreArtwork() *store.Artwork {
	return &store.Artwork{
		Author: a.AuthorHandle,
		Images: a.Images,
		URL:    a.url,
	}
}

func (a *Artwork) URL() string {
	return a.url
}
