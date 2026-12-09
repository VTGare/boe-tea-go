package deviant

import (
	"context"
	"net/http"
	"net/http/httptest"

	"github.com/VTGare/boe-tea-go/artworks"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Find", func() {
	var (
		status   int
		body     string
		srv      *httptest.Server
		provider *DeviantArt
	)

	BeforeEach(func() {
		status = http.StatusOK
		body = `{"title":"Art","author_name":"Artist","author_url":"https://www.deviantart.com/artist","url":"https://images.example/a.png","tags":""}`

		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))

		provider = New().(*DeviantArt)
		provider.client = srv.Client()
		provider.baseURL = srv.URL
	})

	AfterEach(func() {
		srv.Close()
	})

	It("returns nil tags when oembed tags are empty or whitespace", func() {
		body = `{"title":"Art","author_name":"Artist","author_url":"https://www.deviantart.com/artist","url":"https://images.example/a.png","tags":"   "}`

		art, err := provider.Find(context.Background(), "art-123")
		Expect(err).NotTo(HaveOccurred())

		da := art.(*Artwork)
		Expect(da.Tags).To(BeEmpty())
	})

	It("splits and trims comma-separated tags without empty entries", func() {
		body = `{"title":"Art","author_name":"Artist","author_url":"https://www.deviantart.com/artist","url":"https://images.example/a.png","tags":"alpha, , beta"}`

		art, err := provider.Find(context.Background(), "art-123")
		Expect(err).NotTo(HaveOccurred())

		da := art.(*Artwork)
		Expect(da.Tags).To(Equal([]string{"alpha", "beta"}))
	})

	It("trims trailing slashes from author_url when building the artwork URL", func() {
		body = `{"title":"Art","author_name":"Artist","author_url":"https://www.deviantart.com/artist///","url":"https://images.example/a.png"}`

		art, err := provider.Find(context.Background(), "art-123")
		Expect(err).NotTo(HaveOccurred())

		Expect(art.URL()).To(Equal("https://www.deviantart.com/artist/art/art-123"))
	})

	It("falls back to the canonical deviantart URL when author_url is empty", func() {
		body = `{"title":"Art","author_name":"Artist","author_url":"","url":"https://images.example/a.png"}`

		art, err := provider.Find(context.Background(), "art-123")
		Expect(err).NotTo(HaveOccurred())

		Expect(art.URL()).To(Equal("https://www.deviantart.com/art/art-123"))
	})

	It("maps 404 to ErrArtworkNotFound", func() {
		status = http.StatusNotFound

		_, err := provider.Find(context.Background(), "missing-1")
		Expect(err).To(MatchError(artworks.ErrArtworkNotFound))
	})

	It("maps 429 to ErrRateLimited", func() {
		status = http.StatusTooManyRequests

		_, err := provider.Find(context.Background(), "limited-1")
		Expect(err).To(MatchError(artworks.ErrRateLimited))
	})

	It("returns an error on 500", func() {
		status = http.StatusInternalServerError

		_, err := provider.Find(context.Background(), "err-1")
		Expect(err).To(HaveOccurred())
		Expect(err).NotTo(MatchError(artworks.ErrArtworkNotFound))
		Expect(err).NotTo(MatchError(artworks.ErrRateLimited))
	})

	It("respects context cancellation", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := provider.Find(ctx, "art-123")
		Expect(err).To(MatchError(context.Canceled))
	})
})

var _ = Describe("Render", func() {
	It("shows one page with linked tags", func() {
		a := &Artwork{
			Title:       "Title",
			Author:      &Author{Name: "Author"},
			ImageURL:    "https://example.com/img.png",
			Tags:        []string{"tag1", "tag2"},
			Views:       7,
			Favorites:   8,
			AIGenerated: true,
		}

		rendered, err := a.Render(context.Background())

		Expect(err).NotTo(HaveOccurred())
		Expect(rendered.Title).To(Equal("Title by Author"))
		Expect(rendered.TagLinkTemplate).To(Equal("[%v](https://www.deviantart.com/tag/%v)"))
		Expect(rendered.Images).To(HaveLen(1))
		Expect(rendered.Fields).To(HaveLen(2))
		Expect(rendered.AIGenerated).To(BeTrue())
	})

	It("still sends without an author", func() {
		rendered, err := (&Artwork{Title: "Title"}).Render(context.Background())

		Expect(err).NotTo(HaveOccurred())
		Expect(rendered.Title).To(Equal("Title by "))
	})
})
