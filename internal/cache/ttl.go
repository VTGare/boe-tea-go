package cache

import (
	"container/list"
	"sync"
	"time"
)

const (
	defaultMaxEntries = 1024
	maxExpiredScan    = 16
)

type ttlEntry[K comparable, V any] struct {
	key       K
	val       V
	expiresAt time.Time
}

// TTL is a bounded, thread-safe LRU cache with fixed per-entry expiration.
type TTL[K comparable, V any] struct {
	mu         sync.Mutex
	ttl        time.Duration
	maxEntries int
	now        func() time.Time
	items      map[K]*list.Element
	order      *list.List
}

func NewTTL[K comparable, V any](ttl time.Duration, maxEntries int) *TTL[K, V] {
	if maxEntries <= 0 {
		maxEntries = defaultMaxEntries
	}

	return &TTL[K, V]{
		ttl:        ttl,
		maxEntries: maxEntries,
		now:        time.Now,
		items:      make(map[K]*list.Element),
		order:      list.New(),
	}
}

func (c *TTL[K, V]) Get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		var zero V
		return zero, false
	}

	entry := elem.Value.(*ttlEntry[K, V])
	if !entry.expiresAt.IsZero() && !c.now().Before(entry.expiresAt) {
		c.removeElement(elem)
		var zero V
		return zero, false
	}

	c.order.MoveToFront(elem)
	return entry.val, true
}

func (c *TTL[K, V]) Set(key K, val V) {
	c.mu.Lock()
	defer c.mu.Unlock()

	var expiresAt time.Time
	if c.ttl > 0 {
		expiresAt = c.now().Add(c.ttl)
	}

	if elem, ok := c.items[key]; ok {
		entry := elem.Value.(*ttlEntry[K, V])
		entry.val = val
		entry.expiresAt = expiresAt
		c.order.MoveToFront(elem)
		return
	}

	if len(c.items) >= c.maxEntries && c.ttl > 0 {
		c.evictExpiredLocked()
	}

	for len(c.items) >= c.maxEntries {
		back := c.order.Back()
		if back == nil {
			break
		}
		c.removeElement(back)
	}

	elem := c.order.PushFront(&ttlEntry[K, V]{
		key:       key,
		val:       val,
		expiresAt: expiresAt,
	})
	c.items[key] = elem
}

func (c *TTL[K, V]) Delete(key K) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		return false
	}

	c.removeElement(elem)
	return true
}

func (c *TTL[K, V]) Take(key K) (V, bool) {
	return c.TakeIf(key, nil)
}

func (c *TTL[K, V]) TakeIf(key K, match func(V) bool) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.items[key]
	if !ok {
		var zero V
		return zero, false
	}

	entry := elem.Value.(*ttlEntry[K, V])
	if !entry.expiresAt.IsZero() && !c.now().Before(entry.expiresAt) {
		c.removeElement(elem)
		var zero V
		return zero, false
	}

	if match != nil && !match(entry.val) {
		var zero V
		return zero, false
	}

	c.removeElement(elem)
	return entry.val, true
}

func (c *TTL[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return len(c.items)
}

func (c *TTL[K, V]) evictExpiredLocked() {
	if c.ttl <= 0 {
		return
	}

	now := c.now()
	for elem, scanned := c.order.Back(), 0; elem != nil && scanned < maxExpiredScan; scanned++ {
		prev := elem.Prev()
		entry := elem.Value.(*ttlEntry[K, V])
		if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
			c.removeElement(elem)
		}
		elem = prev
	}
}

func (c *TTL[K, V]) removeElement(elem *list.Element) {
	entry := elem.Value.(*ttlEntry[K, V])
	delete(c.items, entry.key)
	c.order.Remove(elem)
}
