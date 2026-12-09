package cache

import (
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestCache(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Cache Suite")
}

var _ = Describe("TTL", func() {
	var (
		now time.Time
		c   *TTL[string, int]
	)

	BeforeEach(func() {
		now = time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
		c = NewTTL[string, int](10*time.Second, 3)
		c.now = func() time.Time { return now }
	})

	It("stores, retrieves, and deletes entries", func() {
		c.Set("a", 1)
		v, ok := c.Get("a")
		Expect(ok).To(BeTrue())
		Expect(v).To(Equal(1))
		Expect(c.Len()).To(Equal(1))

		Expect(c.Delete("a")).To(BeTrue())
		Expect(c.Delete("a")).To(BeFalse())

		_, ok = c.Get("a")
		Expect(ok).To(BeFalse())
		Expect(c.Len()).To(Equal(0))
	})

	It("expires entries without extending TTL on Get", func() {
		c.Set("a", 1)

		now = now.Add(6 * time.Second)
		v, ok := c.Get("a")
		Expect(ok).To(BeTrue())
		Expect(v).To(Equal(1))

		now = now.Add(4 * time.Second)
		_, ok = c.Get("a")
		Expect(ok).To(BeFalse())
		Expect(c.Len()).To(Equal(0))
	})

	It("evicts the least recently used entry when full", func() {
		c.Set("a", 1)
		c.Set("b", 2)
		c.Set("c", 3)

		// Touch "a" so "b" becomes least recently used.
		_, ok := c.Get("a")
		Expect(ok).To(BeTrue())

		c.Set("d", 4)
		Expect(c.Len()).To(Equal(3))

		_, ok = c.Get("b")
		Expect(ok).To(BeFalse())

		for key, want := range map[string]int{"a": 1, "c": 3, "d": 4} {
			got, ok := c.Get(key)
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(want))
		}
	})

	It("purges expired entries before evicting live entries", func() {
		c.Set("old", 1)
		now = now.Add(5 * time.Second)
		c.Set("mid", 2)
		c.Set("new", 3)

		now = now.Add(6 * time.Second) // "old" is expired, "mid" and "new" are live
		c.Set("fresh", 4)

		Expect(c.Len()).To(Equal(3))
		_, ok := c.Get("old")
		Expect(ok).To(BeFalse())

		for key, want := range map[string]int{"mid": 2, "new": 3, "fresh": 4} {
			got, ok := c.Get(key)
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(want))
		}
	})

	It("resets expiration when overwriting an existing key", func() {
		c.Set("a", 1)
		now = now.Add(8 * time.Second)
		c.Set("a", 2)

		now = now.Add(5 * time.Second)
		got, ok := c.Get("a")
		Expect(ok).To(BeTrue())
		Expect(got).To(Equal(2))
	})

	It("never expires entries or runs expiration scans when ttl is zero", func() {
		noTTL := NewTTL[string, int](0, 3)
		noTTL.now = func() time.Time {
			Fail("now should not be called when ttl <= 0")
			return time.Time{}
		}

		noTTL.Set("a", 1)
		noTTL.Set("b", 2)
		noTTL.Set("c", 3)

		for key, want := range map[string]int{"a": 1, "b": 2, "c": 3} {
			got, ok := noTTL.Get(key)
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(want))
		}

		// Touch "a" and "b" so "c" is LRU; inserting "d" should evict only "c".
		noTTL.Get("a")
		noTTL.Get("b")
		noTTL.Set("d", 4)

		Expect(noTTL.Len()).To(Equal(3))
		_, ok := noTTL.Get("c")
		Expect(ok).To(BeFalse())

		for key, want := range map[string]int{"a": 1, "b": 2, "d": 4} {
			got, ok := noTTL.Get(key)
			Expect(ok).To(BeTrue())
			Expect(got).To(Equal(want))
		}
	})

	It("caps expired scans at capacity instead of walking the whole cache", func() {
		capSize := maxExpiredScan + 2
		bounded := NewTTL[int, int](10*time.Second, capSize)
		bounded.now = func() time.Time { return now }

		// Insert key 0 early, then fill the rest with later-expiring entries.
		bounded.Set(0, 0)
		now = now.Add(5 * time.Second)
		for i := 1; i < capSize; i++ {
			bounded.Set(i, i)
		}

		// Move key 0 to the front so maxExpiredScan+1 live entries sit behind it.
		_, ok := bounded.Get(0)
		Expect(ok).To(BeTrue())

		// Key 0 is now expired at the front, beyond the tail probe window.
		now = now.Add(6 * time.Second)
		bounded.Set(999, 999)

		Expect(bounded.Len()).To(Equal(capSize))

		// Key 1 was at the tail and evicted by LRU instead of scanning to key 0.
		_, ok = bounded.Get(1)
		Expect(ok).To(BeFalse())

		got, ok := bounded.Get(999)
		Expect(ok).To(BeTrue())
		Expect(got).To(Equal(999))

		// Key 0 is still expired on Get.
		_, ok = bounded.Get(0)
		Expect(ok).To(BeFalse())
	})

	It("takes live entries once and evicts expired entries", func() {
		c.Set("live", 42)
		v, ok := c.Take("live")
		Expect(ok).To(BeTrue())
		Expect(v).To(Equal(42))
		Expect(c.Len()).To(Equal(0))

		_, ok = c.Take("live")
		Expect(ok).To(BeFalse())

		_, ok = c.Take("missing")
		Expect(ok).To(BeFalse())

		c.Set("stale", 7)
		now = now.Add(10 * time.Second)
		v, ok = c.Take("stale")
		Expect(ok).To(BeFalse())
		Expect(v).To(Equal(0))
		Expect(c.Len()).To(Equal(0))
	})

	It("takes conditionally with TakeIf and preserves non-matching entries", func() {
		c.Set("a", 10)

		v, ok := c.TakeIf("a", func(val int) bool { return val == 99 })
		Expect(ok).To(BeFalse())
		Expect(v).To(Equal(0))
		Expect(c.Len()).To(Equal(1))

		got, ok := c.Get("a")
		Expect(ok).To(BeTrue())
		Expect(got).To(Equal(10))

		v, ok = c.TakeIf("a", func(val int) bool { return val == 10 })
		Expect(ok).To(BeTrue())
		Expect(v).To(Equal(10))
		Expect(c.Len()).To(Equal(0))

		_, ok = c.Get("a")
		Expect(ok).To(BeFalse())
	})

	It("evicts expired entries on TakeIf without invoking the predicate", func() {
		c.Set("stale", 5)
		now = now.Add(10 * time.Second)

		called := false
		v, ok := c.TakeIf("stale", func(int) bool {
			called = true

			return true
		})

		Expect(ok).To(BeFalse())
		Expect(v).To(Equal(0))
		Expect(called).To(BeFalse())
		Expect(c.Len()).To(Equal(0))
	})
})

var _ = Describe("EmbedCache", func() {
	It("stores, fetches, and removes cached posts", func() {
		ec := NewEmbedCache()
		ec.Set("u1", "c1", "m1", true, &MessageInfo{ChannelID: "c1", MessageID: "m2"})

		post, ok := ec.Get("c1", "m1")
		Expect(ok).To(BeTrue())
		Expect(post.AuthorID).To(Equal("u1"))
		Expect(post.IsParent).To(BeTrue())
		Expect(post.Children).To(HaveLen(1))

		Expect(ec.Remove("c1", "m1")).To(BeTrue())
		Expect(ec.Remove("c1", "m1")).To(BeFalse())
	})

	It("claims cached posts once with Take", func() {
		ec := NewEmbedCache()
		ec.Set("u1", "c1", "m1", true, &MessageInfo{ChannelID: "c1", MessageID: "m2"})

		post, ok := ec.Take("c1", "m1")
		Expect(ok).To(BeTrue())
		Expect(post.AuthorID).To(Equal("u1"))

		_, ok = ec.Take("c1", "m1")
		Expect(ok).To(BeFalse())

		_, ok = ec.Get("c1", "m1")
		Expect(ok).To(BeFalse())
	})

	It("claims cached posts only for the matching author with TakeForAuthor", func() {
		ec := NewEmbedCache()
		ec.Set("u1", "c1", "m1", true, &MessageInfo{ChannelID: "c1", MessageID: "m2"})

		post, ok := ec.TakeForAuthor("c1", "m1", "other")
		Expect(ok).To(BeFalse())
		Expect(post).To(BeNil())

		// Non-author attempt leaves the entry intact.
		stillThere, ok := ec.Get("c1", "m1")
		Expect(ok).To(BeTrue())
		Expect(stillThere.AuthorID).To(Equal("u1"))

		post, ok = ec.TakeForAuthor("c1", "m1", "u1")
		Expect(ok).To(BeTrue())
		Expect(post.AuthorID).To(Equal("u1"))

		post, ok = ec.TakeForAuthor("c1", "m1", "u1")
		Expect(ok).To(BeFalse())
		Expect(post).To(BeNil())
	})
})
