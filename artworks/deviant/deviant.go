package deviant

import (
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
	defaultBaseURL = "https://backend.deviantart.com"
	httpTimeout    = 15 * time.Second
)

type DeviantArt struct {
	regex   *regexp.Regexp
	client  *http.Client
	baseURL string
}

type Artwork struct {
	Title        string
	Author       *Author
	ImageURL     string
	ThumbnailURL string
	Tags         []string
	Views        int
	Favorites    int
	Comments     int
	AIGenerated  bool
	CreatedAt    time.Time

	id  string
	url string
}

type Author struct {
	Name string
	URL  string
}

type deviantEmbed struct {
	Title        string    `json:"title,omitempty"`
	Category     string    `json:"category,omitempty"`
	URL          string    `json:"url,omitempty"`
	ThumbnailURL string    `json:"thumbnail_url,omitempty"`
	AuthorName   string    `json:"author_name,omitempty"`
	AuthorURL    string    `json:"author_url,omitempty"`
	Safety       string    `json:"safety,omitempty"`
	Pubdate      time.Time `json:"pubdate,omitempty"`
	Community    struct {
		Statistics struct {
			Attributes struct {
				Views     int `json:"views,omitempty"`
				Favorites int `json:"favorites,omitempty"`
				Comments  int `json:"comments,omitempty"`
				Downloads int `json:"downloads,omitempty"`
			} `json:"_attributes,omitempty"`
		} `json:"statistics,omitempty"`
	} `json:"community,omitempty"`
	Tags string `json:"tags,omitempty"`
}

func New() artworks.Provider {
	return &DeviantArt{
		regex:   regexp.MustCompile(`(?i)^https?://(?:www\.)?deviantart\.com/[^/?#]+/art/([\w-]+)(?:[/?#]|$)`),
		client:  &http.Client{Timeout: httpTimeout},
		baseURL: defaultBaseURL,
	}
}

func (d *DeviantArt) httpClient() *http.Client {
	if d.client != nil {
		return d.client
	}

	return &http.Client{Timeout: httpTimeout}
}

func (d *DeviantArt) oembedURL(id string) string {
	base := d.baseURL
	if base == "" {
		base = defaultBaseURL
	}

	return base + "/oembed?url=" + url.QueryEscape("deviantart.com/art/"+id)
}

func (d *DeviantArt) Find(ctx context.Context, id string) (artworks.Artwork, error) {
	return artworks.WrapError(d, func() (artworks.Artwork, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.oembedURL(id), nil)
		if err != nil {
			return nil, err
		}

		resp, err := d.httpClient().Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()

		switch resp.StatusCode {
		case http.StatusOK:
			break
		case http.StatusNotFound:
			return nil, artworks.ErrArtworkNotFound
		case http.StatusTooManyRequests:
			return nil, artworks.ErrRateLimited
		default:
			return nil, fmt.Errorf("unexpected response status: %v", resp.Status)
		}

		var res deviantEmbed
		err = json.NewDecoder(resp.Body).Decode(&res)
		if err != nil {
			return nil, err
		}

		authorURL := strings.TrimRight(res.AuthorURL, "/")
		artURL := "https://www.deviantart.com/art/" + id
		if authorURL != "" {
			artURL = authorURL + "/art/" + id
		}

		artwork := &Artwork{
			Title: res.Title,
			Author: &Author{
				Name: res.AuthorName,
				URL:  authorURL,
			},
			ImageURL:     res.URL,
			ThumbnailURL: res.ThumbnailURL,
			Tags:         parseTags(res.Tags),
			Views:        res.Community.Statistics.Attributes.Views,
			Favorites:    res.Community.Statistics.Attributes.Favorites,
			Comments:     res.Community.Statistics.Attributes.Comments,
			CreatedAt:    res.Pubdate,

			id:  id,
			url: artURL,
		}

		artwork.AIGenerated = artworks.IsAIGenerated(artwork.Tags...)

		return artwork, nil
	})
}

func parseTags(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	parts := strings.Split(raw, ",")
	tags := make([]string, 0, len(parts))
	for _, part := range parts {
		if tag := strings.TrimSpace(part); tag != "" {
			tags = append(tags, tag)
		}
	}

	return tags
}

func (d *DeviantArt) Match(s string) (string, bool) {
	res := d.regex.FindStringSubmatch(s)
	if res == nil {
		return "", false
	}

	return res[1], true
}

func (*DeviantArt) Info() artworks.Info {
	return artworks.Info{Key: "deviantart", Label: "DeviantArt", Aliases: []string{"deviant"}}
}

func (a *Artwork) Render(_ context.Context) (artworks.Rendered, error) {
	author := ""
	if a.Author != nil {
		author = a.Author.Name
	}

	return artworks.Rendered{
		Title:           fmt.Sprintf("%v by %v", a.Title, author),
		URL:             a.url,
		Timestamp:       a.CreatedAt,
		Images:          []artworks.RenderedImage{{Preview: a.ImageURL}},
		Tags:            a.Tags,
		TagLinkTemplate: "[%v](https://www.deviantart.com/tag/%v)",
		Fields: []artworks.RenderedField{
			{Name: "Views", Value: strconv.Itoa(a.Views), Inline: true},
			{Name: "Favorites", Value: strconv.Itoa(a.Favorites), Inline: true},
		},
		AIGenerated: a.AIGenerated,
	}, nil
}

func (a *Artwork) StoreArtwork() *store.Artwork {
	author := ""
	if a.Author != nil {
		author = a.Author.Name
	}

	return &store.Artwork{
		Title:  a.Title,
		Author: author,
		URL:    a.url,
		Images: []string{a.ImageURL},
	}
}

func (a *Artwork) URL() string {
	return a.url
}

func (a *Artwork) ID() string {
	return a.id
}

func (*Artwork) Len() int {
	return 1
}
