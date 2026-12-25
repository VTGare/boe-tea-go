package twitter

import (
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"time"

	"github.com/VTGare/boe-tea-go/artworks"
)

const vxAPIBaseURL = "https://api.vxtwitter.com"

type vxTwitter struct {
	twitterMatcher
	client  *http.Client
	baseURL string
}

type vxTwitterResponse struct {
	TweetID        string    `json:"tweetID"`
	TweetURL       string    `json:"tweetURL"`
	Text           string    `json:"text"`
	UserName       string    `json:"user_name"`
	UserScreenName string    `json:"user_screen_name"`
	Replies        int       `json:"replies"`
	Retweets       int       `json:"retweets"`
	Likes          int       `json:"likes"`
	DateEpoch      int64     `json:"date_epoch"`
	Date           string    `json:"date"`
	MediaExtended  []vxMedia `json:"media_extended"`
	Error          string    `json:"error"`
}

type vxMedia struct {
	Type         string `json:"type"`
	URL          string `json:"url"`
	ThumbnailURL string `json:"thumbnail_url"`
}

func newVxTwitter() artworks.Provider {
	return &vxTwitter{
		twitterMatcher: twitterMatcher{},
		client:         &http.Client{Timeout: apiTimeout},
		baseURL:        vxAPIBaseURL,
	}
}

func (vxt *vxTwitter) Find(ctx context.Context, id string) (artworks.Artwork, error) {
	vxArtwork, err := vxt.fetch(ctx, id)
	if err != nil {
		return nil, err
	}

	photos, videos, err := vxt.extractMedia(ctx, vxArtwork.MediaExtended)
	if err != nil {
		return nil, err
	}

	var username string
	if vxArtwork.UserScreenName != "" {
		username = "@" + vxArtwork.UserScreenName
	}

	artwork := &Artwork{
		Videos:      videos,
		Photos:      photos,
		id:          vxArtwork.TweetID,
		FullName:    vxArtwork.UserName,
		Username:    username,
		Content:     vxArtwork.Text,
		Permalink:   vxArtwork.TweetURL,
		Timestamp:   vxTimestamp(vxArtwork.DateEpoch, vxArtwork.Date),
		Likes:       vxArtwork.Likes,
		Replies:     vxArtwork.Replies,
		Retweets:    vxArtwork.Retweets,
		NSFW:        true,
		AIGenerated: isAIGeneratedText(vxArtwork.Text),
	}

	return artwork, nil
}

func (vxt *vxTwitter) fetch(ctx context.Context, id string) (*vxTwitterResponse, error) {
	base := vxt.baseURL
	if base == "" {
		base = vxAPIBaseURL
	}

	reqURL := fmt.Sprintf("%s/i/status/%s", base, id)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("vxtwitter: http request: %w", err)
	}

	resp, err := vxt.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("vxtwitter: http get: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		// api.vxtwitter.com returns HTTP 200 HTML for missing or unavailable tweets.
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			mediaType, _, parseErr := mime.ParseMediaType(ct)
			if parseErr != nil || mediaType != "application/json" {
				return nil, fmt.Errorf("vxtwitter: %w", ErrTweetNotFound)
			}
		}
	case http.StatusNotFound:
		return nil, fmt.Errorf("vxtwitter: %w", ErrTweetNotFound)
	default:
		return nil, fmt.Errorf("vxtwitter: unexpected response status: %v", resp.Status)
	}

	vxArtwork := &vxTwitterResponse{}
	if err := json.NewDecoder(resp.Body).Decode(vxArtwork); err != nil {
		return nil, fmt.Errorf("vxtwitter: decode: %w", err)
	}

	if vxArtwork.Error != "" {
		return nil, fmt.Errorf("vxtwitter: %s", vxArtwork.Error)
	}

	if vxArtwork.TweetID == "" {
		return nil, fmt.Errorf("vxtwitter: %w", ErrTweetNotFound)
	}

	return vxArtwork, nil
}

func (vxt *vxTwitter) extractMedia(ctx context.Context, media []vxMedia) ([]string, []Video, error) {
	photos := make([]string, 0, len(media))
	videos := make([]Video, 0, len(media))

	for _, m := range media {
		switch m.Type {
		case "image":
			if m.URL != "" {
				photos = append(photos, m.URL)
			}
		case "video", "gif":
			picked, err := pickVariant(ctx, vxt.client, m.URL, nil)
			if err != nil {
				return nil, nil, err
			}

			video := Video{
				Preview: m.ThumbnailURL,
				URL:     picked,
			}

			if video.URL == "" {
				video.TooLarge = true
				video.FallbackLink = m.URL
			}

			videos = append(videos, video)
		}
	}

	return photos, videos, nil
}

func vxTimestamp(epoch int64, raw string) time.Time {
	if epoch != 0 {
		return time.Unix(epoch, 0)
	}

	if raw != "" {
		if parsed, err := time.Parse(time.RubyDate, raw); err == nil {
			return parsed
		}
	}

	return time.Time{}
}
