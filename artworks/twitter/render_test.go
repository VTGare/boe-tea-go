package twitter

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/internal/spool"
	"github.com/disgoorg/disgo/discord"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func cleanupRenderedFiles(rendered artworks.Rendered) {
	spool.RemoveFiles(rendered.Files)

	files := make([]*discord.File, 0, len(rendered.Images))
	for _, img := range rendered.Images {
		if img.File != nil {
			files = append(files, img.File)
		}
	}

	spool.RemoveFiles(files)
}

var _ = Describe("Render", func() {
	var spoolDir string

	BeforeEach(func() {
		spoolDir = GinkgoT().TempDir()
		spool.Configure(spool.Config{Dir: spoolDir})
		DeferCleanup(func() { spool.Configure(spool.DefaultConfig()) })
	})

	artwork := func() *Artwork {
		return &Artwork{
			FullName: "Name",
			Username: "user",
			Content:  "hello *world*",
			Photos:   []string{"https://example.com/1.png", "https://example.com/2.png"},
			Likes:    3,
			Retweets: 4,
		}
	}

	It("shows photos with escaped text", func() {
		rendered, err := artwork().Render(context.Background())

		Expect(err).NotTo(HaveOccurred())
		Expect(rendered.Title).To(Equal("Name (user)"))
		Expect(rendered.Description).To(Equal(artworks.EscapeMarkdown("hello *world*")))
		Expect(rendered.Images).To(HaveLen(2))
		Expect(rendered.Images[0].Preview).To(Equal("https://example.com/1.png"))
		Expect(rendered.Fields).To(HaveLen(2))
		Expect(rendered.Files).To(BeEmpty())
	})

	It("hides empty stats", func() {
		a := artwork()
		a.Likes = 0
		a.Retweets = 0

		rendered, err := a.Render(context.Background())

		Expect(err).NotTo(HaveOccurred())
		Expect(rendered.Fields).To(BeEmpty())
	})

	It("says when a tweet is gone", func() {
		rendered, err := (&Artwork{}).Render(context.Background())

		Expect(err).NotTo(HaveOccurred())
		Expect(rendered.Title).To(Equal("❎ Tweet doesn't exist."))
		Expect(rendered.Description).To(ContainSubstring("doesn't exist."))
		Expect(rendered.Images).To(BeEmpty())
	})

	It("links oversized videos instead of downloading them while keeping photos", func() {
		a := artwork()
		a.Videos = []Video{{FallbackLink: "https://example.com/high.mp4", TooLarge: true}}

		rendered, err := a.Render(context.Background())

		Expect(err).NotTo(HaveOccurred())
		Expect(rendered.Files).To(BeEmpty())
		Expect(rendered.Images).To(HaveLen(2))
		Expect(rendered.Fields).To(ContainElement(And(
			HaveField("Name", "Video"),
			HaveField("Value", "[Click here](https://example.com/high.mp4)"),
		)))
	})

	It("skips videos with neither URL nor link", func() {
		a := artwork()
		a.Videos = []Video{{}}

		rendered, err := a.Render(context.Background())

		Expect(err).NotTo(HaveOccurred())
		Expect(rendered.Files).To(BeEmpty())
		Expect(rendered.Images).To(HaveLen(2))
		Expect(rendered.Fields).To(HaveLen(2))
	})

	It("renders mixed photos and multiple videos with one video per page", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("video:" + r.URL.Path))
		}))
		defer srv.Close()

		a := artwork()
		a.videoClient = srv.Client()
		a.Videos = []Video{
			{URL: srv.URL + "/clip1.mp4"},
			{URL: srv.URL + "/dir/"},
		}

		Expect(a.Len()).To(Equal(4))

		rendered, err := a.Render(context.Background())
		Expect(err).NotTo(HaveOccurred())
		defer cleanupRenderedFiles(rendered)

		Expect(rendered.Files).To(BeEmpty())
		Expect(rendered.Images).To(HaveLen(4))
		Expect(rendered.Images[0].Preview).To(Equal("https://example.com/1.png"))
		Expect(rendered.Images[1].Preview).To(Equal("https://example.com/2.png"))
		Expect(rendered.Images[2].File).NotTo(BeNil())
		Expect(rendered.Images[2].File.Name).To(Equal("clip1.mp4"))
		Expect(rendered.Images[3].File).NotTo(BeNil())
		Expect(rendered.Images[3].File.Name).To(Equal("video.mp4"))
	})

	It("falls back to a link when a downloaded video exceeds maxVideoBytes", func() {
		oversized := bytes.Repeat([]byte("a"), maxVideoBytes+64)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(oversized)
		}))
		defer srv.Close()

		a := artwork()
		a.Photos = nil
		a.videoClient = srv.Client()
		a.Videos = []Video{{
			URL:          srv.URL + "/huge.mp4",
			FallbackLink: "https://example.com/fallback.mp4",
		}}

		rendered, err := a.Render(context.Background())
		Expect(err).NotTo(HaveOccurred())
		defer cleanupRenderedFiles(rendered)

		Expect(rendered.Images).To(BeEmpty())
		Expect(rendered.Fields).To(ContainElement(And(
			HaveField("Name", "Video"),
			HaveField("Value", "[Click here](https://example.com/fallback.mp4)"),
		)))
	})

	It("links oversized videos and keeps their preview thumbnail", func() {
		a := artwork()
		a.Photos = nil
		a.Videos = []Video{{
			URL:      "https://example.com/high.mp4",
			Preview:  "https://example.com/thumb.jpg",
			TooLarge: true,
		}}

		rendered, err := a.Render(context.Background())

		Expect(err).NotTo(HaveOccurred())
		Expect(rendered.Files).To(BeEmpty())
		Expect(rendered.Images).To(Equal([]artworks.RenderedImage{{Preview: "https://example.com/thumb.jpg"}}))
		Expect(rendered.Fields).To(ContainElement(And(
			HaveField("Name", "Video"),
			HaveField("Value", "[Click here](https://example.com/high.mp4)"),
		)))
	})

	It("degrades a non-cancelled download failure to a fallback link and preview thumbnail", func() {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/ok.mp4" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("small"))
				return
			}

			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		a := artwork()
		a.Photos = nil
		a.videoClient = srv.Client()
		a.Videos = []Video{
			{URL: srv.URL + "/ok.mp4"},
			{URL: srv.URL + "/broken.mp4", Preview: "https://example.com/thumb.jpg"},
		}

		rendered, err := a.Render(context.Background())
		Expect(err).NotTo(HaveOccurred())
		defer cleanupRenderedFiles(rendered)

		Expect(rendered.Images).To(HaveLen(2))
		Expect(rendered.Images[0].File).NotTo(BeNil())
		Expect(rendered.Images[1].Preview).To(Equal("https://example.com/thumb.jpg"))
		Expect(rendered.Fields).To(ContainElement(And(
			HaveField("Name", "Video"),
			HaveField("Value", "[Click here]("+srv.URL+"/broken.mp4)"),
		)))
	})

	It("cleans up previously spooled files when context is cancelled during a later video download", func() {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/ok.mp4" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("small"))
				return
			}

			cancel()
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		a := artwork()
		a.Photos = nil
		a.videoClient = srv.Client()
		a.Videos = []Video{
			{URL: srv.URL + "/ok.mp4"},
			{URL: srv.URL + "/cancel.mp4"},
		}

		_, err := a.Render(ctx)
		Expect(err).To(HaveOccurred())
		Expect(ctx.Err()).To(MatchError(context.Canceled))

		entries, readErr := os.ReadDir(spoolDir)
		Expect(readErr).NotTo(HaveOccurred())
		Expect(entries).To(BeEmpty())
	})

	It("aborts video download when context is cancelled", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		a := artwork()
		a.Photos = nil
		a.Videos = []Video{{URL: "https://example.com/clip.mp4"}}

		_, err := a.Render(ctx)
		Expect(err).To(MatchError(context.Canceled))
	})

	It("skips empty video previews in StoreArtwork", func() {
		a := artwork()
		a.Videos = []Video{
			{Preview: ""},
			{Preview: "https://example.com/vthumb.jpg"},
		}

		stored := a.StoreArtwork()
		Expect(stored.Images).To(Equal([]string{
			"https://example.com/1.png",
			"https://example.com/2.png",
			"https://example.com/vthumb.jpg",
		}))
	})
})

var _ = DescribeTable("videoFilename",
	func(rawURL, expected string) {
		Expect(videoFilename(rawURL)).To(Equal(expected))
	},
	Entry("normal mp4", "https://video.twimg.com/vid/clip1.mp4?tag=12", "clip1.mp4"),
	Entry("directory path", "https://example.com/dir/", "video.mp4"),
	Entry("parent traversal segment", "https://example.com/..", "video.mp4"),
	Entry("extensionless path gets mp4 suffix", "https://example.com/vid/clip", "clip.mp4"),
	Entry("strips quotes, control chars, and backslashes", "https://example.com/a%22b%0Ac%7Fd%5Ce", "abcde.mp4"),
	Entry("only stripped characters falls back", "https://example.com/%22%00%7F", "video.mp4"),
)
