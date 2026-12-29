package server

import (
	"container/list"
	"sync"
)

// cache is a least-recently-used cache bounded by the total size of its values.
type cache struct {
	mu    sync.Mutex
	max   int
	size  int
	order *list.List // Most recently used first.
	items map[any]*list.Element
}

type cacheItem struct {
	key   any
	value any
	size  int
}

func newCache(max int) *cache {
	return &cache{max: max, order: list.New(), items: map[any]*list.Element{}}
}

func (c *cache) get(key any) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.order.MoveToFront(e)
	return e.Value.(*cacheItem).value, true
}

func (c *cache) add(key, value any, size int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if size > c.max {
		return
	}
	if e, ok := c.items[key]; ok {
		c.remove(e)
	}
	c.items[key] = c.order.PushFront(&cacheItem{key, value, size})
	c.size += size
	for c.size > c.max {
		c.remove(c.order.Back())
	}
}

func (c *cache) remove(e *list.Element) {
	it := c.order.Remove(e).(*cacheItem)
	delete(c.items, it.key)
	c.size -= it.size
}
