package pixiv

import (
	"context"

	"github.com/everpcpc/pixiv"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("buildArtwork", func() {
	provider := &Pixiv{proxyHost: "https://proxy.example"}

	baseIllust := func() *pixiv.Illust {
		return &pixiv.Illust{
			ID:        123456,
			Title:     "Sunset",
			Type:      "illust",
			PageCount: 1,
			Images:    &pixiv.Images{Medium: "https://i.pximg.net/medium.jpg"},
			MetaSinglePage: &pixiv.MetaSinglePage{
				OriginalImageURL: "https://i.pximg.net/original.png",
			},
		}
	}

	It("uses Unknown when illust.User is nil", func() {
		illust := baseIllust()
		illust.User = nil

		art, err := provider.buildArtwork("123456", illust)

		Expect(err).NotTo(HaveOccurred())
		Expect(art.Author).To(Equal("Unknown"))
	})

	It("preserves English tag translations across multiple tags", func() {
		illust := baseIllust()
		illust.User = &pixiv.User{Name: "Artist"}
		illust.Tags = []pixiv.Tag{
			{Name: "オリジナル", TranslatedName: "original"},
			{Name: "風景", TranslatedName: "landscape"},
			{Name: "夕焼け", TranslatedName: "sunset"},
			{Name: "untranslated_tag", TranslatedName: ""},
			{Name: "R-18", TranslatedName: "R-18"},
		}

		art, err := provider.buildArtwork("123456", illust)

		Expect(err).NotTo(HaveOccurred())
		Expect(art.Author).To(Equal("Artist"))
		Expect(art.NSFW).To(BeTrue())
		Expect(art.Tags).To(Equal([]string{
			"original",
			"landscape",
			"sunset",
			"untranslated_tag",
			"R-18",
		}))
	})

	It("trims whitespace and trailing slashes from proxy_host and prepends https when missing", func() {
		p := New("  https://proxy.example///  ").(*Pixiv)
		Expect(p.proxyHost).To(Equal("https://proxy.example"))

		bare := New("  proxy.example/ ").(*Pixiv)
		Expect(bare.proxyHost).To(Equal("https://proxy.example"))

		httpHost := New("http://proxy.example/").(*Pixiv)
		Expect(httpHost.proxyHost).To(Equal("http://proxy.example"))

		blank := New("   ").(*Pixiv)
		Expect(blank.proxyHost).To(Equal("https://boetea.dev"))

		art, err := bare.buildArtwork("123456", baseIllust())
		Expect(err).NotTo(HaveOccurred())

		rendered, err := art.Render(context.Background())
		Expect(err).NotTo(HaveOccurred())
		Expect(rendered.Images[0].Preview).To(Equal("https://proxy.example/medium.jpg"))
		Expect(rendered.Images[0].Original).To(Equal("https://proxy.example/original.png"))
	})

	It("handles negative PageCount without panicking", func() {
		illust := baseIllust()
		illust.PageCount = -3

		art, err := provider.buildArtwork("123456", illust)
		Expect(err).NotTo(HaveOccurred())
		Expect(art.Images).To(HaveLen(1))
	})

	It("aborts Find when context is cancelled", func() {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		_, err := New("https://proxy.example").Find(ctx, "123456")
		Expect(err).To(MatchError(context.Canceled))
	})
})
