// Package render turns provider data into Discord messages.
package render

import (
	"fmt"
	"strings"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/VTGare/boe-tea-go/internal/embeds"
	"github.com/disgoorg/disgo/discord"
)

const (
	pageSuffix   = " | Page %v / %v"
	tagsHeader   = "**Tags:**"
	aiFieldName  = "⚠️ Disclaimer"
	aiFieldValue = "This artwork is AI-generated."
)

// Options holds the per-guild and per-message rendering settings.
// Nothing in here depends on the provider.
type Options struct {
	TagsEnabled   bool
	Crosspost     bool
	AuthorName    string
	AuthorIconURL string
	Reference     *discord.MessageReference
}

// Input is an artwork waiting to be rendered.
type Input struct {
	ID            string
	SourceKey     string
	Footer        string
	Rendered      artworks.Rendered
	SkipFirstPage bool
}

// Bundle groups the messages built for one artwork.
type Bundle struct {
	ID        string
	SourceKey string
	Sends     []*discord.MessageCreate
}

// Build renders every input into a Bundle.
func Build(inputs []Input, opts Options) []Bundle {
	bundles := make([]Bundle, 0, len(inputs))

	for _, in := range inputs {
		sends := pages(in.Rendered, in.Footer, opts)

		if in.SkipFirstPage && len(sends) > 0 {
			sends = sends[1:]
		}

		if len(sends) == 0 {
			continue
		}

		decorate(sends, opts)
		bundles = append(bundles, Bundle{ID: in.ID, SourceKey: in.SourceKey, Sends: sends})
	}

	return bundles
}

func pages(r artworks.Rendered, footer string, opts Options) []*discord.MessageCreate {
	count := max(len(r.Images), 1)

	sends := make([]*discord.MessageCreate, 0, count)
	for ind := range count {
		eb := embeds.NewBuilder()
		eb.Title(pageTitle(r, ind)).URL(r.URL).Timestamp(r.Timestamp)

		if ind == 0 {
			firstPage(eb, r, footer, opts.TagsEnabled)
		} else if footer != "" {
			eb.Footer(footer, "")
		}

		if ind < len(r.Images) {
			pageImage(eb, r.Images[ind])
		}

		send := &discord.MessageCreate{Embeds: []discord.Embed{eb.Finalize()}}

		if ind == 0 {
			send.Files = r.Files
		}

		sends = append(sends, send)
	}

	return sends
}

func pageTitle(r artworks.Rendered, ind int) string {
	if len(r.Images) > 1 {
		return r.Title + fmt.Sprintf(pageSuffix, ind+1, len(r.Images))
	}

	return r.Title
}

func firstPage(eb *embeds.Builder, r artworks.Rendered, footer string, tagsEnabled bool) {
	for _, field := range r.Fields {
		eb.AddField(field.Name, field.Value, field.Inline)
	}

	if desc := description(r, tagsEnabled); desc != "" {
		eb.Description(desc)
	}

	if footer != "" {
		eb.Footer(footer, "")
	}

	if r.AIGenerated {
		eb.AddField(aiFieldName, aiFieldValue)
	}
}

func pageImage(eb *embeds.Builder, image artworks.RenderedImage) {
	if image.Preview != "" {
		eb.Image(image.Preview)
	}

	if image.Original != "" {
		eb.AddField("Original quality", fmt.Sprintf("[Click here](%v)", image.Original), true)
	}
}

// description builds the first page's text from the artwork's text and
// its tags.
func description(r artworks.Rendered, tagsEnabled bool) string {
	desc := r.Description

	if tagsEnabled && len(r.Tags) > 0 {
		tags := make([]string, 0, len(r.Tags))
		for _, tag := range r.Tags {
			if r.TagLinkTemplate != "" {
				tags = append(tags, fmt.Sprintf(r.TagLinkTemplate, tag, tag))
			} else {
				tags = append(tags, tag)
			}
		}

		block := fmt.Sprintf("%v\n%v", tagsHeader, strings.Join(tags, " • "))
		if desc == "" {
			return block
		}

		return fmt.Sprintf("%v\n\n%v", desc, block)
	}

	return desc
}

// decorate adds the crosspost author or the reply reference to every
// page.
func decorate(sends []*discord.MessageCreate, opts Options) {
	for _, send := range sends {
		if send == nil || len(send.Embeds) == 0 {
			continue
		}

		if opts.Crosspost {
			if opts.AuthorName != "" {
				send.Embeds[0].Author = &discord.EmbedAuthor{
					Name:    opts.AuthorName,
					IconURL: opts.AuthorIconURL,
				}
			}
		} else if opts.Reference != nil {
			send.AllowedMentions = &discord.AllowedMentions{}
			send.MessageReference = opts.Reference
		}
	}
}
