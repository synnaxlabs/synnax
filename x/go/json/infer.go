// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package json

import (
	"bytes"
	"cmp"
	"encoding/json/jsontext"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/synnaxlabs/x/errors"
	xmath "github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

const (
	// maxEnumLabels is the most distinct strings of a field that infers as an enum.
	maxEnumLabels = 16
	// maxEnumLabelLength is the longest string, in bytes, of a field that infers as an
	// enum.
	maxEnumLabelLength = 64
	// maxInferredFields is the most fields and containers that one shape holds.
	maxInferredFields = 1024
	// maxClusters is the most clusters of documents that one source splits into.
	maxClusters = 16
	// maxFieldSets is the most sets of fields of one source that split compares.
	maxFieldSets = 256
	// maxSampleLength is the longest Sample, in bytes, of an InferredField.
	maxSampleLength = 64
	// maxInferDepth is the most objects that a value of an inferred document nests in.
	maxInferDepth = 64
	// maxInferValues is the most scalars and containers of an inferred document.
	maxInferValues = 4096
	// maxInferPointerBytes is the most bytes of pointer text that inference builds for
	// one document.
	maxInferPointerBytes = 4 << 20
)

var (
	errTooDeep = errors.Newf(
		"document nests deeper than %d objects", maxInferDepth,
	)
	errTooManyValues = errors.Newf(
		"document holds more than %d scalars and containers", maxInferValues,
	)
	errPointersTooLong = errors.Newf(
		"pointers of document are longer than %d bytes", maxInferPointerBytes,
	)
)

// Document is one sampled JSON document.
type Document struct {
	// Source is where the document came from, such as a record key or a topic.
	Source string
	// Data is the JSON text of the document.
	Data []byte
	// Time is when the document was written. Zero selects the time of inference.
	Time telem.TimeStamp
}

// Infer returns the shapes of docs, which are in the order that each source wrote them,
// and for each document, true when it is one JSON value.
//   - The documents of a source that hold the same fields and containers are one
//     cluster. A cluster whose fields and containers are all in one widest cluster
//     joins it, so a field that some documents lack does not split a cluster. A source
//     with more than 16 clusters or 256 sets of fields is one cluster.
//   - A document with no fields joins the one widest cluster of its source, or no
//     cluster, whatever containers it holds.
//   - The clusters of every source that hold the same fields and containers share a
//     shape.
//   - A shape's present field is its first field, other than the whole document, that
//     every one of its documents holds and that no other shape of its sources holds.
//     When no field can be, it is the first such container. A shape that is the only
//     shape of each of its sources has none. The clusters of a source whose shapes have
//     none merge into one, so each source has at most one shape with none.
//   - A field is a JSON pointer to a scalar. Arrays and nulls give no field. A field is
//     optional when some documents of its shape lack it.
//   - A container is a JSON pointer, other than the whole document, to an array, or to
//     an object that holds no field or container, such as {} or {"code":null}.
//     Inference reads nothing inside an array.
//   - Number kinds widen across documents: integer, then unsigned, then float. The JSON
//     type of most values wins.
//   - A field of only strings that repeats 2 to 16 values of at most 64 bytes gives an
//     enum.
//   - A field's sample is the start of its last value.
//   - A field whose name suggests a time and whose values all fit one format near the
//     document time gives a timestamp. Unix units come from the magnitude.
//   - The index is the timestamp nearest the document time that rises in each source.
//
// A document that is not JSON gives no fields, and a source with no JSON document gives
// no shape. A document whose objects nest deeper than 64, that holds more than 4096
// scalars and containers, or whose pointers are longer than 4 MiB in total counts as
// not JSON.
func Infer(docs []Document) ([]Shape, []bool) {
	now := telem.Now()
	var (
		sources []*inferSource
		byName  = make(map[string]*inferSource)
		isJSON  = make([]bool, len(docs))
	)
	for i, doc := range docs {
		parsed, err := parseDocument(doc.Data)
		if err != nil {
			continue
		}
		isJSON[i] = true
		src, ok := byName[doc.Source]
		if !ok {
			src = newInferSource(doc.Source, math.MaxInt)
			byName[doc.Source] = src
			sources = append(sources, src)
		}
		parsed.time = doc.Time
		if parsed.time <= 0 {
			parsed.time = now
		}
		src.add(parsed)
	}
	groups := infer(sources)
	shapes := make([]Shape, len(groups))
	for i, g := range groups {
		shapes[i] = g.shape()
	}
	return shapes, isJSON
}

// infer returns the groups of the documents of sources.
func infer(sources []*inferSource) []*inferGroup {
	clusters := make([][]cluster, len(sources))
	for i, src := range sources {
		clusters[i] = src.split()
	}
	for {
		groups, of := group(sources, clusters)
		findPresent(groups, of)
		if !mergeUnmarked(sources, clusters, groups, of) {
			return groups
		}
	}
}

// group returns the groups of clusters, where the clusters that hold the same fields
// share a group, and of, which holds the group of each cluster of each source.
func group(sources []*inferSource, clusters [][]cluster) ([]*inferGroup, [][]int) {
	var (
		groups []*inferGroup
		byKey  = make(map[string]int)
		of     = make([][]int, len(sources))
	)
	for i, src := range sources {
		of[i] = make([]int, len(clusters[i]))
		for k, c := range clusters[i] {
			g, ok := byKey[c.key]
			if !ok {
				g = len(groups)
				byKey[c.key] = g
				groups = append(groups, newInferGroup())
			}
			groups[g].sources = append(groups[g].sources, src.name)
			groups[g].merge(src, c.sets)
			of[i][k] = g
		}
	}
	return groups, of
}

// findPresent sets the present pointer of each group. A present pointer is not at,
// above, or inside a field or container of another group of its sources, so the present
// rules of a source never nest.
func findPresent(groups []*inferGroup, of [][]int) {
	others := sharers(groups, of)
	above := make([]set.Set[string], len(groups))
	for i, g := range groups {
		above[i] = g.above()
	}
	for i, g := range groups {
		g.present = nil
		if len(others[i]) == 0 {
			continue
		}
		g.present = g.presentPointer(func(p Pointer) bool {
			for o := range others[i] {
				if groups[o].nests(p, above[o]) {
					return false
				}
			}
			return true
		})
	}
}

// sharers returns, for each group, the other groups that share a source with it.
func sharers(groups []*inferGroup, of [][]int) []set.Set[int] {
	others := make([]set.Set[int], len(groups))
	for i := range others {
		others[i] = make(set.Set[int])
	}
	for _, gs := range of {
		for _, g := range gs {
			for _, o := range gs {
				if o != g {
					others[g].Add(o)
				}
			}
		}
	}
	return others
}

// mergeUnmarked merges the clusters of each source that has more than one cluster in a
// group with no present pointer. It reports whether it merged any.
func mergeUnmarked(
	sources []*inferSource,
	clusters [][]cluster,
	groups []*inferGroup,
	of [][]int,
) bool {
	merged := false
	for i, src := range sources {
		var (
			marked   []cluster
			unmarked []int
			count    int
		)
		for k, c := range clusters[i] {
			if groups[of[i][k]].present != nil {
				marked = append(marked, c)
				continue
			}
			unmarked = append(unmarked, c.sets...)
			count++
		}
		if count < 2 {
			continue
		}
		clusters[i] = append(marked, src.merge(unmarked))
		slices.SortFunc(clusters[i], func(a, b cluster) int {
			return cmp.Compare(a.sets[0], b.sets[0])
		})
		merged = true
	}
	return merged
}

// Inferrer infers the shapes of the documents of one source as they arrive, with the
// rules of Infer. Past 1,024 fields and containers across its sets, the documents are
// one shape. It keeps counts and the start of the last value of each field, not
// documents, so its memory does not grow with the number of documents. It is not safe
// for concurrent use.
type Inferrer struct{ src *inferSource }

// NewInferrer returns an Inferrer that holds no documents.
func NewInferrer() *Inferrer {
	return &Inferrer{src: newInferSource("", maxInferredFields)}
}

// Add adds data, written at t, and returns true if data is one JSON value within the
// bounds of Infer. Data that is not adds nothing.
func (i *Inferrer) Add(data []byte, t telem.TimeStamp) bool {
	doc, err := parseDocument(data)
	if err != nil {
		return false
	}
	doc.time = t
	i.src.add(doc)
	return true
}

// Shapes returns the shapes of the documents added, with no sources.
func (i *Inferrer) Shapes() []Shape {
	groups := infer([]*inferSource{i.src})
	shapes := make([]Shape, len(groups))
	for k, g := range groups {
		shapes[k] = g.shape()
		shapes[k].Sources = nil
	}
	return shapes
}

type inferSource struct {
	name string
	// sets holds each set of fields and containers of the documents, in the order first
	// seen.
	sets  []fieldSet
	byKey map[string]int
	// disordered holds, for each time field, the pairs of sets where a value of one is
	// older than the last value of the other.
	disordered map[string]set.Set[[2]int]
	// held is the number of fields and containers that the sets hold.
	held int
	// limit is the most fields and containers that the sets hold before the source has
	// one set.
	limit int
	// whole is true once the documents have more than 256 sets of fields, or the sets
	// would hold more than limit fields. The one set in sets then takes every document.
	whole bool
	// documents is the number of documents added.
	documents int
}

func newInferSource(name string, limit int) *inferSource {
	return &inferSource{
		name:       name,
		byKey:      make(map[string]int),
		disordered: make(map[string]set.Set[[2]int]),
		limit:      limit,
	}
}

// fieldSet is a set of field pointers in their text form and containerKeys, with the
// stats of the documents that hold exactly those fields and containers.
type fieldSet struct {
	// key is the sorted members of fields, joined by NUL.
	key    string
	fields set.Set[string]
	group  *inferGroup
}

// containerKey returns the member of a fieldSet for the container at pointer, which is
// not the member of a field at pointer.
func containerKey(pointer string) string { return "[]" + pointer }

func newFieldSet(fields set.Set[string]) fieldSet {
	sorted := fields.Slice()
	slices.Sort(sorted)
	return fieldSet{key: strings.Join(sorted, "\x00"), fields: fields}
}

// cluster is the sets of fields of a source whose documents share a shape.
type cluster struct {
	key string
	// sets are the positions of the sets in inferSource.sets, in order.
	sets []int
}

func (src *inferSource) add(doc parsedDocument) {
	fields := make(set.Set[string], len(doc.leaves)+len(doc.containers))
	for _, l := range doc.leaves {
		fields.Add(l.key)
	}
	// A document with no fields joins a cluster by its fields alone.
	if len(doc.leaves) > 0 {
		for _, p := range doc.containers {
			fields.Add(containerKey(p))
		}
	}
	k := src.setOf(fields)
	src.documents++
	doc.number = src.documents
	src.sets[k].group.addDocument(src.name, doc)
	for _, l := range doc.leaves {
		src.recordDisorder(k, l.key)
	}
}

// setOf returns the position in sets of the set that takes the documents that hold
// fields.
func (src *inferSource) setOf(fields set.Set[string]) int {
	if src.whole {
		return 0
	}
	fs := newFieldSet(fields)
	if k, ok := src.byKey[fs.key]; ok {
		return k
	}
	if len(src.sets) == maxFieldSets || src.held+len(fields) > src.limit {
		src.collapse()
		return 0
	}
	src.held += len(fields)
	fs.group = newInferGroup()
	src.byKey[fs.key] = len(src.sets)
	src.sets = append(src.sets, fs)
	return len(src.sets) - 1
}

// collapse merges every set of src into one set that takes every later document.
func (src *inferSource) collapse() {
	g := newInferGroup()
	g.merge(src, src.union()[0].sets)
	src.sets = []fieldSet{{group: g}}
	src.byKey, src.disordered, src.whole = nil, nil, true
}

// recordDisorder records each set whose last value of the time field key is newer than
// the value that the set at k just took.
func (src *inferSource) recordDisorder(k int, key string) {
	s := src.sets[k].group.fields[key]
	if s == nil || !s.timestamp() {
		return
	}
	ts := s.time.last[src.name]
	for o, other := range src.sets {
		theirs := other.group.fields[key]
		if o == k || theirs == nil || !theirs.timestamp() ||
			theirs.time.last[src.name] <= ts {
			continue
		}
		pairs, ok := src.disordered[key]
		if !ok {
			pairs = make(set.Set[[2]int])
			src.disordered[key] = pairs
		}
		pairs.Add([2]int{min(k, o), max(k, o)})
	}
}

// split returns the clusters of src, in the order of their first documents.
func (src *inferSource) split() []cluster {
	if src.whole {
		key := newFieldSet(src.sets[0].group.members()).key
		return []cluster{{key: key, sets: []int{0}}}
	}
	into := src.joins()
	var (
		clusters []cluster
		at       = make(map[int]int)
	)
	for k, target := range into {
		if target < 0 {
			continue
		}
		c, ok := at[target]
		if !ok {
			c = len(clusters)
			at[target] = c
			clusters = append(clusters, cluster{key: src.sets[target].key})
		}
		clusters[c].sets = append(clusters[c].sets, k)
	}
	if len(clusters) > maxClusters {
		return src.union()
	}
	return clusters
}

// union returns one cluster that holds every set of src.
func (src *inferSource) union() []cluster {
	sets := make([]int, len(src.sets))
	for i := range sets {
		sets[i] = i
	}
	return []cluster{src.merge(sets)}
}

// merge returns one cluster that holds the sets of src at sets.
func (src *inferSource) merge(sets []int) cluster {
	slices.Sort(sets)
	fields := make(set.Set[string])
	for _, k := range sets {
		fields.Add(src.sets[k].fields.Slice()...)
	}
	return cluster{key: newFieldSet(fields).key, sets: sets}
}

// joins returns, for each set of fields of src, the set whose cluster its documents
// join: the one widest set that holds all of its fields, or else itself. A set is
// widest when no other set holds all of its fields. An empty set that two widest sets
// hold joins no cluster: -1.
func (src *inferSource) joins() []int {
	holds := func(a, b int) bool {
		return len(src.sets[a].fields) > len(src.sets[b].fields) &&
			src.sets[b].fields.IsSubsetOf(src.sets[a].fields)
	}
	n := len(src.sets)
	widest := make([]bool, n)
	for i := range n {
		widest[i] = true
		for j := range n {
			if holds(j, i) {
				widest[i] = false
				break
			}
		}
	}
	into := make([]int, n)
	for i := range n {
		into[i] = i
		if widest[i] {
			continue
		}
		holders := 0
		for j := range n {
			if widest[j] && holds(j, i) {
				into[i] = j
				holders++
			}
		}
		if holders > 1 {
			into[i] = i
			if len(src.sets[i].fields) == 0 {
				into[i] = -1
			}
		}
	}
	return into
}

type parsedDocument struct {
	leaves []leaf
	// containers holds the text form of the pointer of each container.
	containers []string
	time       telem.TimeStamp
	// number is the position of the document in its source, from 1.
	number int
}

// leaf is one scalar of a document.
type leaf struct {
	// key is the text form of the pointer of the scalar.
	key  string
	kind jsontext.Kind
	raw  []byte
}

// parseDocument returns the scalars and containers of data in document order. It
// returns an error when data is not one JSON value, or when data passes the bounds of
// maxInferDepth, maxInferValues, or maxInferPointerBytes.
func parseDocument(data []byte) (parsedDocument, error) {
	w := walker{dec: jsontext.NewDecoder(bytes.NewReader(data))}
	if err := w.walk("", 0); err != nil {
		return parsedDocument{}, err
	}
	if _, err := w.dec.ReadToken(); !errors.Is(err, io.EOF) {
		return parsedDocument{}, errors.New("trailing data after the JSON value")
	}
	return w.doc, nil
}

// walker reads the scalars and containers of one document. It keeps only the pointer
// text of each value, so its memory grows with the pointers it returns, not with the
// depth of each value.
type walker struct {
	dec *jsontext.Decoder
	doc parsedDocument
	// pointerBytes is the bytes of pointer text built so far.
	pointerBytes int
}

func (w *walker) values() int { return len(w.doc.leaves) + len(w.doc.containers) }

func (w *walker) addContainer(pointer string) error {
	if w.values() == maxInferValues {
		return errTooManyValues
	}
	w.doc.containers = append(w.doc.containers, pointer)
	return nil
}

// walk reads the value at pointer, which depth objects hold.
func (w *walker) walk(pointer string, depth int) error {
	switch w.dec.PeekKind() {
	case '{':
		return w.walkObject(pointer, depth)
	case '"', '0', 't', 'f':
		if w.values() == maxInferValues {
			return errTooManyValues
		}
		value, err := w.dec.ReadValue()
		if err != nil {
			return err
		}
		w.doc.leaves = append(w.doc.leaves, leaf{
			key:  pointer,
			kind: value.Kind(),
			raw:  bytes.Clone(value),
		})
		return nil
	case '[':
		if depth > 0 {
			if err := w.addContainer(pointer); err != nil {
				return err
			}
		}
		return w.dec.SkipValue()
	default:
		return w.dec.SkipValue()
	}
}

// walkObject reads the object at pointer, which depth objects hold.
func (w *walker) walkObject(pointer string, depth int) error {
	if depth == maxInferDepth {
		return errTooDeep
	}
	if _, err := w.dec.ReadToken(); err != nil {
		return err
	}
	held := w.values()
	for w.dec.PeekKind() != '}' {
		name, err := w.dec.ReadToken()
		if err != nil {
			return err
		}
		child := pointer + Pointer{name.String()}.String()
		if w.pointerBytes += len(child); w.pointerBytes > maxInferPointerBytes {
			return errPointersTooLong
		}
		if err = w.walk(child, depth+1); err != nil {
			return err
		}
	}
	if depth > 0 && w.values() == held {
		if err := w.addContainer(pointer); err != nil {
			return err
		}
	}
	_, err := w.dec.ReadToken()
	return err
}

type inferGroup struct {
	sources []string
	fields  map[string]*fieldStats
	order   []*fieldStats
	// containers holds the containers of the documents by the text of their pointers,
	// and containerOrder holds them in the order first seen.
	containers     map[string]*containerStats
	containerOrder []*containerStats
	count          int
	// present is the pointer of the present field or container, or nil.
	present *string
}

// containerStats counts the documents that hold one container.
type containerStats struct {
	pointer Pointer
	count   int
}

// members returns the fieldSet members of the fields and containers of g.
func (g *inferGroup) members() set.Set[string] {
	members := make(set.Set[string], len(g.fields)+len(g.containers))
	for key := range g.fields {
		members.Add(key)
	}
	for _, c := range g.containerOrder {
		members.Add(containerKey(c.pointer.String()))
	}
	return members
}

// above returns the pointer of each field and container of g and of each value above
// it.
func (g *inferGroup) above() set.Set[string] {
	above := make(set.Set[string])
	add := func(p Pointer) {
		for k := 1; k <= len(p); k++ {
			above.Add(p[:k].String())
		}
	}
	for _, s := range g.order {
		add(s.pointer)
	}
	for _, c := range g.containerOrder {
		add(c.pointer)
	}
	return above
}

// nests reports whether p is at, above, or inside a field or container of g. above is
// g.above().
func (g *inferGroup) nests(p Pointer, above set.Set[string]) bool {
	if above.Contains(p.String()) {
		return true
	}
	for k := 1; k < len(p); k++ {
		key := p[:k].String()
		if _, ok := g.fields[key]; ok {
			return true
		}
		if _, ok := g.containers[key]; ok {
			return true
		}
	}
	return false
}

// presentPointer returns the pointer of the first field that every document of g holds
// and that apart accepts, else of the first such container, or nil. The field is a
// timestamp only when no value field can be.
func (g *inferGroup) presentPointer(apart func(Pointer) bool) *string {
	// A value field names the kind of its documents, and a timestamp does not.
	for _, timestamp := range []bool{false, true} {
		if k := slices.IndexFunc(g.order, func(s *fieldStats) bool {
			// A present rule at the root meets every document.
			return s.timestamp() == timestamp && s.count == g.count &&
				len(s.pointer) > 0 && apart(s.pointer)
		}); k >= 0 {
			return new(g.order[k].pointer.String())
		}
	}
	if k := slices.IndexFunc(g.containerOrder, func(c *containerStats) bool {
		return c.count == g.count && apart(c.pointer)
	}); k >= 0 {
		return new(g.containerOrder[k].pointer.String())
	}
	return nil
}

func newInferGroup() *inferGroup {
	return &inferGroup{
		fields:     make(map[string]*fieldStats),
		containers: make(map[string]*containerStats),
	}
}

// merge adds the documents of the sets of src at sets. A time field does not rise when
// two of the sets are out of order in it.
func (g *inferGroup) merge(src *inferSource, sets []int) {
	for _, k := range sets {
		from := src.sets[k].group
		g.count += from.count
		for _, o := range from.order {
			if s := g.stats(o.pointer.String()); s != nil {
				s.merge(o)
			}
		}
		for _, o := range from.containerOrder {
			if c := g.container(o.pointer.String()); c != nil {
				c.count += o.count
			}
		}
	}
	members := set.New(sets...)
	for key, pairs := range src.disordered {
		s, ok := g.fields[key]
		if !ok {
			continue
		}
		for p := range pairs {
			if members.Contains(p[0]) && members.Contains(p[1]) {
				s.time.rising = false
				break
			}
		}
	}
}

func (g *inferGroup) addDocument(source string, doc parsedDocument) {
	g.count++
	for _, l := range doc.leaves {
		if s := g.stats(l.key); s != nil {
			s.add(source, l, doc.time, doc.number)
		}
	}
	for _, p := range doc.containers {
		if c := g.container(p); c != nil {
			c.count++
		}
	}
}

// full reports whether g holds maxInferredFields fields and containers.
func (g *inferGroup) full() bool {
	return len(g.order)+len(g.containerOrder) == maxInferredFields
}

// stats returns the stats of the field whose pointer text is key. It adds them when g
// is not full, and returns nil when it is.
func (g *inferGroup) stats(key string) *fieldStats {
	if s, ok := g.fields[key]; ok {
		return s
	}
	if g.full() {
		return nil
	}
	s := newFieldStats(mustParsePointer(key))
	g.fields[key] = s
	g.order = append(g.order, s)
	return s
}

// container returns the stats of the container whose pointer text is key. It adds them
// when g is not full, and returns nil when it is.
func (g *inferGroup) container(key string) *containerStats {
	if c, ok := g.containers[key]; ok {
		return c
	}
	if g.full() {
		return nil
	}
	c := &containerStats{pointer: mustParsePointer(key)}
	g.containers[key] = c
	g.containerOrder = append(g.containerOrder, c)
	return c
}

// mustParsePointer parses text that Pointer.String built.
func mustParsePointer(text string) Pointer {
	p, err := ParsePointer(text)
	if err != nil {
		panic(err)
	}
	return p
}

func (g *inferGroup) shape() Shape {
	shape := Shape{
		Sources:    g.sources,
		Fields:     make([]InferredField, len(g.order)),
		Containers: make([]InferredContainer, len(g.containerOrder)),
		Present:    g.present,
		Count:      xmath.MustNarrow[uint32](g.count),
	}
	for i, c := range g.containerOrder {
		shape.Containers[i] = InferredContainer{
			Pointer:  c.pointer.String(),
			Optional: c.count < g.count,
		}
	}
	nearest := math.Inf(1)
	for i, s := range g.order {
		shape.Fields[i] = s.field(g.count)
		// An index must stamp every document.
		if !s.timestamp() || !s.time.rising || s.count < g.count {
			continue
		}
		if d := s.time.distance / float64(s.count); d < nearest {
			shape.Index, nearest = new(shape.Fields[i].Pointer), d
		}
	}
	return shape
}

// fieldStats accumulates the values of one field.
type fieldStats struct {
	pointer                    Pointer
	count                      int
	numbers, strings, booleans int
	// floating is true when a number has a fraction or does not fit a 64-bit integer.
	floating, unsigned, negative bool
	labels                       set.Set[string]
	// longLabel is true once a string is longer than an enum label can be.
	longLabel bool
	time      timeStats
	// sample is the start of the last value, and sampled is the number of its document.
	sample  []byte
	sampled int
	// value is the valueKey of the values while they are equal, and varied is true once
	// two values differ or a value is longer than a sample.
	value  string
	varied bool
}

// timeStats tracks whether the values of a field are timestamps.
type timeStats struct {
	// candidate is true while every value fits format near its document time.
	candidate bool
	format    timeFormat
	// formatted is true once a value sets format.
	formatted bool
	// rising is true while no value is older than the value before it in its source.
	rising bool
	last   map[string]telem.TimeStamp
	// distance is the sum of the distances of the values from their document times.
	distance float64
}

// merge adds the values of o. The last value of each source is the newest of the two,
// which is the last value heard when the values rise.
func (t *timeStats) merge(o timeStats) {
	if !t.candidate || !o.candidate || !o.formatted {
		t.candidate = t.candidate && o.candidate
		return
	}
	if t.formatted && t.format != o.format {
		t.candidate = false
		return
	}
	t.format, t.formatted = o.format, true
	t.rising = t.rising && o.rising
	t.distance += o.distance
	for source, ts := range o.last {
		t.last[source] = max(t.last[source], ts)
	}
}

func newFieldStats(pointer Pointer) *fieldStats {
	s := &fieldStats{pointer: pointer, labels: make(set.Set[string])}
	if len(pointer) > 0 && timeName(pointer[len(pointer)-1]) {
		s.time = timeStats{
			candidate: true,
			rising:    true,
			last:      make(map[string]telem.TimeStamp),
		}
	}
	return s
}

// add adds l, the value of the field in document number of source, written at ref.
func (s *fieldStats) add(source string, l leaf, ref telem.TimeStamp, number int) {
	if !s.varied {
		key, ok := valueKey(l)
		s.varied = !ok || len(l.raw) > maxSampleLength ||
			(s.count > 0 && key != s.value)
		s.value = key
	}
	s.count++
	s.sample, s.sampled = sampleOf(l.raw), number
	switch l.kind {
	case '0':
		s.numbers++
		if n, err := parseNumber(l.raw); err == nil {
			switch {
			case n.kind == floatNumber:
				s.floating = true
			case n.kind == uintNumber:
				s.unsigned = true
			case n.i < 0:
				s.negative = true
			}
		}
	case '"':
		s.strings++
		s.addLabel(l.raw)
	default:
		s.booleans++
	}
	s.addTime(source, l, ref)
}

// addLabel keeps the text of raw as a label while the field can still infer as an enum.
func (s *fieldStats) addLabel(raw []byte) {
	if s.longLabel || len(s.labels) > maxEnumLabels {
		return
	}
	text, err := jsontext.AppendUnquote(nil, raw)
	if err != nil {
		return
	}
	if len(text) > maxEnumLabelLength {
		s.longLabel = true
		return
	}
	s.labels.Add(string(text))
}

func (s *fieldStats) addTime(source string, l leaf, ref telem.TimeStamp) {
	t := &s.time
	if !t.candidate {
		return
	}
	ts, format, ok := timeOf(l, ref)
	if !ok || (t.formatted && format != t.format) {
		t.candidate = false
		return
	}
	t.format, t.formatted = format, true
	if last, seen := t.last[source]; seen && ts < last {
		t.rising = false
	}
	t.last[source] = ts
	t.distance += math.Abs(float64(ts) - float64(ref))
}

// merge adds the values of o, which is a field at the same pointer.
func (s *fieldStats) merge(o *fieldStats) {
	if s.count == 0 {
		s.value = o.value
	}
	s.varied = s.varied || o.varied || (o.count > 0 && o.value != s.value)
	s.count += o.count
	s.numbers += o.numbers
	s.strings += o.strings
	s.booleans += o.booleans
	s.floating = s.floating || o.floating
	s.unsigned = s.unsigned || o.unsigned
	s.negative = s.negative || o.negative
	s.longLabel = s.longLabel || o.longLabel
	for label := range o.labels {
		if len(s.labels) > maxEnumLabels {
			break
		}
		s.labels.Add(label)
	}
	s.time.merge(o.time)
	if o.sampled > s.sampled {
		s.sample, s.sampled = o.sample, o.sampled
	}
}

// valueKey returns a text that two values of l's kind share when a value match rule
// takes them as one value: a string by its text, and a number as one integer when it
// holds one, else as one float64. ok is false when l does not parse.
func valueKey(l leaf) (key string, ok bool) {
	switch l.kind {
	case '"':
		text, err := jsontext.AppendUnquote(nil, l.raw)
		return "s" + string(text), err == nil
	case '0':
		n, err := ParseNumber(l.raw)
		if err != nil {
			return "", false
		}
		if v, isInt := n.Int64(); isInt {
			return "i" + strconv.FormatInt(v, 10), true
		}
		if v, isUint := n.Uint64(); isUint {
			return "u" + strconv.FormatUint(v, 10), true
		}
		return "f" + strconv.FormatFloat(n.Float64(), 'g', -1, 64), true
	default:
		return string(l.raw), true
	}
}

// sampleOf returns the start of raw, at most maxSampleLength bytes, cut at a rune
// boundary. It copies a longer raw, so that the sample does not hold all of it.
func sampleOf(raw []byte) []byte {
	if len(raw) <= maxSampleLength {
		return raw
	}
	n := maxSampleLength
	for n > 0 && !utf8.RuneStart(raw[n]) {
		n--
	}
	return bytes.Clone(raw[:n])
}

func (s *fieldStats) timestamp() bool { return s.time.candidate && s.time.formatted }

// field returns the field of s in a shape of n documents.
func (s *fieldStats) field(n int) InferredField {
	f := InferredField{
		Pointer:  s.pointer.String(),
		Optional: s.count < n,
		Sample:   string(s.sample),
		Constant: !s.varied && s.count == n,
	}
	switch {
	case s.numbers > 0 && s.numbers+s.booleans >= s.strings:
		f.Type, f.Kind = payload.JSONTypeNumber, s.numberKind()
	case s.numbers == 0 && s.booleans > s.strings:
		f.Type, f.Kind = payload.JSONTypeBoolean, payload.KindBoolean
	default:
		f.Type, f.Kind = payload.JSONTypeString, payload.KindString
	}
	if s.timestamp() {
		f.Kind = payload.KindTimestamp
		f.TimeFormat = new(payloadTimeFormats[s.time.format])
		return f
	}
	if s.numbers == 0 && s.booleans == 0 && !s.longLabel && len(s.labels) >= 2 &&
		len(s.labels) <= maxEnumLabels && len(s.labels) < s.strings {
		f.EnumLabels = make([]string, 0, len(s.labels))
		for label := range s.labels {
			f.EnumLabels = append(f.EnumLabels, label)
		}
		slices.Sort(f.EnumLabels)
	}
	return f
}

func (s *fieldStats) numberKind() payload.Kind {
	switch {
	case s.floating, s.unsigned && s.negative:
		return payload.KindFloat
	case s.unsigned:
		return payload.KindUnsigned
	default:
		return payload.KindInteger
	}
}

// timeName reports whether a field name suggests that the field holds a time.
func timeName(name string) bool {
	lower := strings.ToLower(name)
	switch lower {
	case "t", "ts", "epoch":
		return true
	}
	return strings.Contains(lower, "time") ||
		strings.Contains(lower, "date") ||
		strings.Contains(lower, "stamp") ||
		strings.HasSuffix(lower, "_at") ||
		strings.HasSuffix(lower, "_ts") ||
		strings.HasSuffix(name, "At") ||
		strings.HasSuffix(name, "Ts")
}

// unixFormats are the numeric time formats, in rising order of resolution.
var unixFormats = [...]timeFormat{
	unixSecond,
	unixMillisecond,
	unixMicrosecond,
	unixNanosecond,
}

// timeOf parses l as a timestamp. A string holds ISO 8601 or a Unix number, and a
// number is Unix in the unit that puts it nearest ref. It reports false when the value
// is not a timestamp within a factor of two of ref.
func timeOf(l leaf, ref telem.TimeStamp) (telem.TimeStamp, timeFormat, bool) {
	text := l.raw
	switch l.kind {
	case '"':
		unquoted, err := jsontext.AppendUnquote(nil, l.raw)
		if err != nil {
			return 0, 0, false
		}
		if ts, err := parseISO8601(bytes.Clone(unquoted)); err == nil {
			return ts, iso8601, nearTime(ts, ref)
		}
		text = unquoted
	case '0':
	default:
		return 0, 0, false
	}
	n, err := parseNumber(text)
	if err != nil {
		return 0, 0, false
	}
	format, nearest := unixSecond, math.Inf(1)
	for _, f := range unixFormats {
		d := math.Abs(n.float()*math.Pow10(f.nanosExponent()) - float64(ref))
		if d < nearest {
			format, nearest = f, d
		}
	}
	ts, err := parseUnix(text, format)
	if err != nil {
		return 0, 0, false
	}
	return ts, format, nearTime(ts, ref)
}

// nearTime reports whether ts is within a factor of two of ref, both measured from the
// Unix epoch.
func nearTime(ts, ref telem.TimeStamp) bool {
	t, r := float64(ts), float64(ref)
	return t >= r/2 && t <= r*2
}
