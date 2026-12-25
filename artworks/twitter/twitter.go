package twitter

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/internal/spool"
	"github.com/VTGare/boe-tea-go/store"

	"github.com/disgoorg/disgo/discord"
)

const videoDownloadTimeout = 45 * time.Second

var (
	ErrTweetNotFound  = errors.New("tweet not found")
	ErrPrivateAccount = errors.New("unable to view this tweet because account is private")

	defaultVideoClient = &http.Client{Timeout: videoDownloadTimeout}
)

type Twitter struct {
	twitterMatcher
	providers []artworks.Provider
}

type Artwork struct {
	Videos      []Video
	Photos      []string
	id          string
	FullName    string
	Username    string
	Content     string
	Permalink   string
	Timestamp   time.Time
	Likes       int
	Replies     int
	Retweets    int
	NSFW        bool
	AIGenerated bool

	videoClient *http.Client
}

type Video struct {
	URL          string
	Preview      string
	FallbackLink string
	TooLarge     bool
}

func New() artworks.Provider {
	return &Twitter{
		providers: []artworks.Provider{newFxTwitter(), newVxTwitter()},
		regex:     regexp.MustCompile(`(?i)^(?:www\.|mobile\.)?(?:(?:fix(?:up|v))?x|(?:[fv]x)?twitter)\.com$`),
	}
}

func (t *Twitter) Find(ctx context.Context, id string) (artworks.Artwork, error) {
	return artworks.WrapError(t, func() (artworks.Artwork, error) {
		var errs []error

		for _, provider := range t.providers {
			artwork, err := provider.Find(ctx, id)
			if err == nil {
				return artwork, nil
			}

			if ctx.Err() != nil || errors.Is(err, ErrPrivateAccount) {
				return nil, err
			}

			// Keep trying fallback providers on 404 because upstream proxies
			// report age-gated or NSFW lookup failures as not found.
			errs = append(errs, err)
		}

		if len(errs) == 0 {
			return nil, ErrTweetNotFound
		}

		return nil, errors.Join(errs...)
	})
}

func (a *Artwork) StoreArtwork() *store.Artwork {
	media := make([]string, 0, len(a.Photos)+len(a.Videos))

	media = append(media, a.Photos...)
	for _, video := range a.Videos {
		if video.Preview != "" {
			media = append(media, video.Preview)
		}
	}

	return &store.Artwork{
		Author: a.Username,
		URL:    a.Permalink,
		Images: media,
	}
}

func (a *Artwork) Render(ctx context.Context) (artworks.Rendered, error) {
	if a.FullName == "" && a.Len() == 0 {
		return artworks.Rendered{
			Title:       "❎ Tweet doesn't exist.",
			Description: "The tweet is NSFW or doesn't exist.\n\nUnsafe tweets can't be embedded due to API changes.",
		}, nil
	}

	rendered := artworks.Rendered{
		Title:       fmt.Sprintf("%v (%v)", a.FullName, a.Username),
		URL:         a.Permalink,
		Timestamp:   a.Timestamp,
		Description: artworks.EscapeMarkdown(a.Content),
		AIGenerated: a.AIGenerated,
	}

	if a.Retweets > 0 {
		rendered.Fields = append(rendered.Fields, artworks.RenderedField{
			Name:   "Retweets",
			Value:  strconv.Itoa(a.Retweets),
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

	for _, photo := range a.Photos {
		rendered.Images = append(rendered.Images, artworks.RenderedImage{Preview: photo})
	}

	var downloaded []*discord.File
	ok := false
	defer func() {
		if !ok {
			spool.RemoveFiles(downloaded)
		}
	}()

	for _, video := range a.Videos {
		if video.TooLarge || video.URL == "" {
			addVideoFallback(&rendered, cmp.Or(video.FallbackLink, video.URL), video.Preview)
			continue
		}

		file, err := a.downloadVideo(ctx, video.URL)
		if err != nil {
			if ctx.Err() != nil {
				return artworks.Rendered{}, err
			}

			addVideoFallback(&rendered, cmp.Or(video.FallbackLink, video.URL), video.Preview)
			continue
		}

		downloaded = append(downloaded, file)
		rendered.Images = append(rendered.Images, artworks.RenderedImage{File: file})
	}

	ok = true

	return rendered, nil
}

func addVideoFallback(rendered *artworks.Rendered, link, preview string) {
	if link != "" {
		rendered.Fields = append(rendered.Fields, artworks.RenderedField{
			Name:   "Video",
			Value:  fmt.Sprintf("[Click here](%v)", link),
			Inline: true,
		})
	}

	if preview != "" {
		rendered.Images = append(rendered.Images, artworks.RenderedImage{Preview: preview})
	}
}

func (a *Artwork) ID() string {
	return a.id
}

func (a *Artwork) httpClient() *http.Client {
	if a.videoClient != nil {
		return a.videoClient
	}

	return defaultVideoClient
}

func (a *Artwork) downloadVideo(ctx context.Context, fileURL string) (*discord.File, error) {
	release, err := spool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("error acquiring spool slot: %w", err)
	}
	defer release()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fileURL, nil)
	if err != nil {
		return nil, fmt.Errorf("error building twitter video request: %w", err)
	}

	resp, err := a.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("error downloading twitter video: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("error downloading twitter video: unexpected status %v", resp.Status)
	}

	name := videoFilename(fileURL)
	ext := path.Ext(name)
	if ext == "" || strings.ContainsAny(ext, `*\/ `) {
		ext = ".mp4"
	}

	tmp, err := spool.Download("bt-video-*"+ext, resp.Body, maxVideoBytes)
	if err != nil {
		return nil, fmt.Errorf("error spooling twitter video: %w", err)
	}

	return &discord.File{
		Name:   name,
		Reader: tmp,
	}, nil
}

func videoFilename(fileURL string) string {
	uri, err := url.Parse(fileURL)
	if err != nil || uri.Path == "" || strings.HasSuffix(uri.Path, "/") {
		return "video.mp4"
	}

	base := path.Base(uri.Path)
	if base == "" || base == "." || base == ".." || base == "/" {
		return "video.mp4"
	}

	name := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || r == '"' || r == '/' || r == '\\' {
			return -1
		}

		return r
	}, base)

	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return "video.mp4"
	}

	if path.Ext(name) == "" {
		name += ".mp4"
	}

	return name
}

func (a *Artwork) URL() string {
	return a.Permalink
}

func (a *Artwork) Len() int {
	return len(a.Photos) + len(a.Videos)
}
