package artworks_test

import (
	"testing"

	"github.com/VTGare/boe-tea-go/artworks"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestArtworks(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Artworks Suite")
}

var _ = Describe("EscapeMarkdown", func() {
	DescribeTable("escapes markdown without corrupting percent signs or URLs",
		func(input, expected string) {
			Expect(artworks.EscapeMarkdown(input)).To(Equal(expected))
		},
		Entry("single percent", "100% done", "100% done"),
		Entry("format verbs", "50% off %s %d", "50% off %s %d"),
		Entry("markdown characters", `.-_|#~<>*\`+"`"+`[]`, `\.\-\_\|\#\~\<\>\*\\`+"\\`"+`\[\]`),
		Entry("masked link keeps URL intact",
			"[click here](https://example.com/a_b-c.png)",
			`\[click here\](https://example.com/a_b-c.png)`,
		),
		Entry("code fence",
			"```go\nfmt.Println()\n```",
			"\\`\\`\\`go\nfmt\\.Println()\n\\`\\`\\`",
		),
		Entry("backslash escaped markdown",
			`\*bold\* \_it\_`,
			`\\\*bold\\\* \\\_it\\\_`,
		),
		Entry("percent mixed with URL and markdown",
			"50% off *bold* _it_ ~strike~ `code` |pipe| \\slash https://example.com/a_b-c.png?x=1%202 100% done",
			"50% off \\*bold\\* \\_it\\_ \\~strike\\~ \\`code\\` \\|pipe\\| \\\\slash https://example.com/a_b-c.png?x=1%202 100% done",
		),
		Entry("multiple URLs across lines with percents",
			"100% check https://a.com/foo_bar-1.png\n50% more https://b.com/baz_2.jpg *end*",
			"100% check https://a.com/foo_bar-1.png\n50% more https://b.com/baz_2.jpg \\*end\\*",
		),
	)
})
