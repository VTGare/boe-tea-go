package post

import (
	"github.com/VTGare/boe-tea-go/internal/cache"
	"github.com/disgoorg/snowflake/v2"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("CacheCrossposts", func() {
	const (
		origAuthor    snowflake.ID = 1001
		reactor       snowflake.ID = 2002
		origChannel   snowflake.ID = 3001
		origMessage   snowflake.ID = 4001
		origChildMsg  snowflake.ID = 4002
		crossChannel  snowflake.ID = 3002
		crossMessage1 snowflake.ID = 5001
		crossMessage2 snowflake.ID = 5002
	)

	It("caches crossposted messages under the reactor without overwriting the original entry", func() {
		ec := cache.NewEmbedCache()

		origChild := &cache.MessageInfo{
			ChannelID: origChannel.String(),
			MessageID: origChildMsg.String(),
		}
		CacheResult(ec, origAuthor, origChannel, origMessage, []*cache.MessageInfo{origChild})

		crossSent := []*cache.MessageInfo{
			{ChannelID: crossChannel.String(), MessageID: crossMessage1.String()},
			{ChannelID: crossChannel.String(), MessageID: crossMessage2.String()},
		}
		CacheCrossposts(ec, reactor, crossSent)

		parent, ok := ec.Get(origChannel.String(), origMessage.String())
		Expect(ok).To(BeTrue())
		Expect(parent.AuthorID).To(Equal(origAuthor.String()))
		Expect(parent.IsParent).To(BeTrue())
		Expect(parent.Children).To(Equal([]*cache.MessageInfo{origChild}))

		child, ok := ec.Get(origChannel.String(), origChildMsg.String())
		Expect(ok).To(BeTrue())
		Expect(child.AuthorID).To(Equal(origAuthor.String()))
		Expect(child.IsParent).To(BeFalse())

		for _, id := range []snowflake.ID{crossMessage1, crossMessage2} {
			cp, ok := ec.Get(crossChannel.String(), id.String())
			Expect(ok).To(BeTrue())
			Expect(cp.AuthorID).To(Equal(reactor.String()))
			Expect(cp.IsParent).To(BeFalse())
			Expect(cp.Children).To(BeEmpty())
		}
	})

	It("does not create a parent cache entry when none existed", func() {
		ec := cache.NewEmbedCache()

		CacheCrossposts(ec, reactor, []*cache.MessageInfo{
			{ChannelID: crossChannel.String(), MessageID: crossMessage1.String()},
		})

		_, ok := ec.Get(origChannel.String(), origMessage.String())
		Expect(ok).To(BeFalse())

		cp, ok := ec.Get(crossChannel.String(), crossMessage1.String())
		Expect(ok).To(BeTrue())
		Expect(cp.AuthorID).To(Equal(reactor.String()))
	})
})
