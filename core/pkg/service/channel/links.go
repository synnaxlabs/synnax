// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/validate"
)

// LinkWriter returns the JSON options that write each channel key as the exact path of
// its channel, as snap holds it, and a key of no channel as 0. A channel that readable
// refuses, or one in a folder that readable refuses, writes its raw key, so the file
// names no record that the exporting subject cannot retrieve. A nil readable allows
// every record. The options cache each link that they write, so pass one value to every
// file of one export. They are not safe for concurrent use.
func (s *Service) LinkWriter(
	ctx context.Context,
	snap gorp.Snapshot,
	readable func(resource.ID) bool,
) json.Options {
	return json.WithMarshalers(
		json.MarshalToFunc(s.newLinkWriter(ctx, snap, readable).write),
	)
}

// LinkPaths returns the path that LinkWriter writes for each of keys that holds a
// channel in snap, or "" for one whose raw key it writes, because readable refuses the
// channel or a folder above it. A key of no channel has no entry.
func (s *Service) LinkPaths(
	ctx context.Context,
	snap gorp.Snapshot,
	readable func(resource.ID) bool,
	keys ...Key,
) (map[Key]string, error) {
	w := s.newLinkWriter(ctx, snap, readable)
	paths := make(map[Key]string, len(keys))
	for _, k := range keys {
		l, err := w.link(k)
		if err != nil {
			return nil, err
		}
		switch {
		case l.hidden:
			paths[k] = ""
		case l.text != "":
			paths[k] = l.text
		}
	}
	return paths, nil
}

func (s *Service) newLinkWriter(
	ctx context.Context,
	snap gorp.Snapshot,
	readable func(resource.ID) bool,
) *linkWriter {
	return &linkWriter{
		ctx:      ctx,
		snap:     snap,
		svc:      s,
		readable: allowAll(readable),
		links:    make(map[Key]link),
		folders:  make(map[group.Key]link),
	}
}

// link is how a channel or a folder appears in an exported file: its path text, or
// hidden when the exporting subject cannot retrieve it or a folder above it.
type link struct {
	text   string
	hidden bool
}

type linkWriter struct {
	ctx      context.Context
	snap     gorp.Snapshot
	svc      *Service
	readable func(resource.ID) bool
	// links holds the link of each key written so far. A key of no channel has an empty
	// text.
	links map[Key]link
	// folders holds the path text of each folder read so far, with a trailing
	// separator.
	folders map[group.Key]link
}

func (w *linkWriter) write(enc *jsontext.Encoder, k Key) error {
	l, err := w.link(k)
	if err != nil {
		return err
	}
	switch {
	case l.hidden:
		return enc.WriteToken(jsontext.Uint(uint64(k)))
	case l.text == "":
		return enc.WriteToken(jsontext.Uint(0))
	default:
		return enc.WriteToken(jsontext.String(l.text))
	}
}

func (w *linkWriter) link(k Key) (link, error) {
	if k == 0 {
		return link{}, nil
	}
	if l, ok := w.links[k]; ok {
		return l, nil
	}
	var ch Channel
	err := w.svc.NewRetrieve().Where(MatchKeys(k)).Entry(&ch).Exec(w.ctx, w.snap)
	if errors.Is(err, query.ErrNotFound) {
		w.links[k] = link{}
		return link{}, nil
	}
	if err != nil {
		return link{}, err
	}
	l := link{text: ch.Name, hidden: !w.readable(ch.ResourceID())}
	if !l.hidden && ch.Group != nil {
		prefix, err := w.prefix(*ch.Group)
		if err != nil {
			return link{}, err
		}
		l = link{text: prefix.text + l.text, hidden: prefix.hidden}
	}
	w.links[k] = l
	return l, nil
}

// prefix returns the path text of folder with a trailing separator. It caches the
// prefix of each folder above it too, so sibling folders share their reads.
func (w *linkWriter) prefix(folder group.Key) (link, error) {
	if p, ok := w.folders[folder]; ok {
		return p, nil
	}
	paths, err := group.Paths(w.ctx, w.snap, folder)
	if err != nil {
		return link{}, err
	}
	var (
		b      strings.Builder
		prefix link
	)
	for _, g := range paths[folder] {
		b.WriteString(g.Name)
		b.WriteByte(PathSeparator)
		prefix = link{
			text:   b.String(),
			hidden: prefix.hidden || !w.readable(g.ResourceID()),
		}
		w.folders[g.Key] = prefix
	}
	return prefix, nil
}

// LinkReader decodes the channel links of imported files. A JSON number is a raw key,
// as every file of core/v0.62.0 and older holds. A raw key of no live channel in the
// snapshot that it was made with decodes as 0, or as it is when the importer cannot
// retrieve it or when a RetiredClock has it, since the import of a v0.62 file reads
// the times of its channels by it. Each key passed to Drop decodes as 0. A JSON string
// is always the exact path of a channel, also one of digits only, which it resolves
// once against that snapshot. A path that matches no channel, or that passes a folder
// or names a channel that the importer cannot retrieve, decodes as 0, and Err then
// fails, so an import never shows that a hidden path exists. A LinkReader is not safe
// for concurrent use.
type LinkReader struct {
	ctx      context.Context
	snap     gorp.Snapshot
	svc      *Service
	project  uuid.UUID
	readable func(resource.ID) bool
	keys     map[string]Key
	folders  map[string][]group.Key
	missing  set.Set[string]
	// raw holds each key other than 0 read as a number.
	raw set.Set[Key]
	// taken holds each key of raw read since the last TakeRawKeys.
	taken set.Set[Key]
	// zero holds each key of raw that no live channel and no RetiredClock holds, and
	// each key passed to Drop. Each reads as 0.
	zero set.Set[Key]
	// dropNew is true after DropNew.
	dropNew bool
}

// NewLinkReader returns a LinkReader that resolves paths against snap as a record of
// project reads them, or as a global record does when project is zero, through the
// folders and channels that readable allows, or through every one when readable is nil.
// Pass one value to every file of one import, so that Err lists every path that matches
// nothing. The reader keeps each folder that a path passes, so snap must be one read
// view, such as a gorp.Tx or the Snapshot that gorp.DB.WithSnapshot passes: every path
// resolves as of snap.
func (s *Service) NewLinkReader(
	ctx context.Context,
	snap gorp.Snapshot,
	project uuid.UUID,
	readable func(resource.ID) bool,
) *LinkReader {
	return &LinkReader{
		ctx:      ctx,
		snap:     snap,
		svc:      s,
		project:  project,
		readable: allowAll(readable),
		keys:     make(map[string]Key),
		folders:  make(map[string][]group.Key),
		missing:  make(set.Set[string]),
		raw:      make(set.Set[Key]),
		taken:    make(set.Set[Key]),
		zero:     make(set.Set[Key]),
	}
}

// TakeRawKeys returns each key other than 0 that r read as a number since the last
// call, sorted. Call it after each file to learn the raw keys of that file alone.
func (r *LinkReader) TakeRawKeys() []Key {
	keys := r.taken.Slice()
	slices.Sort(keys)
	clear(r.taken)
	return keys
}

// Drop makes r read each of keys as 0 when a file holds it as a number, so the importer
// drops the link, as it drops a link to no channel.
func (r *LinkReader) Drop(keys ...Key) { r.zero.Add(keys...) }

// DropNew makes r read a raw key as 0 when this Core gave it to a channel after the
// first open of its storage by a version later than v0.62. Another Core wrote a file of
// v0.62 that holds such a key. Call it before r reads a file.
func (r *LinkReader) DropNew() { r.dropNew = true }

// Dropped reports whether r reads the raw key k as 0.
func (r *LinkReader) Dropped(k Key) bool { return r.zero.Contains(k) }

// Options returns the JSON options that decode each channel key through r.
func (r *LinkReader) Options() json.Options {
	return json.WithUnmarshalers(json.UnmarshalFromFunc(r.read))
}

// Err returns a validation error that lists each path that matched no channel, quoted
// and sorted, or nil when every path matched one.
func (r *LinkReader) Err() error {
	if len(r.missing) == 0 {
		return nil
	}
	paths := r.missing.Slice()
	slices.Sort(paths)
	for i, p := range paths {
		paths[i] = strconv.Quote(p)
	}
	return errors.Wrapf(
		validate.ErrValidation,
		"no channel is at %s",
		strings.Join(paths, ", "),
	)
}

// TakeErr returns the error of Err and forgets its paths. Call it after each file to
// learn the paths of that file alone.
func (r *LinkReader) TakeErr() error {
	err := r.Err()
	clear(r.missing)
	return err
}

func (r *LinkReader) read(dec *jsontext.Decoder, k *Key) error {
	switch dec.PeekKind() {
	case '"':
		tok, err := dec.ReadToken()
		if err != nil {
			return err
		}
		*k, err = r.resolve(tok.String())
		return err
	case '0':
		return r.readRaw(dec, k)
	}
	return errors.ErrUnsupported
}

func (r *LinkReader) readRaw(dec *jsontext.Decoder, k *Key) error {
	v, err := dec.ReadValue()
	if err != nil {
		return err
	}
	raw, err := strconv.ParseUint(string(v), 10, 32)
	if err != nil {
		return errors.Wrapf(validate.ErrValidation, "%s is not a channel key", v)
	}
	key := Key(raw)
	if key != 0 {
		r.taken.Add(key)
	}
	if key != 0 && !r.raw.Contains(key) {
		r.raw.Add(key)
		if err = r.zeroDead(key); err != nil {
			return err
		}
	}
	if r.zero.Contains(key) {
		key = 0
	}
	*k = key
	return nil
}

// zeroDead makes r read key as 0 when no live channel and no RetiredClock holds it, or
// when DropNew drops it. A key that the subject cannot retrieve stays as it is, so that
// the write refuses it whether or not a channel holds it.
func (r *LinkReader) zeroDead(key Key) error {
	if !r.readable(ResourceID(key)) {
		return nil
	}
	if r.dropNew && !r.svc.cfg.Channel.IssuedAtFirstOpen(key) {
		r.zero.Add(key)
		return nil
	}
	live, err := r.svc.NewRetrieve().Where(MatchKeys(key)).Exists(r.ctx, r.snap)
	if err != nil || live {
		return err
	}
	retired, err := gorp.NewRetrieve[Key, *RetiredClock]().
		Where(gorp.MatchKeys[Key, *RetiredClock](key)).
		Exists(r.ctx, r.snap)
	if err != nil || retired {
		return err
	}
	r.zero.Add(key)
	return nil
}

func (r *LinkReader) resolve(path string) (Key, error) {
	k, ok := r.keys[path]
	if !ok {
		var err error
		if k, err = r.find(path); err != nil {
			return 0, err
		}
		r.keys[path] = k
	}
	if k == 0 {
		r.missing.Add(path)
	}
	return k, nil
}

// find returns the key of the channel at path, or 0 when the importer can retrieve
// none there.
func (r *LinkReader) find(path string) (Key, error) {
	var found []Channel
	if err := r.svc.NewRetrieve().
		Allow(r.readable).
		InUnit(r.project).
		Where(matchPaths(r.folders, path)).
		Entries(&found).
		Exec(r.ctx, r.snap); err != nil {
		return 0, err
	}
	i := slices.IndexFunc(found, func(ch Channel) bool {
		return r.readable(ch.ResourceID())
	})
	if i < 0 {
		return 0, nil
	}
	return found[i].Key(), nil
}

// allowAll returns readable, or a function that allows every record when readable is
// nil.
func allowAll(readable func(resource.ID) bool) func(resource.ID) bool {
	if readable != nil {
		return readable
	}
	return func(resource.ID) bool { return true }
}
