package twitter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/internal/arrays"
)

const (
	// Leave headroom below Discord's 10 MiB limit for multipart and JSON overhead.
	maxVideoBytes = 10*1024*1024 - 512*1024
	apiTimeout    = 15 * time.Second
	fxAPIBaseURL  = "https://api.fxtwitter.com"
)

var nonAlphanumericRegex = regexp.MustCompile(`[^\p{L}\p{N} -]+`)

type fxTwitter struct {
	twitterMatcher
	client  *http.Client
	baseURL string
}

type fxTwitterResponse struct {
	Code    int    `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	Tweet   struct {
		URL    string `json:"url,omitempty"`
		ID     string `json:"id,omitempty"`
		Text   string `json:"text,omitempty"`
		Author struct {
			Name       string `json:"name,omitempty"`
			ScreenName string `json:"screen_name,omitempty"`
			AvatarURL  string `json:"avatar_url,omitempty"`
		} `json:"author,omitempty"`
		Replies          int   `json:"replies,omitempty"`
		Retweets         int   `json:"retweets,omitempty"`
		Likes            int   `json:"likes,omitempty"`
		CreatedTimestamp int64 `json:"created_timestamp,omitempty"`
		Media            struct {
			Photos []struct {
				Type string `json:"type,omitempty"`
				URL  string `json:"url,omitempty"`
			} `json:"photos,omitempty"`
			Videos []fxVideo `json:"videos,omitempty"`
		} `json:"media,omitempty"`
	} `json:"tweet,omitempty"`
}

type fxVideo struct {
	Type         string           `json:"type,omitempty"`
	URL          string           `json:"url,omitempty"`
	ThumbnailURL string           `json:"thumbnail_url,omitempty"`
	Variants     []fxVideoVariant `json:"variants,omitempty"`
}

type fxVideoVariant struct {
	Bitrate     int    `json:"bitrate,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	URL         string `json:"url,omitempty"`
}

func newFxTwitter() artworks.Provider {
	return &fxTwitter{
		twitterMatcher: twitterMatcher{},
		client:         &http.Client{Timeout: apiTimeout},
		baseURL:        fxAPIBaseURL,
	}
}

func (fxt *fxTwitter) pickVariant(ctx context.Context, fallback string, variants []fxVideoVariant) (string, error) {
	return pickVariant(ctx, fxt.client, fallback, variants)
}

// pickVariant picks the highest-bitrate mp4 under maxVideoBytes, checking
// sizes with HEAD requests. When sizes cannot be determined, it picks the
// lowest-bitrate unknown candidate and lets the download cap enforce the limit.
// It returns "" only when every candidate is known to exceed maxVideoBytes.
func pickVariant(ctx context.Context, client *http.Client, fallback string, variants []fxVideoVariant) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}

	mp4 := mp4Variants(variants)

	lowestUnknown := ""
	for _, m := range slices.Backward(mp4) {
		size, err := contentLength(ctx, client, m.URL)
		if err != nil {
			if isContextErr(ctx, err) {
				return "", err
			}

			lowestUnknown = m.URL
			continue
		}

		if err := ctx.Err(); err != nil {
			return "", err
		}

		if size <= 0 {
			lowestUnknown = m.URL
			continue
		}

		if size <= maxVideoBytes {
			return m.URL, nil
		}
	}

	if len(mp4) > 0 {
		return lowestUnknown, nil
	}

	if fallback == "" {
		return "", nil
	}

	size, err := contentLength(ctx, client, fallback)
	if err != nil {
		if isContextErr(ctx, err) {
			return "", err
		}

		return fallback, nil
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}

	if size <= 0 || size <= maxVideoBytes {
		return fallback, nil
	}

	return "", nil
}

func isContextErr(ctx context.Context, err error) bool {
	return ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func fallbackLink(variants []fxVideoVariant) string {
	if mp4 := mp4Variants(variants); len(mp4) > 0 {
		return mp4[0].URL
	}

	return ""
}

func mp4Variants(variants []fxVideoVariant) []fxVideoVariant {
	mp4 := make([]fxVideoVariant, 0, len(variants))
	for _, variant := range variants {
		if variant.ContentType == "video/mp4" && variant.URL != "" {
			mp4 = append(mp4, variant)
		}
	}

	sort.Slice(mp4, func(i, j int) bool { return mp4[i].Bitrate < mp4[j].Bitrate })

	return mp4
}

func contentLength(ctx context.Context, client *http.Client, rawURL string) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return 0, err
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return 0, fmt.Errorf("unexpected response status: %v", resp.Status)
	}

	return resp.ContentLength, nil
}

func isAIGeneratedText(content string) bool {
	return artworks.IsAIGenerated(arrays.Map(strings.Fields(content), func(s string) string {
		return nonAlphanumericRegex.ReplaceAllString(s, "")
	})...)
}

func (fxt *fxTwitter) Find(ctx context.Context, id string) (artworks.Artwork, error) {
	base := fxt.baseURL
	if base == "" {
		base = fxAPIBaseURL
	}

	reqURL := fmt.Sprintf("%s/i/status/%v", base, id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("http request: %w", err)
	}

	resp, err := fxt.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("http get: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		break
	case http.StatusNotFound:
		return nil, fmt.Errorf("fxtwitter: %w", ErrTweetNotFound)
	default:
		return nil, fmt.Errorf("fxtwitter: unexpected response status: %v", resp.Status)
	}

	fxArtwork := &fxTwitterResponse{}
	if err := json.NewDecoder(resp.Body).Decode(fxArtwork); err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}

	videos := make([]Video, 0, len(fxArtwork.Tweet.Media.Videos))
	for _, v := range fxArtwork.Tweet.Media.Videos {
		picked, err := fxt.pickVariant(ctx, v.URL, v.Variants)
		if err != nil {
			return nil, err
		}

		video := Video{
			Preview: v.ThumbnailURL,
			URL:     picked,
		}

		if video.URL == "" {
			video.TooLarge = true
			video.FallbackLink = fallbackLink(v.Variants)
			if video.FallbackLink == "" {
				video.FallbackLink = v.URL
			}
		}

		videos = append(videos, video)
	}

	photos := make([]string, 0, len(fxArtwork.Tweet.Media.Photos))
	for _, p := range fxArtwork.Tweet.Media.Photos {
		photos = append(photos, p.URL)
	}

	var username string
	if fxArtwork.Tweet.Author.Name != "" {
		username = "@" + fxArtwork.Tweet.Author.ScreenName
	}

	artwork := &Artwork{
		Videos:    videos,
		Photos:    photos,
		id:        fxArtwork.Tweet.ID,
		FullName:  fxArtwork.Tweet.Author.Name,
		Username:  username,
		Content:   fxArtwork.Tweet.Text,
		Permalink: fxArtwork.Tweet.URL,
		Timestamp: time.Unix(fxArtwork.Tweet.CreatedTimestamp, 0),
		Likes:     fxArtwork.Tweet.Likes,
		Replies:   fxArtwork.Tweet.Replies,
		Retweets:  fxArtwork.Tweet.Retweets,
		NSFW:      true,
	}

	artwork.AIGenerated = isAIGeneratedText(artwork.Content)

	return artwork, nil
}
