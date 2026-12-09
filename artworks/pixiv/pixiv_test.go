package pixiv

import (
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
})
