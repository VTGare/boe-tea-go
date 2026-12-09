package bluesky

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"

	"github.com/VTGare/boe-tea-go/artworks"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Find", func() {
	var (
		server   *httptest.Server
		status   int
		gotPath  string
		gotQuery url.Values
		respBody string
		provider *Bluesky
	)

	BeforeEach(func() {
		status = http.StatusOK
		gotPath = ""
		gotQuery = nil
		respBody = `{"thread":{"post":{"author":{"handle":"alice.bsky.social","displayName":"Alice"},"record":{"text":"hello"}}}}`

		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotQuery = r.URL.Query()

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(respBody))
		}))

		provider = New()
		provider.client = server.Client()
		provider.baseURL = server.URL
	})

	AfterEach(func() {
		server.Close()
	})

	DescribeTable("sends an escaped XRPC getPostThread request",
		func(id, wantURI, wantURL string) {
			art, err := provider.Find(context.Background(), id)

			Expect(err).NotTo(HaveOccurred())
			Expect(gotPath).To(Equal("/xrpc/app.bsky.feed.getPostThread"))
			Expect(gotQuery.Get("uri")).To(Equal(wantURI))
			Expect(gotQuery["depth"]).To(Equal([]string{"0"}))
			Expect(art.URL()).To(Equal(wantURL))
		},
		Entry("normal handle",
			"alice.bsky.social:3kq2abc",
			"at://alice.bsky.social/app.bsky.feed.post/3kq2abc",
			"https://bsky.app/profile/alice.bsky.social/post/3kq2abc",
		),
		Entry("did:plc",
			"did:plc:ewvi7nxzyoun6zhxrhs64oiz:3kq2abc",
			"at://did:plc:ewvi7nxzyoun6zhxrhs64oiz/app.bsky.feed.post/3kq2abc",
			"https://bsky.app/profile/did:plc:ewvi7nxzyoun6zhxrhs64oiz/post/3kq2abc",
		),
		Entry("did:web",
			"did:web:example.com:3kq2abc",
			"at://did:web:example.com/app.bsky.feed.post/3kq2abc",
			"https://bsky.app/profile/did:web:example.com/post/3kq2abc",
		),
		Entry("did:web with encoded port",
			"did:web:example.com%3A8080:3kq2abc",
			"at://did:web:example.com%3A8080/app.bsky.feed.post/3kq2abc",
			"https://bsky.app/profile/did:web:example.com%3A8080/post/3kq2abc",
		),
		Entry("escapes injected query parameters in ID",
			"alice&depth=99:3kq2abc",
			"at://alice&depth=99/app.bsky.feed.post/3kq2abc",
			"https://bsky.app/profile/alice&depth=99/post/3kq2abc",
		),
	)

	It("rejects malformed IDs without a colon separator", func() {
		_, err := provider.Find(context.Background(), "nocolon")
		Expect(err).To(MatchError(artworks.ErrArtworkNotFound))
	})

	It("extracts images from recordWithMedia embeds", func() {
		respBody = `{"thread":{"post":{"author":{"handle":"alice.bsky.social","displayName":"Alice"},"record":{"text":"quote"},"embed":{"$type":"app.bsky.embed.recordWithMedia#view","media":{"$type":"app.bsky.embed.images#view","images":[{"fullsize":"https://cdn.example/1.jpg"},{"fullsize":"https://cdn.example/2.jpg"}]}}}}}`

		art, err := provider.Find(context.Background(), "alice.bsky.social:3kq2abc")
		Expect(err).NotTo(HaveOccurred())

		bsky := art.(*Artwork)
		Expect(bsky.Images).To(Equal([]string{"https://cdn.example/1.jpg", "https://cdn.example/2.jpg"}))
	})

	It("extracts video thumbnail from recordWithMedia embeds", func() {
		respBody = `{"thread":{"post":{"author":{"handle":"alice.bsky.social","displayName":"Alice"},"record":{"text":"quote"},"embed":{"$type":"app.bsky.embed.recordWithMedia#view","media":{"$type":"app.bsky.embed.video#view","thumbnail":"https://cdn.example/thumb.jpg"}}}}}`

		art, err := provider.Find(context.Background(), "alice.bsky.social:3kq2abc")
		Expect(err).NotTo(HaveOccurred())

		bsky := art.(*Artwork)
		Expect(bsky.Images).To(Equal([]string{"https://cdn.example/thumb.jpg"}))
	})

	It("does not emit an empty image when a video embed has no thumbnail", func() {
		respBody = `{"thread":{"post":{"author":{"handle":"alice.bsky.social","displayName":"Alice"},"record":{"text":"vid"},"embed":{"$type":"app.bsky.embed.video#view","thumbnail":""}}}}`

		art, err := provider.Find(context.Background(), "alice.bsky.social:3kq2abc")
		Expect(err).NotTo(HaveOccurred())

		bsky := art.(*Artwork)
		Expect(bsky.Images).To(BeEmpty())
	})

	It("falls back to thumb when fullsize is empty", func() {
		respBody = `{"thread":{"post":{"author":{"handle":"alice.bsky.social","displayName":"Alice"},"record":{"text":"img"},"embed":{"$type":"app.bsky.embed.images#view","images":[{"fullsize":"","thumb":"https://cdn.example/thumb.jpg"},{"fullsize":"https://cdn.example/full.jpg","thumb":"https://cdn.example/thumb2.jpg"},{"fullsize":"","thumb":""}]}}}}`

		art, err := provider.Find(context.Background(), "alice.bsky.social:3kq2abc")
		Expect(err).NotTo(HaveOccurred())

		bsky := art.(*Artwork)
		Expect(bsky.Images).To(Equal([]string{"https://cdn.example/thumb.jpg", "https://cdn.example/full.jpg"}))
	})

	It("flags AI-generated posts from hashtag facets", func() {
		respBody = `{"thread":{"post":{"author":{"handle":"alice.bsky.social","displayName":"Alice"},"record":{"text":"art","facets":[{"features":[{"$type":"app.bsky.richtext.facet#tag","tag":"AIArt"}]}]}}}}`

		art, err := provider.Find(context.Background(), "alice.bsky.social:3kq2abc")
		Expect(err).NotTo(HaveOccurred())

		bsky := art.(*Artwork)
		Expect(bsky.AIGenerated).To(BeTrue())
	})

	It("maps HTTP status codes cleanly", func() {
		status = http.StatusBadRequest
		_, err := provider.Find(context.Background(), "alice.bsky.social:3kq2abc")
		Expect(err).To(MatchError(artworks.ErrArtworkNotFound))

		status = http.StatusNotFound
		_, err = provider.Find(context.Background(), "alice.bsky.social:3kq2abc")
		Expect(err).To(MatchError(artworks.ErrArtworkNotFound))

		status = http.StatusTooManyRequests
		_, err = provider.Find(context.Background(), "alice.bsky.social:3kq2abc")
		Expect(err).To(MatchError(artworks.ErrRateLimited))

		status = http.StatusInternalServerError
		_, err = provider.Find(context.Background(), "alice.bsky.social:3kq2abc")
		Expect(err).To(HaveOccurred())
		Expect(err).NotTo(MatchError(artworks.ErrArtworkNotFound))
		Expect(err).NotTo(MatchError(artworks.ErrRateLimited))

		status = http.StatusForbidden
		_, err = provider.Find(context.Background(), "alice.bsky.social:3kq2abc")
		Expect(err).To(HaveOccurred())
		Expect(err).NotTo(MatchError(artworks.ErrArtworkNotFound))
		Expect(err).NotTo(MatchError(artworks.ErrRateLimited))
	})

	It("respects context cancellation", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := provider.Find(ctx, "alice.bsky.social:3kq2abc")
		Expect(err).To(MatchError(context.Canceled))
	})
})
