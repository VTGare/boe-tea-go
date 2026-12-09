package bluesky_test

import (
	"testing"

	"github.com/VTGare/boe-tea-go/artworks/bluesky"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestBluesky(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Bluesky Suite")
}

var _ = DescribeTable(
	"Match Bluesky URL",
	func(url string, expectedID string, expectedResult bool) {
		provider := bluesky.New()

		id, ok := provider.Match(url)
		Expect(id).To(BeEquivalentTo(expectedID))
		Expect(ok).To(BeEquivalentTo(expectedResult))
	},
	Entry("Valid artwork", "https://bsky.app/profile/profile.bsky.social/post/1234", "profile.bsky.social:1234", true),
	Entry("Uppercase handle", "https://bsky.app/profile/Alice.Bsky.Social/post/1234", "alice.bsky.social:1234", true),
	Entry("Query params", "https://bsky.app/profile/profile.bsky.social/post/1234?iw=234", "profile.bsky.social:1234", true),
	Entry("Fragment", "https://bsky.app/profile/profile.bsky.social/post/1234#top", "profile.bsky.social:1234", true),
	Entry("did:plc URL", "https://bsky.app/profile/did:plc:ewvi7nxzyoun6zhxrhs64oiz/post/3kq2abc", "did:plc:ewvi7nxzyoun6zhxrhs64oiz:3kq2abc", true),
	Entry("percent-encoded did:plc URL", "https://bsky.app/profile/did%3Aplc%3Aewvi7nxzyoun6zhxrhs64oiz/post/3kq2abc", "did:plc:ewvi7nxzyoun6zhxrhs64oiz:3kq2abc", true),
	Entry("lowercase percent-encoded did:plc URL", "https://bsky.app/profile/did%3aplc%3aewvi7nxzyoun6zhxrhs64oiz/post/3kq2abc", "did:plc:ewvi7nxzyoun6zhxrhs64oiz:3kq2abc", true),
	Entry("did:web URL", "https://bsky.app/profile/did:web:example.com/post/3kq2abc", "did:web:example.com:3kq2abc", true),
	Entry("percent-encoded did:web URL", "https://bsky.app/profile/did%3Aweb%3Aexample.com/post/3kq2abc", "did:web:example.com:3kq2abc", true),
	Entry("did:web URL with port", "https://bsky.app/profile/did:web:example.com%3A8080/post/3kq2abc", "did:web:example.com%3A8080:3kq2abc", true),
	Entry("did:web URL with uppercase host and port", "https://bsky.app/profile/did:web:Example.COM%3A8080/post/3kq2abc", "did:web:example.com%3A8080:3kq2abc", true),
	Entry("percent-encoded did:web URL with lowercase port", "https://bsky.app/profile/did%3Aweb%3AExample.COM%3a8080/post/3kq2abc", "did:web:example.com%3A8080:3kq2abc", true),
	Entry("did:plc URL with query and fragment", "https://bsky.app/profile/did:plc:abc123/post/3kq2abc?ref=1#section", "did:plc:abc123:3kq2abc", true),
	Entry("Stray %3A in handle", "https://bsky.app/profile/alice%3Abob/post/1234", "", false),
	Entry("Stray %3A in did:plc identifier", "https://bsky.app/profile/did:plc:abc%3A123/post/3kq2abc", "", false),
	Entry("Invalid URL", "https://bsky.app/profile.bsky.social/post/1234", "", false),
	Entry("Different domain", "https://www.somethingelse.com/q98e9N", "", false),
	Entry("Ampersand in handle", "https://bsky.app/profile/alice.bsky.social&depth=10/post/1234", "", false),
	Entry("Query in handle", "https://bsky.app/profile/alice.bsky.social?x=1/post/1234", "", false),
	Entry("Fragment in handle", "https://bsky.app/profile/alice.bsky.social#x/post/1234", "", false),
	Entry("Whitespace in handle", "https://bsky.app/profile/alice bsky/post/1234", "", false),
	Entry("Path traversal in handle", "https://bsky.app/profile/../../etc/post/1234", "", false),
	Entry("Dot-dot in handle", "https://bsky.app/profile/alice..bob/post/1234", "", false),
	Entry("Ampersand after rkey", "https://bsky.app/profile/alice.bsky.social/post/1234&depth=10", "", false),
)
