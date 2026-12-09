// Package render turns provider data into Discord messages.
package render

import (
	"fmt"
	"net/url"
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

	maxTitleLen      = 256
	maxDescLen       = 4096
	maxFields        = 25
	maxFieldNameLen  = 256
	maxFieldValueLen = 1024
	maxFooterLen     = 2048
	maxAuthorLen     = 256
	maxTotalEmbedLen = 6000
)

var (
	tagNewlineReplacer = strings.NewReplacer(
		"\r\n", " ",
		"\r", " ",
		"\n", " ",
	)

	tagLabelEscaper = strings.NewReplacer(
		`\`, `\\`,
		`[`, `\[`,
		`]`, `\]`,
	)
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
		for idx, send := range sends {
			if send == nil || len(send.Embeds) == 0 {
				continue
			}

			isFirstPage := idx == 0 && !in.SkipFirstPage
			enforceTotalLimit(&send.Embeds[0], in.Rendered, opts.TagsEnabled, isFirstPage)
		}

		bundles = append(bundles, Bundle{ID: in.ID, SourceKey: in.SourceKey, Sends: sends})
	}

	return bundles
}

func pages(r artworks.Rendered, footer string, opts Options) []*discord.MessageCreate {
	count := max(len(r.Images), 1)
	clampedFooter := truncateUTF16(footer, maxFooterLen)

	sends := make([]*discord.MessageCreate, 0, count)
	for ind := range count {
		eb := embeds.NewBuilder()
		eb.Title(pageTitle(r, ind)).URL(r.URL).Timestamp(r.Timestamp)

		if ind == 0 {
			firstPage(eb, r, clampedFooter, opts.TagsEnabled)
		} else if clampedFooter != "" {
			eb.Footer(clampedFooter, "")
		}

		if ind < len(r.Images) {
			pageImage(eb, r.Images[ind])
		}

		embed := eb.Finalize()
		embed.Fields = sanitizeFields(embed.Fields)

		send := &discord.MessageCreate{Embeds: []discord.Embed{embed}}

		if ind == 0 && len(r.Files) > 0 {
			send.Files = append(send.Files, r.Files...)
		}

		if ind < len(r.Images) && r.Images[ind].File != nil {
			send.Files = append(send.Files, r.Images[ind].File)
		}

		sends = append(sends, send)
	}

	return sends
}

func pageTitle(r artworks.Rendered, ind int) string {
	if len(r.Images) > 1 {
		suffix := fmt.Sprintf(pageSuffix, ind+1, len(r.Images))
		title := truncateUTF16(r.Title, maxTitleLen-utf16Len(suffix))

		return truncateUTF16(title+suffix, maxTitleLen)
	}

	return truncateUTF16(r.Title, maxTitleLen)
}

func firstPage(eb *embeds.Builder, r artworks.Rendered, footer string, tagsEnabled bool) {
	for _, field := range r.Fields {
		eb.AddField(field.Name, field.Value, field.Inline)
	}

	if desc := buildDescription(r, tagsEnabled, maxDescLen); desc != "" {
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

func buildDescription(r artworks.Rendered, tagsEnabled bool, maxUnits int) string {
	if maxUnits <= 0 {
		return ""
	}

	var tagsBlock string
	if tagsEnabled && len(r.Tags) > 0 {
		tagsBlock = formatTagsBlock(r.Tags, r.TagLinkTemplate, maxUnits)
	}

	if tagsBlock == "" {
		return truncateUTF16(r.Description, maxUnits)
	}

	if r.Description == "" {
		return tagsBlock
	}

	const sep = "\n\n"
	remaining := maxUnits - utf16Len(tagsBlock) - utf16Len(sep)
	if remaining <= 0 {
		return tagsBlock
	}

	return truncateUTF16(r.Description, remaining) + sep + tagsBlock
}

func formatTagsBlock(tags []string, linkTemplate string, maxUnits int) string {
	formatted := formatTags(tags, linkTemplate)
	if len(formatted) == 0 {
		return ""
	}

	header := tagsHeader + "\n"
	used := utf16Len(header)
	if used >= maxUnits {
		return ""
	}

	const sep = " • "
	sepLen := utf16Len(sep)

	var b strings.Builder
	b.WriteString(header)

	added := 0
	for _, tag := range formatted {
		need := utf16Len(tag)
		if added > 0 {
			need += sepLen
		}

		if used+need > maxUnits {
			break
		}

		if added > 0 {
			b.WriteString(sep)
		}

		b.WriteString(tag)
		used += need
		added++
	}

	if added == 0 {
		return ""
	}

	return b.String()
}

func formatTags(rawTags []string, linkTemplate string) []string {
	tags := make([]string, 0, len(rawTags))
	for _, raw := range rawTags {
		tag := strings.TrimSpace(tagNewlineReplacer.Replace(raw))
		if tag == "" {
			continue
		}

		if linkTemplate != "" {
			label := tagLabelEscaper.Replace(tag)
			escaped := url.PathEscape(tag)
			tags = append(tags, fmt.Sprintf(linkTemplate, label, escaped))
		} else {
			tags = append(tags, tag)
		}
	}

	return tags
}

func sanitizeFields(fields []discord.EmbedField) []discord.EmbedField {
	if len(fields) == 0 {
		return nil
	}

	out := make([]discord.EmbedField, 0, min(len(fields), maxFields))
	for _, field := range fields {
		if strings.TrimSpace(field.Name) == "" || strings.TrimSpace(field.Value) == "" {
			continue
		}

		field.Name = truncateUTF16(field.Name, maxFieldNameLen)
		field.Value = truncateUTF16(field.Value, maxFieldValueLen)
		out = append(out, field)

		if len(out) == maxFields {
			break
		}
	}

	return out
}

func enforceTotalLimit(embed *discord.Embed, r artworks.Rendered, tagsEnabled, isFirstPage bool) {
	over := embedUTF16Len(embed) - maxTotalEmbedLen
	if over <= 0 {
		return
	}

	if embed.Footer != nil && embed.Footer.Text != "" {
		budget := utf16Len(embed.Footer.Text) - over
		if budget <= 0 {
			embed.Footer = nil
		} else {
			embed.Footer.Text = truncateUTF16(embed.Footer.Text, budget)
		}

		over = embedUTF16Len(embed) - maxTotalEmbedLen
		if over <= 0 {
			return
		}
	}

	if embed.Description != "" {
		budget := min(maxDescLen, utf16Len(embed.Description)-over)
		switch {
		case budget <= 0:
			embed.Description = ""
		case isFirstPage:
			embed.Description = buildDescription(r, tagsEnabled, budget)
		default:
			embed.Description = truncateUTF16(embed.Description, budget)
		}

		over = embedUTF16Len(embed) - maxTotalEmbedLen
		if over <= 0 {
			return
		}
	}

	for over > 0 && len(embed.Fields) > 0 {
		last := embed.Fields[len(embed.Fields)-1]
		embed.Fields = embed.Fields[:len(embed.Fields)-1]
		over -= utf16Len(last.Name) + utf16Len(last.Value)
	}
}

func embedUTF16Len(embed *discord.Embed) int {
	total := utf16Len(embed.Title) + utf16Len(embed.Description)

	if embed.Author != nil {
		total += utf16Len(embed.Author.Name)
	}

	if embed.Footer != nil {
		total += utf16Len(embed.Footer.Text)
	}

	for _, field := range embed.Fields {
		total += utf16Len(field.Name) + utf16Len(field.Value)
	}

	return total
}

// Discord counts embed character limits in UTF-16 code units.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}

	return n
}

func truncateUTF16(s string, maxUnits int) string {
	if maxUnits <= 0 {
		return ""
	}

	if utf16Len(s) <= maxUnits {
		return s
	}

	if maxUnits == 1 {
		return "…"
	}

	limit := maxUnits - 1
	used := 0
	for i, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}

		if used+w > limit {
			prefix := s[:i]
			slashes := 0
			for j := len(prefix) - 1; j >= 0 && prefix[j] == '\\'; j-- {
				slashes++
			}

			if slashes%2 == 1 {
				prefix = prefix[:len(prefix)-1]
			}

			return prefix + "…"
		}

		used += w
	}

	return s
}

func decorate(sends []*discord.MessageCreate, opts Options) {
	for _, send := range sends {
		if send == nil || len(send.Embeds) == 0 {
			continue
		}

		if opts.Crosspost {
			if name := truncateUTF16(opts.AuthorName, maxAuthorLen); name != "" {
				send.Embeds[0].Author = &discord.EmbedAuthor{
					Name:    name,
					IconURL: opts.AuthorIconURL,
				}
			}
		} else if opts.Reference != nil {
			send.AllowedMentions = &discord.AllowedMentions{}
			send.MessageReference = opts.Reference
		}
	}
}
