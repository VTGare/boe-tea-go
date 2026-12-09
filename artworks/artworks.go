package artworks

import (
	"context"
	"strings"
	"time"

	"mvdan.cc/xurls/v2"

	"github.com/VTGare/boe-tea-go/store"
	"github.com/disgoorg/disgo/discord"
)

type Provider interface {
	Info() Info
	Match(url string) (string, bool)
	Find(ctx context.Context, id string) (Artwork, error)
}

// Info describes a provider to guild settings.
type Info struct {
	// Key is saved in guild settings and is also the provider's /set
	// subcommand, so stick to lowercase letters, digits and dashes, and
	// never change it after release.
	Key string
	// Label is the display name in embeds.
	Label   string
	Aliases []string
}

// SourceKey identifies an artwork on its provider, e.g. "twitter:123".
func SourceKey(p Provider, url string) (string, bool) {
	id, ok := p.Match(url)
	if !ok {
		return "", false
	}

	return p.Info().Key + ":" + id, true
}

type Artwork interface {
	StoreArtwork() *store.Artwork
	Render(ctx context.Context) (Rendered, error)
	ID() string
	URL() string
	Len() int
}

// RenderedImage is a single page. If Original is set, the page gets an
// "Original quality" link. If File is set, it is attached to that page's message.
type RenderedImage struct {
	Preview  string
	Original string
	File     *discord.File
}

// RenderedField is an extra name/value line on the embed.
type RenderedField struct {
	Name   string
	Value  string
	Inline bool
}

// Rendered is everything the render package needs to build a provider's embeds.
type Rendered struct {
	Title           string
	URL             string
	Timestamp       time.Time
	Images          []RenderedImage
	Description     string
	Tags            []string
	TagLinkTemplate string
	Fields          []RenderedField
	Files           []*discord.File
	AIGenerated     bool
}

var markdownEscaper = strings.NewReplacer(
	`\`, `\\`,
	".", `\.`,
	"-", `\-`,
	"_", `\_`,
	"|", `\|`,
	"#", `\#`,
	"~", `\~`,
	"<", `\<`,
	">", `\>`,
	"*", `\*`,
	"`", "\\`",
	"[", `\[`,
	"]", `\]`,
)

func EscapeMarkdown(content string) string {
	matches := xurls.Strict().FindAllStringIndex(content, -1)
	if len(matches) == 0 {
		return markdownEscaper.Replace(content)
	}

	var b strings.Builder
	b.Grow(len(content))

	last := 0
	for _, m := range matches {
		_, _ = markdownEscaper.WriteString(&b, content[last:m[0]])
		b.WriteString(content[m[0]:m[1]])
		last = m[1]
	}

	_, _ = markdownEscaper.WriteString(&b, content[last:])

	return b.String()
}

func IsAIGenerated(contents ...string) bool {
	aiTags := []string{
		"aiart",
		"aigenerated",
		"aiイラスト",
		"createdwithai",
		"dall-e",
		"midjourney",
		"nijijourney",
		"stablediffusion",
	}

	for _, tag := range contents {
		for _, test := range aiTags {
			if strings.EqualFold(tag, test) {
				return true
			}
		}
	}
	return false
}
