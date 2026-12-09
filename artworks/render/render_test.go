package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/VTGare/boe-tea-go/artworks"
	"github.com/disgoorg/disgo/discord"
	"github.com/disgoorg/snowflake/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func testRendered() artworks.Rendered {
	return artworks.Rendered{
		Title:       "Art by Author",
		URL:         "https://example.com/a",
		Timestamp:   time.Date(2026, 9, 6, 12, 0, 0, 0, time.UTC),
		Images:      []artworks.RenderedImage{{Preview: "https://example.com/1.png"}},
		Description: "a description",
		AIGenerated: false,
	}
}

func testOptions() Options {
	return Options{
		TagsEnabled: true,
		Reference: &discord.MessageReference{
			GuildID:   new(snowflake.ID(1)),
			ChannelID: new(snowflake.ID(2)),
			MessageID: new(snowflake.ID(3)),
		},
	}
}

var _ = Describe("Pages", func() {
	It("leaves single images on one page", func() {
		bundles := Build([]Input{{ID: "a", Rendered: testRendered()}}, testOptions())

		Expect(bundles).To(HaveLen(1))
		Expect(bundles[0].ID).To(Equal("a"))
		Expect(bundles[0].Sends).To(HaveLen(1))

		embed := bundles[0].Sends[0].Embeds[0]
		Expect(embed.Title).To(Equal("Art by Author"))
		Expect(embed.URL).To(Equal("https://example.com/a"))
		Expect(embed.Image.URL).To(Equal("https://example.com/1.png"))
		Expect(embed.Description).To(Equal("a description"))
	})

	It("numbers each page and repeats the footer", func() {
		rendered := testRendered()
		rendered.Images = append(rendered.Images, artworks.RenderedImage{Preview: "https://example.com/2.png"})

		bundles := Build([]Input{{ID: "a", Footer: "quote", Rendered: rendered}}, testOptions())

		Expect(bundles[0].Sends).To(HaveLen(2))
		Expect(bundles[0].Sends[0].Embeds[0].Title).To(Equal("Art by Author | Page 1 / 2"))
		Expect(bundles[0].Sends[1].Embeds[0].Title).To(Equal("Art by Author | Page 2 / 2"))
		Expect(bundles[0].Sends[0].Embeds[0].Footer.Text).To(Equal("quote"))
		Expect(bundles[0].Sends[1].Embeds[0].Footer.Text).To(Equal("quote"))
	})

	It("still sends artwork without images", func() {
		rendered := testRendered()
		rendered.Images = nil

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		Expect(bundles).To(HaveLen(1))
		Expect(bundles[0].Sends).To(HaveLen(1))
		Expect(bundles[0].Sends[0].Embeds[0].Title).To(Equal("Art by Author"))
	})

	It("skips the first page when asked", func() {
		rendered := testRendered()
		rendered.Images = append(rendered.Images, artworks.RenderedImage{Preview: "https://example.com/2.png"})

		bundles := Build([]Input{{ID: "a", Rendered: rendered, SkipFirstPage: true}}, testOptions())

		Expect(bundles[0].Sends).To(HaveLen(1))
		Expect(bundles[0].Sends[0].Embeds[0].Title).To(Equal("Art by Author | Page 2 / 2"))
	})

	It("keeps files on the first page", func() {
		rendered := testRendered()
		rendered.Images = append(rendered.Images, artworks.RenderedImage{Preview: "https://example.com/2.png"})
		rendered.Files = []*discord.File{{Name: "v.mp4"}}

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		Expect(bundles[0].Sends[0].Files).To(HaveLen(1))
		Expect(bundles[0].Sends[1].Files).To(BeEmpty())
	})

	It("attaches per-page files to their own pages", func() {
		rendered := testRendered()
		rendered.Files = []*discord.File{{Name: "extra.mp4"}}
		rendered.Images = []artworks.RenderedImage{
			{Preview: "https://example.com/1.png", File: &discord.File{Name: "p1.mp4"}},
			{Preview: "https://example.com/2.png"},
			{File: &discord.File{Name: "p3.mp4"}},
		}

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		Expect(bundles[0].Sends).To(HaveLen(3))
		Expect(bundles[0].Sends[0].Files).To(HaveLen(2))
		Expect(bundles[0].Sends[0].Files[0].Name).To(Equal("extra.mp4"))
		Expect(bundles[0].Sends[0].Files[1].Name).To(Equal("p1.mp4"))
		Expect(bundles[0].Sends[1].Files).To(BeEmpty())
		Expect(bundles[0].Sends[2].Files).To(HaveLen(1))
		Expect(bundles[0].Sends[2].Files[0].Name).To(Equal("p3.mp4"))
	})
})

var _ = Describe("Fields and tags", func() {
	fields := []artworks.RenderedField{
		{Name: "Likes", Value: "3", Inline: true},
	}

	It("keeps fields on the first page only", func() {
		rendered := testRendered()
		rendered.Images = append(rendered.Images, artworks.RenderedImage{Preview: "https://example.com/2.png"})
		rendered.Fields = fields

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		Expect(bundles[0].Sends[0].Embeds[0].Fields).To(HaveLen(1))
		Expect(bundles[0].Sends[1].Embeds[0].Fields).To(BeEmpty())
	})

	It("links the original-quality image", func() {
		rendered := testRendered()
		rendered.Images = []artworks.RenderedImage{
			{Preview: "https://example.com/p1.png", Original: "https://example.com/o1.png"},
			{Preview: "https://example.com/p2.png", Original: "https://example.com/o2.png"},
			{Preview: "https://example.com/p3.png"},
		}
		rendered.Fields = fields

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		first := bundles[0].Sends[0].Embeds[0].Fields
		second := bundles[0].Sends[1].Embeds[0].Fields
		third := bundles[0].Sends[2].Embeds[0].Fields

		Expect(first).To(HaveLen(2))
		Expect(first[0].Name).To(Equal("Likes"))
		Expect(first[1].Name).To(Equal("Original quality"))
		Expect(first[1].Value).To(Equal("[Click here](https://example.com/o1.png)"))

		Expect(second).To(HaveLen(1))
		Expect(second[0].Name).To(Equal("Original quality"))
		Expect(second[0].Value).To(Equal("[Click here](https://example.com/o2.png)"))

		Expect(third).To(BeEmpty())
	})

	It("shows linked tags under the tags header", func() {
		rendered := testRendered()
		rendered.Description = ""
		rendered.Tags = []string{"tag1", "tag2"}
		rendered.TagLinkTemplate = "[%v](https://example.com/tags/%v)"

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		Expect(bundles[0].Sends[0].Embeds[0].Description).To(Equal(
			"**Tags:**\n[tag1](https://example.com/tags/tag1) • [tag2](https://example.com/tags/tag2)",
		))
	})

	It("shows plain tags after the description", func() {
		rendered := testRendered()
		rendered.Tags = []string{"tag1", "tag2"}

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		Expect(bundles[0].Sends[0].Embeds[0].Description).To(Equal(
			"a description\n\n**Tags:**\ntag1 • tag2",
		))
	})

	It("starts with tags when there is no description", func() {
		rendered := testRendered()
		rendered.Description = ""
		rendered.Tags = []string{"tag1"}
		rendered.TagLinkTemplate = "[%v](https://bsky.app/hashtag/%v)"

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		Expect(bundles[0].Sends[0].Embeds[0].Description).To(Equal(
			"**Tags:**\n[tag1](https://bsky.app/hashtag/tag1)",
		))
	})

	It("hides tags when disabled", func() {
		rendered := testRendered()
		rendered.Tags = []string{"tag1"}

		opts := testOptions()
		opts.TagsEnabled = false

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, opts)

		Expect(bundles[0].Sends[0].Embeds[0].Description).To(Equal("a description"))
	})

	It("warns about AI-generated artwork", func() {
		rendered := testRendered()
		rendered.AIGenerated = true

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		fields := bundles[0].Sends[0].Embeds[0].Fields
		Expect(fields).To(HaveLen(1))
		Expect(fields[0].Name).To(Equal("⚠️ Disclaimer"))
		Expect(fields[0].Value).To(Equal("This artwork is AI-generated."))
	})
})

var _ = Describe("Replies and crossposts", func() {
	It("keeps each artwork's pages together", func() {
		inputs := []Input{
			{ID: "a", Rendered: testRendered()},
			{ID: "b", Rendered: testRendered()},
		}

		bundles := Build(inputs, testOptions())

		Expect(bundles).To(HaveLen(2))
		Expect(bundles[0].ID).To(Equal("a"))
		Expect(bundles[1].ID).To(Equal("b"))
	})

	It("replies to the original message on every page", func() {
		rendered := testRendered()
		rendered.Images = append(rendered.Images, artworks.RenderedImage{Preview: "https://example.com/2.png"})

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		for _, send := range bundles[0].Sends {
			Expect(*send.MessageReference.MessageID).To(Equal(snowflake.ID(3)))
			Expect(send.AllowedMentions).NotTo(BeNil())
			Expect(send.Embeds[0].Author).To(BeNil())
		}
	})

	It("credits the crosspost author instead of replying", func() {
		opts := testOptions()
		opts.Crosspost = true
		opts.AuthorName = "posted by tester"
		opts.AuthorIconURL = "https://example.com/icon.png"

		bundles := Build([]Input{{ID: "a", Rendered: testRendered()}}, opts)

		embed := bundles[0].Sends[0].Embeds[0]
		Expect(embed.Author.Name).To(Equal("posted by tester"))
		Expect(bundles[0].Sends[0].MessageReference).To(BeNil())
	})
})

var _ = Describe("Escaping and embed limits", func() {
	It("escapes special characters in tag links and skips empty tags", func() {
		rendered := testRendered()
		rendered.Description = ""
		rendered.Tags = []string{"", "   ", "a b/c(d)[e]%f\\g"}
		rendered.TagLinkTemplate = "[%v](https://example.com/tags/%v)"

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		Expect(bundles[0].Sends[0].Embeds[0].Description).To(Equal(
			`**Tags:**` + "\n" + `[a b/c(d)\[e\]%f\\g](https://example.com/tags/a%20b%2Fc%28d%29%5Be%5D%25f%5Cg)`,
		))
	})

	It("flattens newlines inside tags before building markdown links", func() {
		rendered := testRendered()
		rendered.Description = ""
		rendered.Tags = []string{"line1\nline2", "win\r\nbreak", "cr\ronly", "\r\n"}
		rendered.TagLinkTemplate = "[%v](https://example.com/tags/%v)"

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		Expect(bundles[0].Sends[0].Embeds[0].Description).To(Equal(
			"**Tags:**\n[line1 line2](https://example.com/tags/line1%20line2) • [win break](https://example.com/tags/win%20break) • [cr only](https://example.com/tags/cr%20only)",
		))
	})

	It("trims footer before shrinking description or tags for the 6000 UTF-16 limit", func() {
		rendered := testRendered()
		rendered.Title = strings.Repeat("t", 256)
		rendered.Description = strings.Repeat("d", 3900)
		rendered.Tags = []string{"keepme"}
		rendered.TagLinkTemplate = "[%v](https://example.com/tags/%v)"
		rendered.Fields = []artworks.RenderedField{
			{Name: "Field", Value: strings.Repeat("v", 1000)},
		}

		bundles := Build([]Input{{ID: "a", Footer: strings.Repeat("f", 1200), Rendered: rendered}}, testOptions())
		embed := bundles[0].Sends[0].Embeds[0]

		Expect(embedUTF16Len(&embed)).To(BeNumerically("<=", maxTotalEmbedLen))
		Expect(embed.Description).To(HavePrefix(strings.Repeat("d", 3900)))
		Expect(embed.Description).To(ContainSubstring("[keepme](https://example.com/tags/keepme)"))
		Expect(embed.Footer).NotTo(BeNil())
		Expect(utf16Len(embed.Footer.Text)).To(BeNumerically("<", 1200))
	})

	It("strips a trailing odd run of backslashes when truncating", func() {
		Expect(truncateUTF16(`abc\*def`, 5)).To(Equal("abc…"))
		Expect(truncateUTF16(`abc\\*def`, 6)).To(Equal(`abc\\…`))
		Expect(truncateUTF16(`abc\\\*def`, 7)).To(Equal(`abc\\…`))
		Expect(truncateUTF16(`\*def`, 2)).To(Equal("…"))
	})

	It("preserves tags and shortens oversized descriptions", func() {
		rendered := testRendered()
		rendered.Description = strings.Repeat("x", 5000)
		rendered.Tags = []string{"alpha", "beta"}
		rendered.TagLinkTemplate = "[%v](https://example.com/tags/%v)"

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())
		desc := bundles[0].Sends[0].Embeds[0].Description

		Expect(utf16Len(desc)).To(BeNumerically("<=", maxDescLen))
		Expect(desc).To(HaveSuffix("\n\n**Tags:**\n[alpha](https://example.com/tags/alpha) • [beta](https://example.com/tags/beta)"))
		Expect(desc).To(ContainSubstring("…\n\n**Tags:**"))
	})

	It("truncates huge tags on whole-tag boundaries without breaking markdown links", func() {
		rendered := testRendered()
		rendered.Description = "short text"
		rendered.TagLinkTemplate = "[%v](https://example.com/tags/%v)"
		for i := range 200 {
			rendered.Tags = append(rendered.Tags, fmt.Sprintf("long_tag_name_%03d", i))
		}

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())
		desc := bundles[0].Sends[0].Embeds[0].Description

		Expect(utf16Len(desc)).To(BeNumerically("<=", maxDescLen))
		Expect(desc).To(ContainSubstring("**Tags:**\n[long_tag_name_000](https://example.com/tags/long_tag_name_000)"))
		Expect(desc).To(HaveSuffix(")"))
		Expect(strings.Count(desc, "[")).To(Equal(strings.Count(desc, "]")))
	})

	It("clamps oversized titles before appending page numbers", func() {
		rendered := testRendered()
		rendered.Title = strings.Repeat("😀", 200)
		rendered.Images = []artworks.RenderedImage{
			{Preview: "https://example.com/1.png"},
			{Preview: "https://example.com/2.png"},
		}

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())

		for idx, send := range bundles[0].Sends {
			title := send.Embeds[0].Title
			Expect(utf16Len(title)).To(BeNumerically("<=", maxTitleLen))
			Expect(title).To(HaveSuffix(fmt.Sprintf(" | Page %d / 2", idx+1)))
		}
	})

	It("drops empty fields, caps at 25 fields, and clamps field lengths", func() {
		rendered := testRendered()
		rendered.Fields = append(rendered.Fields,
			artworks.RenderedField{Name: "   ", Value: "v"},
			artworks.RenderedField{Name: "k", Value: ""},
		)
		for i := range 30 {
			rendered.Fields = append(rendered.Fields, artworks.RenderedField{
				Name:  fmt.Sprintf("f%d-%s", i, strings.Repeat("n", 300)),
				Value: strings.Repeat("v", 1200),
			})
		}

		bundles := Build([]Input{{ID: "a", Rendered: rendered}}, testOptions())
		fields := bundles[0].Sends[0].Embeds[0].Fields

		Expect(len(fields)).To(BeNumerically("<=", maxFields))
		for _, field := range fields {
			Expect(utf16Len(field.Name)).To(BeNumerically("<=", maxFieldNameLen))
			Expect(utf16Len(field.Value)).To(BeNumerically("<=", maxFieldValueLen))
		}
	})

	It("preserves tags when trimming description for the 6000 UTF-16 total limit", func() {
		rendered := testRendered()
		rendered.Title = strings.Repeat("t", 256)
		rendered.Description = strings.Repeat("d", 3800)
		rendered.Tags = []string{"keepme"}
		rendered.TagLinkTemplate = "[%v](https://example.com/tags/%v)"
		for i := range 2 {
			rendered.Fields = append(rendered.Fields, artworks.RenderedField{
				Name:  fmt.Sprintf("Field %d", i),
				Value: strings.Repeat("v", 1000),
			})
		}

		opts := testOptions()
		opts.Crosspost = true
		opts.AuthorName = strings.Repeat("a", 300)

		bundles := Build([]Input{{ID: "a", Footer: strings.Repeat("f", 500), Rendered: rendered}}, opts)
		embed := bundles[0].Sends[0].Embeds[0]

		Expect(utf16Len(embed.Author.Name)).To(Equal(maxAuthorLen))
		Expect(embedUTF16Len(&embed)).To(BeNumerically("<=", maxTotalEmbedLen))
		Expect(embed.Description).To(ContainSubstring("[keepme](https://example.com/tags/keepme)"))
	})

	It("trims description, footer, and trailing fields when total size still exceeds 6000", func() {
		rendered := testRendered()
		rendered.Title = strings.Repeat("t", 256)
		rendered.Description = strings.Repeat("d", 1000)
		for i := range 6 {
			rendered.Fields = append(rendered.Fields, artworks.RenderedField{
				Name:  fmt.Sprintf("Field %d", i),
				Value: strings.Repeat("v", 1000),
			})
		}

		opts := testOptions()
		opts.Crosspost = true
		opts.AuthorName = strings.Repeat("a", 256)

		bundles := Build([]Input{{ID: "a", Footer: strings.Repeat("f", 1500), Rendered: rendered}}, opts)
		embed := bundles[0].Sends[0].Embeds[0]

		Expect(embedUTF16Len(&embed)).To(BeNumerically("<=", maxTotalEmbedLen))
		Expect(embed.Description).To(BeEmpty())
		Expect(embed.Footer).To(BeNil())
		Expect(len(embed.Fields)).To(BeNumerically("<", 6))
	})
})
