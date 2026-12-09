package bluesky

import (
	"net/http"
	"net/http/httptest"
	"net/url"

	"github.com/VTGare/boe-tea-go/artworks"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("Find", func() {
	var (
		server   *httptest.Server
		gotPath  string
		gotQuery url.Values
		provider *Bluesky
	)

	BeforeEach(func() {
		gotPath = ""
		gotQuery = nil

		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			gotQuery = r.URL.Query()

			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"thread":{"post":{"author":{"handle":"alice.bsky.social","displayName":"Alice"},"record":{"text":"hello"}}}}`))
		}))

		provider = New()
		provider.client = server.Client()
		provider.baseURL = server.URL
	})

	AfterEach(func() {
		server.Close()
	})

	DescribeTable("sends an escaped XRPC getPostThread request",
		func(id, wantURI, wantURL string) {
			art, err := provider.Find(id)

			Expect(err).NotTo(HaveOccurred())
			Expect(gotPath).To(Equal("/xrpc/app.bsky.feed.getPostThread"))
			Expect(gotQuery.Get("uri")).To(Equal(wantURI))
			Expect(gotQuery["depth"]).To(Equal([]string{"0"}))
			Expect(art.URL()).To(Equal(wantURL))
		},
		Entry("normal handle",
			"alice.bsky.social:3kq2abc",
			"at://alice.bsky.social/app.bsky.feed.post/3kq2abc",
			"https://bsky.app/profile/alice.bsky.social/post/3kq2abc",
		),
		Entry("did:plc",
			"did:plc:ewvi7nxzyoun6zhxrhs64oiz:3kq2abc",
			"at://did:plc:ewvi7nxzyoun6zhxrhs64oiz/app.bsky.feed.post/3kq2abc",
			"https://bsky.app/profile/did:plc:ewvi7nxzyoun6zhxrhs64oiz/post/3kq2abc",
		),
		Entry("did:web",
			"did:web:example.com:3kq2abc",
			"at://did:web:example.com/app.bsky.feed.post/3kq2abc",
			"https://bsky.app/profile/did:web:example.com/post/3kq2abc",
		),
		Entry("did:web with encoded port",
			"did:web:example.com%3A8080:3kq2abc",
			"at://did:web:example.com%3A8080/app.bsky.feed.post/3kq2abc",
			"https://bsky.app/profile/did:web:example.com%3A8080/post/3kq2abc",
		),
		Entry("escapes injected query parameters in ID",
			"alice&depth=99:3kq2abc",
			"at://alice&depth=99/app.bsky.feed.post/3kq2abc",
			"https://bsky.app/profile/alice&depth=99/post/3kq2abc",
		),
	)

	It("rejects malformed IDs without a colon separator", func() {
		_, err := provider.Find("nocolon")
		Expect(err).To(MatchError(artworks.ErrArtworkNotFound))
	})
})
