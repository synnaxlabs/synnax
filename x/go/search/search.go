// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package search is an in-memory full-text index. It matches each word of a query
// against the tokens of an entry exactly, by prefix, or, for a word of at least three
// runes, within one rune edit. The TypeScript search in X copies these rules, and
// x/testdata/search/vectors.json pins both.
package search

import (
	"math"
	"slices"
	"sync"
	"unicode/utf8"

	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/set"
)

// The match weights rank an exact word far above a prefix, and a prefix above a word
// within one edit. A match in secondary text scores one class lower: an exact word
// weighs as a prefix does in primary text.
const (
	exactWeight     = 100
	prefixWeight    = 10
	fuzzyWeight     = 1
	secondaryFactor = 10
)

const (
	// retainedScratches is how many idle search scratches an Index keeps.
	retainedScratches = 4
	// maxQueryWords is how many words of a term Search reads.
	maxQueryWords = 64
	// minFuzzyRunes is the shortest word matched within one edit. A shorter word is one
	// edit from every word of its length, so "2" would match "1".
	minFuzzyRunes = 3
)

// Index is a full-text index of entries keyed by K. It is safe for concurrent use.
type Index[K comparable] struct {
	// scratches holds idle search scratches. Unlike a sync.Pool, it keeps them across
	// garbage collections, since each is sized to every entry.
	scratches chan *scratch
	// mu guards every field below.
	mu      sync.RWMutex
	trie    trie
	ids     map[K]uint32
	entries []entry[K]
	free    []uint32
	// secondary counts the entries that hold secondary text.
	secondary int
}

// entry holds one term for each unique token of its key: the primary tokens in sorted
// order, then the secondary tokens in sorted order, whose terms carry secondaryBit.
type entry[K comparable] struct {
	key   K
	terms []term
}

// term places an entry in a token node. pos is the index of the entry's posting in
// that node.
type term struct {
	node uint32
	pos  uint32
}

// scratch is the state of one search. slots maps an entry id to one plus the index of
// its match, or to 0 when the entry has not matched.
type scratch struct {
	slots   []uint32
	matches []match
	fuzzy   []uint32
	ranked  []uint64
}

// match is how one entry matches a search. word is one plus the index of the last query
// word the entry matched. In an index that holds secondary text, primaryMatched counts
// the words that the primary text of the entry matches, in any match class, and
// primaryWord is one plus the index of the last such word.
type match struct {
	id             uint32
	score          int32
	matched        uint16
	word           uint16
	primaryMatched uint16
	primaryWord    uint16
}

// A query word count fits in the 16-bit counts of a match.
const _ uint16 = maxQueryWords

// New returns an empty Index.
func New[K comparable]() *Index[K] {
	return &Index[K]{
		scratches: make(chan *scratch, retainedScratches),
		trie:      newTrie(),
		ids:       make(map[K]uint32),
	}
}

// Text is the text of one key: its primary text, and the secondary text whose matches
// rank below the same matches in primary text.
type Text struct{ Primary, Secondary []string }

// Set indexes key under the tokens of text, replacing the tokens it held before.
func (idx *Index[K]) Set(key K, text ...string) {
	idx.SetText(key, Text{Primary: text})
}

// SetText indexes key under the tokens of text, replacing the tokens it held before.
// Ties between matches break on the count of primary tokens alone. A token in both
// texts counts as primary.
func (idx *Index[K]) SetText(key K, text Text) {
	tokens := sortedTokens(text.Primary)
	var extra []string
	if len(text.Secondary) > 0 {
		extra = slices.DeleteFunc(sortedTokens(text.Secondary), func(tok string) bool {
			_, found := slices.BinarySearch(tokens, tok)
			return found
		})
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	id, ok := idx.ids[key]
	if ok {
		if idx.holds(id, tokens, extra) {
			return
		}
		idx.unlink(id)
	} else {
		id = idx.alloc(key)
	}
	e := &idx.entries[id]
	e.terms = slices.Grow(e.terms, len(tokens)+len(extra))
	idx.link(id, tokens, 0)
	if len(extra) > 0 {
		idx.link(id, extra, secondaryBit)
		idx.secondary++
	}
}

// sortedTokens returns the unique tokens of texts in sorted order.
func sortedTokens(texts []string) []string {
	var tokens []string
	if len(texts) == 1 {
		tokens = tokenize(texts[0])
	} else {
		for _, t := range texts {
			tokens = append(tokens, tokenize(t)...)
		}
	}
	slices.Sort(tokens)
	return slices.Compact(tokens)
}

// link appends a term and a posting for each of tokens to the entry at id. flag marks
// the slot of each posting.
func (idx *Index[K]) link(id uint32, tokens []string, flag uint32) {
	e := &idx.entries[id]
	for _, tok := range tokens {
		n := idx.trie.insert(tok)
		postings := &idx.trie.node(n).postings
		e.terms = append(
			e.terms,
			term{node: n, pos: xmath.MustNarrow[uint32](len(*postings)) | flag},
		)
		*postings = append(
			*postings,
			posting{id: id, slot: xmath.MustNarrow[uint32](len(e.terms)-1) | flag},
		)
	}
}

// Delete removes key from the index. It does nothing if key is not indexed.
func (idx *Index[K]) Delete(key K) {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	id, ok := idx.ids[key]
	if !ok {
		return
	}
	idx.unlink(id)
	delete(idx.ids, key)
	var zero K
	idx.entries[id].key = zero
	idx.free = append(idx.free, id)
}

// Query is a search of an [Index].
type Query[K comparable] struct {
	// Term is the text to match. Only its first 64 words count.
	Term string
	// Except, when non-nil, leaves out the keys for which it returns true. It leaves
	// them out before the search checks whether the primary text of any entry matches
	// every word.
	Except func(K) bool
	// Limit is the maximum number of keys to return. Zero returns every key.
	Limit int
	// NoTypos is true when a word matches only a whole word or the start of one, never
	// a word within one edit.
	NoTypos bool
}

// Search returns the entries that match every word of q.Term in their primary or
// secondary text, closest match first, when the primary text of some entry matches
// every word. Otherwise, it returns the entries that match any word.
func (idx *Index[K]) Search(q Query[K]) Result[K] {
	words := tokenize(firstWords(q.Term, maxQueryWords))
	if len(words) == 0 {
		return Result[K]{}
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if idx.secondary > 0 {
		return idx.searchWeighted(q, words)
	}
	s := idx.matchWords(words, q.NoTypos)
	complete := false
	for _, m := range s.matches {
		if int(m.matched) == len(words) && idx.kept(m.id, q.Except) {
			s.ranked = append(s.ranked, idx.rank(m.id, m.score))
			complete = true
		}
	}
	if !complete {
		for _, m := range s.matches {
			if idx.kept(m.id, q.Except) {
				s.ranked = append(s.ranked, idx.rank(m.id, m.score))
			}
		}
	}
	slices.Sort(s.ranked)
	res := idx.resultOf(s.ranked[:limited(len(s.ranked), q.Limit)])
	res.complete = complete
	idx.release(s)
	return res
}

// Matches reports whether every word of term matches a word of text by the rules of
// Index. A term with no words matches any text.
func Matches(term string, text ...string) bool {
	words := tokenize(firstWords(term, maxQueryWords))
	if len(words) == 0 {
		return true
	}
	idx := New[struct{}]()
	idx.Set(struct{}{}, text...)
	matches := idx.matchWords(words, false).matches
	return len(matches) > 0 && int(matches[0].matched) == len(words)
}

// Match returns the tiers of the entries that match term, leaving out the keys for
// which except returns true. A nil except leaves out nothing. Gate applies a limit
// after the full-match check. When the primary text of some entry matches every word,
// Gate reads the other matches only if it needs them.
func (idx *Index[K]) Match(term string, except func(K) bool) Tiers[K] {
	words := tokenize(firstWords(term, maxQueryWords))
	if len(words) == 0 {
		return Tiers[K]{}
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	s := idx.matchWords(words, false)
	defer idx.release(s)
	n, weighted, complete := len(words), idx.secondary > 0, false
	for _, m := range s.matches {
		if int(m.matched) == n && idx.kept(m.id, except) {
			s.ranked = append(s.ranked, idx.rankOf(m))
			complete = complete || !weighted || int(m.primaryMatched) == n
		}
	}
	slices.Sort(s.ranked)
	t := Tiers[K]{full: idx.resultOf(s.ranked)}
	if weighted {
		t.primary = make([]bool, len(s.ranked))
		for i, r := range s.ranked {
			t.primary[i] = int(
				s.matches[s.slots[uint32(r&math.MaxUint32)]-1].primaryMatched,
			) == n
		}
	}
	if complete {
		t.matchRest = func(refused set.Set[K]) Result[K] {
			return idx.matchRest(words, refused, except)
		}
		return t
	}
	s.ranked = s.ranked[:0]
	t.rest = idx.restOf(s, nil, except)
	return t
}

// matchRest returns the entries that match some word and whose keys are not in refused,
// leaving out the keys that except refuses.
func (idx *Index[K]) matchRest(
	words []string,
	refused set.Set[K],
	except func(K) bool,
) Result[K] {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	s := idx.matchWords(words, false)
	defer idx.release(s)
	return idx.restOf(s, refused, except)
}

// restOf returns the matches in s whose keys are not in refused, leaving out the keys
// that except refuses. The caller holds idx.mu, and s holds no ranked matches.
func (idx *Index[K]) restOf(
	s *scratch,
	refused set.Set[K],
	except func(K) bool,
) Result[K] {
	for _, m := range s.matches {
		if !refused.Contains(idx.entries[m.id].key) && idx.kept(m.id, except) {
			s.ranked = append(s.ranked, idx.rankOf(m))
		}
	}
	slices.Sort(s.ranked)
	return idx.resultOf(s.ranked)
}

// matchWords returns a scratch that holds the matches of each word, weighted when the
// index holds secondary text. A word matches no word within one edit when noTypos is
// true. The caller holds idx.mu and passes the scratch to release.
func (idx *Index[K]) matchWords(words []string, noTypos bool) *scratch {
	s := idx.scratch()
	if n := len(idx.entries) - len(s.slots); n > 0 {
		s.slots = append(s.slots, make([]uint32, n)...)
	}
	for i, word := range words {
		fuzzy := !noTypos && utf8.RuneCountInString(word) >= minFuzzyRunes
		if idx.secondary > 0 {
			s.matchWeighted(&idx.trie, word, uint16(i+1), fuzzy)
		} else {
			s.match(&idx.trie, word, uint16(i+1), fuzzy)
		}
	}
	return s
}

// resultOf returns the keys and ranks of the packed ranks of ranked, in order.
func (idx *Index[K]) resultOf(ranked []uint64) Result[K] {
	res := Result[K]{Keys: make([]K, len(ranked)), ranks: make([]uint32, len(ranked))}
	for i, r := range ranked {
		res.Keys[i] = idx.entries[uint32(r&math.MaxUint32)].key
		res.ranks[i] = uint32(r >> 32)
	}
	return res
}

// release clears s and keeps it for a later search, unless enough scratches are idle.
func (idx *Index[K]) release(s *scratch) {
	for _, m := range s.matches {
		s.slots[m.id] = 0
	}
	s.matches, s.ranked = s.matches[:0], s.ranked[:0]
	select {
	case idx.scratches <- s:
	default:
	}
}

// searchWeighted is Search for an index that holds secondary text, with words already
// read and the read lock held. Search keeps the plain loop, so that an index with no
// secondary text pays nothing for weighting.
func (idx *Index[K]) searchWeighted(q Query[K], words []string) Result[K] {
	s := idx.matchWords(words, q.NoTypos)
	defer idx.release(s)
	complete, full := false, 0
	for _, m := range s.matches {
		if !idx.kept(m.id, q.Except) {
			continue
		}
		s.ranked = append(s.ranked, idx.rankWeighted(m.id, m.score))
		if int(m.matched) == len(words) {
			full++
		}
		complete = complete || int(m.primaryMatched) == len(words)
	}
	isFull := func(r uint64) bool {
		id := uint32(r & math.MaxUint32)
		return int(s.matches[s.slots[id]-1].matched) == len(words)
	}
	if complete {
		s.ranked = slices.DeleteFunc(
			s.ranked,
			func(r uint64) bool { return !isFull(r) },
		)
	}
	slices.Sort(s.ranked)
	res := Result[K]{complete: complete}
	res.Keys, res.ranks = idx.keysOf(s.ranked, limited(len(s.ranked), q.Limit), nil)
	// A merge with a complete result keeps only the full matches, so they are kept
	// apart from the limit that the partial matches fill.
	if !complete && full > 0 {
		res.fullKeys, res.fullRanks = idx.keysOf(
			s.ranked,
			limited(full, q.Limit),
			isFull,
		)
	}
	return res
}

// keysOf returns the keys and ranks of the first n packed ranks of ranked that keep
// accepts. A nil keep accepts every rank.
func (idx *Index[K]) keysOf(
	ranked []uint64,
	n int,
	keep func(uint64) bool,
) ([]K, []uint32) {
	keys, ranks := make([]K, 0, n), make([]uint32, 0, n)
	for _, r := range ranked {
		if len(keys) == n {
			break
		}
		if keep == nil || keep(r) {
			keys = append(keys, idx.entries[uint32(r&math.MaxUint32)].key)
			ranks = append(ranks, uint32(r>>32))
		}
	}
	return keys, ranks
}

// scratch returns an idle scratch, or a new one when none is idle.
func (idx *Index[K]) scratch() *scratch {
	select {
	case s := <-idx.scratches:
		return s
	default:
		return new(scratch)
	}
}

func (idx *Index[K]) kept(id uint32, except func(K) bool) bool {
	return except == nil || !except(idx.entries[id].key)
}

// rank packs the rank of an entry in its high 32 bits and its id in its low 32 bits,
// so the packed values sort by rank, then by id.
func (idx *Index[K]) rank(id uint32, score int32) uint64 {
	return uint64(newRank(score, len(idx.entries[id].terms)))<<32 | uint64(id)
}

// rankWeighted packs the rank of an entry as rank does, counting only its primary
// tokens.
func (idx *Index[K]) rankWeighted(id uint32, score int32) uint64 {
	terms := idx.entries[id].terms
	tokens := len(terms)
	if i := slices.IndexFunc(terms, isSecondary); i >= 0 {
		tokens = i
	}
	return uint64(newRank(score, tokens))<<32 | uint64(id)
}

// rankOf returns the packed rank of m: weighted when the index holds secondary text, as
// Search ranks it.
func (idx *Index[K]) rankOf(m match) uint64 {
	if idx.secondary > 0 {
		return idx.rankWeighted(m.id, m.score)
	}
	return idx.rank(m.id, m.score)
}

func isSecondary(t term) bool { return t.pos&secondaryBit != 0 }

// match adds the entries that match word, the word at index w-1 of the query. It adds
// exact matches before prefixes, and prefixes before fuzzy matches, so the first match
// of an entry for a word is its best. It adds fuzzy matches only when fuzzy is true.
func (s *scratch) match(t *trie, word string, w uint16, fuzzy bool) {
	exact := t.find(root, word)
	if exact != none {
		s.add(t, exact, exactWeight, w)
		for _, e := range t.node(exact).edges {
			s.addTree(t, e.node, w)
		}
	}
	if !fuzzy {
		return
	}
	s.fuzzy = t.fuzzy(root, word, s.fuzzy[:0])
	for _, n := range s.fuzzy {
		// The exact node and its children already count as exact and prefix matches,
		// and the exact node can hold many postings.
		if exact == none || (n != exact && t.node(n).parent != exact) {
			s.add(t, n, fuzzyWeight, w)
		}
	}
}

func (s *scratch) addTree(t *trie, n uint32, w uint16) {
	s.add(t, n, prefixWeight, w)
	for _, e := range t.node(n).edges {
		s.addTree(t, e.node, w)
	}
}

// addMatch adds a match for the entry at id and returns its slot. Inlined, its overflow
// check slows the loops that call it, which mostly visit entries that have a slot.
//
//go:noinline
func (s *scratch) addMatch(id uint32) uint32 {
	s.matches = append(s.matches, match{id: id})
	slot := xmath.MustNarrow[uint32](len(s.matches))
	s.slots[id] = slot
	return slot
}

func (s *scratch) add(t *trie, n uint32, weight int32, w uint16) {
	for _, p := range t.node(n).postings {
		slot := s.slots[p.id]
		if slot == 0 {
			slot = s.addMatch(p.id)
		}
		if m := &s.matches[slot-1]; m.word != w {
			m.score, m.matched, m.word = m.score+weight, m.matched+1, w
		}
	}
}

// matchWeighted adds the entries that match word as match does, in an index that holds
// secondary text. A secondary match scores one class lower, so it visits the classes in
// descending score: exact primary, then exact secondary and prefix primary, then prefix
// secondary and fuzzy primary, then fuzzy secondary. The first visit of an entry for a
// word is then its best.
func (s *scratch) matchWeighted(t *trie, word string, w uint16, fuzzy bool) {
	exact := t.find(root, word)
	s.fuzzy = s.fuzzy[:0]
	if fuzzy {
		s.fuzzy = slices.DeleteFunc(t.fuzzy(root, word, s.fuzzy), func(n uint32) bool {
			return exact != none && (n == exact || t.node(n).parent == exact)
		})
	}
	const secondary, primary = true, false
	if exact != none {
		s.addOnly(t, exact, exactWeight, w, primary)
		s.addOnly(t, exact, exactWeight/secondaryFactor, w, secondary)
		for _, e := range t.node(exact).edges {
			s.addTreeOnly(t, e.node, prefixWeight, w, primary)
		}
		for _, e := range t.node(exact).edges {
			s.addTreeOnly(t, e.node, prefixWeight/secondaryFactor, w, secondary)
		}
	}
	for _, n := range s.fuzzy {
		s.addOnly(t, n, fuzzyWeight, w, primary)
	}
	for _, n := range s.fuzzy {
		s.addOnly(t, n, fuzzyWeight/secondaryFactor, w, secondary)
	}
}

// addTreeOnly adds the postings of n and of every node below it as addOnly does.
func (s *scratch) addTreeOnly(
	t *trie,
	n uint32,
	weight int32,
	w uint16,
	secondary bool,
) {
	s.addOnly(t, n, weight, w, secondary)
	for _, e := range t.node(n).edges {
		s.addTreeOnly(t, e.node, weight, w, secondary)
	}
}

// addOnly adds the postings of n whose token is secondary when secondary is true, and
// primary otherwise. A primary posting counts word w as a primary match, also when the
// entry already matched w in secondary text.
func (s *scratch) addOnly(t *trie, n uint32, weight int32, w uint16, secondary bool) {
	for _, p := range t.node(n).postings {
		if (p.slot&secondaryBit != 0) != secondary {
			continue
		}
		slot := s.slots[p.id]
		if slot == 0 {
			slot = s.addMatch(p.id)
		}
		m := &s.matches[slot-1]
		if m.word != w {
			m.score, m.matched, m.word = m.score+weight, m.matched+1, w
		}
		if !secondary && m.primaryWord != w {
			m.primaryMatched, m.primaryWord = m.primaryMatched+1, w
		}
	}
}

// holds reports whether the entry at id holds exactly the primary tokens and the
// secondary tokens extra, each sorted and unique.
func (idx *Index[K]) holds(id uint32, tokens, extra []string) bool {
	terms := idx.entries[id].terms
	if len(terms) != len(tokens)+len(extra) {
		return false
	}
	for i, tok := range tokens {
		if isSecondary(terms[i]) || idx.trie.find(root, tok) != terms[i].node {
			return false
		}
	}
	for i, tok := range extra {
		tm := terms[len(tokens)+i]
		if !isSecondary(tm) || idx.trie.find(root, tok) != tm.node {
			return false
		}
	}
	return true
}

func (idx *Index[K]) alloc(key K) uint32 {
	var id uint32
	if n := len(idx.free); n > 0 {
		id, idx.free = idx.free[n-1], idx.free[:n-1]
	} else {
		id = xmath.MustNarrow[uint32](len(idx.entries))
		idx.entries = append(idx.entries, entry[K]{})
	}
	idx.entries[id].key = key
	idx.ids[key] = id
	return id
}

// unlink removes every posting of the entry at id. Each removal moves the last posting
// of the node into the freed position, so it runs in constant time.
func (idx *Index[K]) unlink(id uint32) {
	e := &idx.entries[id]
	if n := len(e.terms); n > 0 && isSecondary(e.terms[n-1]) {
		idx.secondary--
	}
	for _, tm := range e.terms {
		pos := tm.pos &^ secondaryBit
		n := idx.trie.node(tm.node)
		last := len(n.postings) - 1
		moved := n.postings[last]
		n.postings[pos] = moved
		mt := &idx.entries[moved.id].terms[moved.slot&^secondaryBit]
		mt.pos = pos | mt.pos&secondaryBit
		n.postings = n.postings[:last]
		if last == 0 {
			n.postings = nil
			idx.trie.prune(tm.node)
		}
	}
	e.terms = e.terms[:0]
}
