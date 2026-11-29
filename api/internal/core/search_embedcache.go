package core

import (
	"container/list"
	"strings"
	"sync"

	"github.com/pgvector/pgvector-go"
)

// The query embedding cache is per person: people repeat their own searches
// (the box, then Enter; a page reload; facets), and a cached vector skips
// the embedder's round trip. It is not shared between people, so how fast a
// search answers never says whether someone else searched the same words
// lately. Each person keeps their queryVecPerUser latest queries, and the
// queryVecUsers people who searched last are kept: at most 200 × 10 × 768
// floats ≈ 6 MB.
const (
	queryVecUsers   = 200
	queryVecPerUser = 10
)

// queryVecCaches holds each Service's caches (one Service in a server; tests
// make many, each with its own embedder).
var queryVecCaches sync.Map // *Service → *userVecCaches

// queryVecs is the cache of the person (or link visitor) who, for s.
func (s *Service) queryVecs(who string) *queryVecCache {
	c, ok := queryVecCaches.Load(s)
	if !ok {
		c, _ = queryVecCaches.LoadOrStore(s, &userVecCaches{})
	}
	return c.(*userVecCaches).of(who)
}

// queryVecWho names the cache a search's embedding belongs to.
func queryVecWho(a Actor) string {
	switch {
	case a.User != nil:
		return a.User.ID.String()
	case a.LinkID != nil:
		return "link:" + a.LinkID.String() + ":" + a.Visitor
	}
	return ""
}

// userVecCaches is an LRU of per-person caches; its zero value is ready.
type userVecCaches struct {
	mu  sync.Mutex
	ll  *list.List
	m   map[string]*list.Element
	max int // 0: queryVecUsers
}

type userVecEntry struct {
	who string
	c   *queryVecCache
}

func (u *userVecCaches) of(who string) *queryVecCache {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.m == nil {
		u.m, u.ll = map[string]*list.Element{}, list.New()
	}
	if e, ok := u.m[who]; ok {
		u.ll.MoveToFront(e)
		return e.Value.(*userVecEntry).c
	}
	c := &queryVecCache{max: queryVecPerUser}
	u.m[who] = u.ll.PushFront(&userVecEntry{who: who, c: c})
	limit := u.max
	if limit <= 0 {
		limit = queryVecUsers
	}
	for u.ll.Len() > limit {
		last := u.ll.Back()
		u.ll.Remove(last)
		delete(u.m, last.Value.(*userVecEntry).who)
	}
	return c
}

// queryVecCache is a small LRU of query embeddings, safe for concurrent
// use; its zero value is ready.
type queryVecCache struct {
	mu  sync.Mutex
	ll  *list.List
	m   map[string]*list.Element
	max int // 0: queryVecPerUser
}

type queryVecEntry struct {
	key string
	vec pgvector.Vector
}

// queryVecKey keys a vector by the embedder's model and the exact input
// (prefix and words), spaces collapsed and case folded: the model reads
// "Avengers  Tower" and "avengers tower" alike closely enough for search.
func queryVecKey(model, input string) string {
	return model + "\x00" + strings.Join(strings.Fields(strings.ToLower(input)), " ")
}

func (c *queryVecCache) get(key string) (pgvector.Vector, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		return pgvector.Vector{}, false
	}
	e, ok := c.m[key]
	if !ok {
		return pgvector.Vector{}, false
	}
	c.ll.MoveToFront(e)
	return e.Value.(*queryVecEntry).vec, true
}

func (c *queryVecCache) put(key string, v pgvector.Vector) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m, c.ll = map[string]*list.Element{}, list.New()
	}
	if e, ok := c.m[key]; ok {
		e.Value.(*queryVecEntry).vec = v
		c.ll.MoveToFront(e)
		return
	}
	c.m[key] = c.ll.PushFront(&queryVecEntry{key: key, vec: v})
	limit := c.max
	if limit <= 0 {
		limit = queryVecPerUser
	}
	for c.ll.Len() > limit {
		last := c.ll.Back()
		c.ll.Remove(last)
		delete(c.m, last.Value.(*queryVecEntry).key)
	}
}
