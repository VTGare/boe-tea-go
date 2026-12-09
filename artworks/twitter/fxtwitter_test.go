package twitter

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("pickVariant", func() {
	sizes := make(map[string]int64, 3)
	sizes["/high.mp4"] = 17 * 1024 * 1024
	sizes["/mid.mp4"] = 5 * 1024 * 1024
	sizes["/low.mp4"] = 512 * 1024

	var (
		srv *httptest.Server
		fxt *fxTwitter
	)

	BeforeEach(func() {
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/method-not-allowed" {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}

			if size, ok := sizes[r.URL.Path]; ok {
				w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
			}

			w.WriteHeader(http.StatusOK)
		}))

		fxt = &fxTwitter{client: srv.Client(), baseURL: srv.URL}
	})

	AfterEach(func() {
		srv.Close()
	})

	variants := func() []fxVideoVariant {
		return []fxVideoVariant{
			{Bitrate: 0, ContentType: "application/x-mpegURL", URL: srv.URL + "/list.m3u8"},
			{Bitrate: 128000, ContentType: "video/mp4", URL: ""},
			{Bitrate: 256000, ContentType: "video/mp4", URL: srv.URL + "/low.mp4"},
			{Bitrate: 2176000, ContentType: "video/mp4", URL: srv.URL + "/mid.mp4"},
			{Bitrate: 10368000, ContentType: "video/mp4", URL: srv.URL + "/high.mp4"},
		}
	}

	It("picks the best variant under the limit", func() {
		picked, err := fxt.pickVariant(context.Background(), srv.URL+"/low.mp4", variants())
		Expect(err).NotTo(HaveOccurred())
		Expect(picked).To(Equal(srv.URL + "/mid.mp4"))
	})

	It("returns empty when every variant is known to exceed the limit", func() {
		onlyHuge := []fxVideoVariant{
			{Bitrate: 10368000, ContentType: "video/mp4", URL: srv.URL + "/high.mp4"},
		}

		picked, err := fxt.pickVariant(context.Background(), srv.URL+"/low.mp4", onlyHuge)
		Expect(err).NotTo(HaveOccurred())
		Expect(picked).To(BeEmpty())
	})

	It("falls back to the lowest-bitrate mp4 when sizes are unknown or HEAD fails", func() {
		unknown := []fxVideoVariant{
			{Bitrate: 256000, ContentType: "video/mp4", URL: srv.URL + "/no-length"},
			{Bitrate: 1024000, ContentType: "video/mp4", URL: srv.URL + "/method-not-allowed"},
		}

		picked, err := fxt.pickVariant(context.Background(), srv.URL+"/low.mp4", unknown)
		Expect(err).NotTo(HaveOccurred())
		Expect(picked).To(Equal(srv.URL + "/no-length"))
	})

	It("falls back to the default URL without mp4 variants when it fits or size is unknown", func() {
		playlist := []fxVideoVariant{
			{Bitrate: 0, ContentType: "application/x-mpegURL", URL: srv.URL + "/list.m3u8"},
		}

		picked, err := fxt.pickVariant(context.Background(), srv.URL+"/low.mp4", playlist)
		Expect(err).NotTo(HaveOccurred())
		Expect(picked).To(Equal(srv.URL + "/low.mp4"))

		pickedUnknown, err := fxt.pickVariant(context.Background(), srv.URL+"/no-length", playlist)
		Expect(err).NotTo(HaveOccurred())
		Expect(pickedUnknown).To(Equal(srv.URL + "/no-length"))
	})

	It("rejects an oversized fallback URL when there are no mp4 variants", func() {
		playlist := []fxVideoVariant{
			{Bitrate: 0, ContentType: "application/x-mpegURL", URL: srv.URL + "/list.m3u8"},
		}

		picked, err := fxt.pickVariant(context.Background(), srv.URL+"/high.mp4", playlist)
		Expect(err).NotTo(HaveOccurred())
		Expect(picked).To(BeEmpty())
	})

	It("returns an error when context is cancelled", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		picked, err := fxt.pickVariant(ctx, srv.URL+"/low.mp4", variants())
		Expect(err).To(MatchError(context.Canceled))
		Expect(picked).To(BeEmpty())
	})

	It("propagates context cancellation out of Find instead of marking videos TooLarge", func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var apiSrv *httptest.Server
		apiSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"code":200,"tweet":{"id":"123","url":"https://x.com/u/status/123","author":{"name":"A","screen_name":"u"},"media":{"videos":[{"url":"` + apiSrv.URL + `/v.mp4","variants":[{"bitrate":256000,"content_type":"video/mp4","url":"` + apiSrv.URL + `/v.mp4"}]}]}}}`))
				return
			}

			cancel()
			w.WriteHeader(http.StatusOK)
		}))
		defer apiSrv.Close()

		p := &fxTwitter{client: apiSrv.Client(), baseURL: apiSrv.URL}
		_, err := p.Find(ctx, "123")
		Expect(err).To(MatchError(context.Canceled))
	})
})

var _ = Describe("fallbackLink", func() {
	It("returns the smallest mp4 variant with a non-empty URL", func() {
		variants := []fxVideoVariant{
			{Bitrate: 64000, ContentType: "video/mp4", URL: ""},
			{Bitrate: 10368000, ContentType: "video/mp4", URL: "https://example.com/high.mp4"},
			{Bitrate: 256000, ContentType: "video/mp4", URL: "https://example.com/low.mp4"},
			{Bitrate: 0, ContentType: "application/x-mpegURL", URL: "https://example.com/list.m3u8"},
		}

		Expect(fallbackLink(variants)).To(Equal("https://example.com/low.mp4"))
	})

	It("returns empty without mp4 variants", func() {
		variants := []fxVideoVariant{
			{Bitrate: 0, ContentType: "application/x-mpegURL", URL: "https://example.com/list.m3u8"},
		}

		Expect(fallbackLink(variants)).To(BeEmpty())
	})
})
