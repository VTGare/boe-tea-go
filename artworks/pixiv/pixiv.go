package pixiv

import (
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/store"
	"github.com/everpcpc/pixiv"
)

type Pixiv struct {
	app       *pixiv.AppPixivAPI
	proxyHost string
	regex     *regexp.Regexp
}

type Artwork struct {
	Type        string
	Author      string
	Title       string
	Likes       int
	Pages       int
	Tags        []string
	Images      []*Image
	NSFW        bool
	AIGenerated bool
	CreatedAt   time.Time

	id    string
	url   string
	proxy string
}

type Image struct {
	Preview  string
	Original string
}

func LoadAuth(authToken, refreshToken string) error {
	_, err := pixiv.LoadAuth(authToken, refreshToken, time.Now())
	if err != nil {
		return err
	}
	return nil
}

func New(proxyHost string) artworks.Provider {
	if proxyHost == "" {
		proxyHost = "https://boetea.dev"
	}

	return &Pixiv{
		app:       pixiv.NewApp(),
		proxyHost: proxyHost,
		regex:     regexp.MustCompile(`(?i)https?://(?:www\.)?pixiv\.net/(?:en/)?(?:artworks/|member_illust\.php\?)(?:mode=medium&)?(?:illust_id=)?([0-9]+)`),
	}
}

func (p *Pixiv) Match(s string) (string, bool) {
	res := p.regex.FindStringSubmatch(s)
	if res == nil {
		return "", false
	}

	return res[1], true
}

func (p *Pixiv) Find(id string) (artworks.Artwork, error) {
	return artworks.WrapError(p, func() (artworks.Artwork, error) {
		i, err := strconv.ParseUint(id, 10, 64)
		if err != nil {
			return nil, err
		}

		illust, err := p.app.IllustDetail(i)
		if err != nil {
			return nil, err
		}

		return p.buildArtwork(id, illust)
	})
}

func (p *Pixiv) buildArtwork(id string, illust *pixiv.Illust) (*Artwork, error) {
	if illust == nil || illust.ID == 0 {
		return nil, artworks.ErrArtworkNotFound
	}

	author := "Unknown"
	if illust.User != nil {
		author = illust.User.Name
	}

	tags := make([]string, 0, len(illust.Tags))
	nsfw := false
	for _, tag := range illust.Tags {
		if tag.Name == "R-18" {
			nsfw = true
		}

		if tag.TranslatedName != "" {
			tags = append(tags, tag.TranslatedName)
		} else {
			tags = append(tags, tag.Name)
		}
	}

	images := make([]*Image, 0, illust.PageCount)
	if page := illust.MetaSinglePage; page != nil && page.OriginalImageURL != "" {
		preview := ""
		if illust.Images != nil {
			preview = illust.Images.Medium
		}

		images = append(images, &Image{
			Original: page.OriginalImageURL,
			Preview:  preview,
		})
	}

	for _, page := range illust.MetaPages {
		images = append(images, &Image{
			Original: page.Images.Original,
			Preview:  page.Images.Large,
		})
	}

	if len(images) == 0 {
		return nil, artworks.ErrArtworkNotFound
	}

	imgFile := path.Base(images[0].Original)
	if strings.Contains(imgFile, "limit") {
		return nil, artworks.ErrRateLimited
	}

	return &Artwork{
		id:          id,
		url:         "https://www.pixiv.net/en/artworks/" + id,
		Title:       illust.Title,
		Author:      author,
		Tags:        tags,
		Images:      images,
		NSFW:        nsfw,
		AIGenerated: illust.IllustAIType == pixiv.IllustAITypeAIGenerated,
		Type:        illust.Type,
		Pages:       illust.PageCount,
		Likes:       illust.TotalBookmarks,
		CreatedAt:   illust.CreateDate,

		proxy: p.proxyHost,
	}, nil
}

func (*Pixiv) Info() artworks.Info {
	return artworks.Info{Key: "pixiv", Label: "Pixiv"}
}

func (a *Artwork) StoreArtwork() *store.Artwork {
	return &store.Artwork{
		Title:  a.Title,
		Author: a.Author,
		URL:    a.url,
		Images: a.imageURLs(),
	}
}

func (a *Artwork) Render() (artworks.Rendered, error) {
	if len(a.Images) == 0 {
		return artworks.Rendered{}, artworks.ErrArtworkNotFound
	}

	rendered := artworks.Rendered{
		Title:           fmt.Sprintf("%v by %v", a.Title, a.Author),
		URL:             a.url,
		Timestamp:       a.CreatedAt,
		Tags:            a.Tags,
		TagLinkTemplate: "[%v](https://pixiv.net/en/tags/%v/artworks)",
		Fields: []artworks.RenderedField{
			{Name: "Likes", Value: strconv.Itoa(a.Likes), Inline: true},
		},
		AIGenerated: a.AIGenerated,
	}

	for _, image := range a.Images {
		rendered.Images = append(rendered.Images, artworks.RenderedImage{
			Preview:  image.previewProxy(a.proxy),
			Original: image.originalProxy(a.proxy),
		})
	}

	return rendered, nil
}

func (a *Artwork) URL() string {
	return a.url
}

func (a *Artwork) Len() int {
	return a.Pages
}

func (a *Artwork) ID() string {
	return a.id
}

func (a *Artwork) imageURLs() []string {
	urls := make([]string, 0, len(a.Images))

	for _, img := range a.Images {
		urls = append(urls, img.originalProxy(a.proxy))
	}

	return urls
}

func (i Image) originalProxy(host string) string {
	return strings.Replace(i.Original, "https://i.pximg.net", host, 1)
}

func (i Image) previewProxy(host string) string {
	return strings.Replace(i.Preview, "https://i.pximg.net", host, 1)
}
