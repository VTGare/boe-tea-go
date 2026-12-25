package twitter

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/VTGare/boe-tea-go/artworks"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

type stubProvider struct {
	twitterMatcher
	calls atomic.Int32
	find  func(ctx context.Context, id string) (artworks.Artwork, error)
}

func (s *stubProvider) Find(ctx context.Context, id string) (artworks.Artwork, error) {
	s.calls.Add(1)
	return s.find(ctx, id)
}

var _ = Describe("vxTwitter", func() {
	It("parses photos, videos, gifs, metadata, and AI tags", func() {
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				switch r.URL.Path {
				case "/small.mp4":
					w.Header().Set("Content-Length", strconv.Itoa(1024))
				case "/huge.mp4":
					w.Header().Set("Content-Length", strconv.Itoa(maxVideoBytes+1024))
				}

				w.WriteHeader(http.StatusOK)
				return
			}

			Expect(r.URL.Path).To(Equal("/i/status/12345"))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"tweetID": "12345",
				"tweetURL": "https://twitter.com/artist/status/12345",
				"text": "hello #AIart",
				"user_name": "Artist Name",
				"user_screen_name": "artist",
				"likes": 100,
				"retweets": 20,
				"replies": 5,
				"date_epoch": 1797490471,
				"media_extended": [
					{"type": "image", "url": "https://pbs.twimg.com/media/a.jpg", "thumbnail_url": "https://pbs.twimg.com/media/a.jpg"},
					{"type": "video", "url": "` + srv.URL + `/small.mp4", "thumbnail_url": "https://pbs.twimg.com/thumb1.jpg"},
					{"type": "gif", "url": "` + srv.URL + `/huge.mp4", "thumbnail_url": "https://pbs.twimg.com/thumb2.jpg"},
					{"type": "txt", "url": "https://vxtwitter.com/artist/status/12345.txt"}
				]
			}`))
		}))
		defer srv.Close()

		p := &vxTwitter{client: srv.Client(), baseURL: srv.URL}
		got, err := p.Find(context.Background(), "12345")
		Expect(err).NotTo(HaveOccurred())

		art := got.(*Artwork)
		Expect(art.ID()).To(Equal("12345"))
		Expect(art.FullName).To(Equal("Artist Name"))
		Expect(art.Username).To(Equal("@artist"))
		Expect(art.Content).To(Equal("hello #AIart"))
		Expect(art.Permalink).To(Equal("https://twitter.com/artist/status/12345"))
		Expect(art.Timestamp).To(Equal(time.Unix(1797490471, 0)))
		Expect(art.Likes).To(Equal(100))
		Expect(art.Retweets).To(Equal(20))
		Expect(art.Replies).To(Equal(5))
		Expect(art.NSFW).To(BeTrue())
		Expect(art.AIGenerated).To(BeTrue())
		Expect(art.Photos).To(Equal([]string{"https://pbs.twimg.com/media/a.jpg"}))
		Expect(art.Videos).To(Equal([]Video{
			{URL: srv.URL + "/small.mp4", Preview: "https://pbs.twimg.com/thumb1.jpg"},
			{URL: "", Preview: "https://pbs.twimg.com/thumb2.jpg", FallbackLink: srv.URL + "/huge.mp4", TooLarge: true},
		}))
	})

	It("parses date string when date_epoch is omitted", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"tweetID": "12345",
				"tweetURL": "https://twitter.com/u/status/12345",
				"user_name": "User",
				"user_screen_name": "u",
				"date": "Thu Dec 17 06:54:31 +0000 2026"
			}`))
		}))
		defer srv.Close()

		p := &vxTwitter{client: srv.Client(), baseURL: srv.URL}
		got, err := p.Find(context.Background(), "12345")
		Expect(err).NotTo(HaveOccurred())

		art := got.(*Artwork)
		Expect(art.Timestamp.Unix()).To(Equal(int64(1797490471)))
	})

	It("maps HTTP 200 HTML error page to ErrTweetNotFound", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<!DOCTYPE html><html><body>Failed to scan your link!</body></html>`))
		}))
		defer srv.Close()

		p := &vxTwitter{client: srv.Client(), baseURL: srv.URL}
		_, err := p.Find(context.Background(), "999")
		Expect(err).To(MatchError(ErrTweetNotFound))
	})

	It("maps HTTP 404 and empty tweetID to ErrTweetNotFound", func() {
		status := http.StatusNotFound
		body := ""

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		defer srv.Close()

		p := &vxTwitter{client: srv.Client(), baseURL: srv.URL}
		_, err := p.Find(context.Background(), "999")
		Expect(err).To(MatchError(ErrTweetNotFound))

		status = http.StatusOK
		body = `{}`
		_, err = p.Find(context.Background(), "999")
		Expect(err).To(MatchError(ErrTweetNotFound))
	})

	It("returns an error on non-200 status or JSON error field", func() {
		status := http.StatusForbidden
		body := "blocked"

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		defer srv.Close()

		p := &vxTwitter{client: srv.Client(), baseURL: srv.URL}
		_, err := p.Find(context.Background(), "999")
		Expect(err).To(HaveOccurred())
		Expect(errors.Is(err, ErrTweetNotFound)).To(BeFalse())

		status = http.StatusOK
		body = `{"error": "rate limit reached"}`
		_, err = p.Find(context.Background(), "999")
		Expect(err).To(MatchError(ContainSubstring("rate limit reached")))
		Expect(errors.Is(err, ErrTweetNotFound)).To(BeFalse())
	})

	It("propagates context cancellation during video size checks", func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{
					"tweetID": "123",
					"tweetURL": "https://twitter.com/u/status/123",
					"user_name": "A",
					"user_screen_name": "u",
					"media_extended": [{"type": "video", "url": "` + srv.URL + `/v.mp4"}]
				}`))
				return
			}

			cancel()
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		p := &vxTwitter{client: srv.Client(), baseURL: srv.URL}
		_, err := p.Find(ctx, "123")
		Expect(err).To(MatchError(context.Canceled))
	})
})

var _ = Describe("Twitter fallback", func() {
	It("returns the primary result without calling fallback", func() {
		expected := &Artwork{id: "1", FullName: "Primary"}
		primary := &stubProvider{find: func(_ context.Context, _ string) (artworks.Artwork, error) {
			return expected, nil
		}}
		fallback := &stubProvider{find: func(_ context.Context, _ string) (artworks.Artwork, error) {
			return &Artwork{id: "1", FullName: "Fallback"}, nil
		}}

		t := &Twitter{providers: []artworks.Provider{primary, fallback}}
		got, err := t.Find(context.Background(), "1")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(expected))
		Expect(primary.calls.Load()).To(Equal(int32(1)))
		Expect(fallback.calls.Load()).To(Equal(int32(0)))
	})

	It("falls back to vxTwitter when fxTwitter returns 404", func() {
		fxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":404,"message":"NOT_FOUND","tweet":null}`))
		}))
		defer fxSrv.Close()

		vxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"tweetID": "2101267810345234841",
				"tweetURL": "https://twitter.com/artist/status/2101267810345234841",
				"text": "nsfw art",
				"user_name": "Artist",
				"user_screen_name": "artist",
				"date_epoch": 1789816260,
				"media_extended": [{"type": "image", "url": "https://pbs.twimg.com/media/nsfw.jpg"}]
			}`))
		}))
		defer vxSrv.Close()

		t := &Twitter{
			providers: []artworks.Provider{
				&fxTwitter{client: fxSrv.Client(), baseURL: fxSrv.URL},
				&vxTwitter{client: vxSrv.Client(), baseURL: vxSrv.URL},
			},
		}

		got, err := t.Find(context.Background(), "2101267810345234841")
		Expect(err).NotTo(HaveOccurred())

		art := got.(*Artwork)
		Expect(art.ID()).To(Equal("2101267810345234841"))
		Expect(art.Photos).To(Equal([]string{"https://pbs.twimg.com/media/nsfw.jpg"}))
	})

	It("falls back when primary returns a server error", func() {
		expected := &Artwork{id: "1", FullName: "Fallback"}
		primary := &stubProvider{find: func(_ context.Context, _ string) (artworks.Artwork, error) {
			return nil, errors.New("upstream 502")
		}}
		fallback := &stubProvider{find: func(_ context.Context, _ string) (artworks.Artwork, error) {
			return expected, nil
		}}

		t := &Twitter{providers: []artworks.Provider{primary, fallback}}
		got, err := t.Find(context.Background(), "1")
		Expect(err).NotTo(HaveOccurred())
		Expect(got).To(Equal(expected))
	})

	It("returns ErrTweetNotFound when both fxTwitter and vxTwitter report not found", func() {
		fxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer fxSrv.Close()

		vxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`<html>Failed to scan your link!</html>`))
		}))
		defer vxSrv.Close()

		t := &Twitter{
			providers: []artworks.Provider{
				&fxTwitter{client: fxSrv.Client(), baseURL: fxSrv.URL},
				&vxTwitter{client: vxSrv.Client(), baseURL: vxSrv.URL},
			},
		}

		_, err := t.Find(context.Background(), "999")
		Expect(err).To(MatchError(ErrTweetNotFound))
	})

	It("stops without calling fallback on ErrPrivateAccount", func() {
		primary := &stubProvider{find: func(_ context.Context, _ string) (artworks.Artwork, error) {
			return nil, ErrPrivateAccount
		}}
		fallback := &stubProvider{find: func(_ context.Context, _ string) (artworks.Artwork, error) {
			return &Artwork{id: "1"}, nil
		}}

		t := &Twitter{providers: []artworks.Provider{primary, fallback}}
		_, err := t.Find(context.Background(), "1")
		Expect(err).To(MatchError(ErrPrivateAccount))
		Expect(fallback.calls.Load()).To(Equal(int32(0)))
	})

	It("stops without calling fallback when context is cancelled", func() {
		ctx, cancel := context.WithCancel(context.Background())

		primary := &stubProvider{find: func(_ context.Context, _ string) (artworks.Artwork, error) {
			cancel()
			return nil, context.Canceled
		}}
		fallback := &stubProvider{find: func(_ context.Context, _ string) (artworks.Artwork, error) {
			return &Artwork{id: "1"}, nil
		}}

		t := &Twitter{providers: []artworks.Provider{primary, fallback}}
		_, err := t.Find(ctx, "1")
		Expect(err).To(MatchError(context.Canceled))
		Expect(fallback.calls.Load()).To(Equal(int32(0)))
	})
})
