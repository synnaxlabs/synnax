// Copyright 2026 Synnax Labs, Inc.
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
	w := &linkWriter{
		ctx:      ctx,
		snap:     snap,
		svc:      s,
		readable: allowAll(readable),
		links:    make(map[Key]link),
		folders:  make(map[group.Key]link),
	}
	return json.WithMarshalers(json.MarshalToFunc(w.write))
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
		b.WriteByte(pathSeparator)
		prefix = link{
			text:   b.String(),
			hidden: prefix.hidden || !w.readable(g.ResourceID()),
		}
		w.folders[g.Key] = prefix
	}
	return prefix, nil
}

// LinkReader decodes the channel links of imported files. A JSON number is a raw key,
// as every file of core/v0.62.0 and older holds. A JSON string is always the exact path
// of a channel, also one of digits only, which it resolves once, as of its first read.
// A path that matches no channel, or that passes a folder or names a channel that the
// importer cannot retrieve, decodes as 0, and Err then fails, so an import never shows
// that a hidden path exists. A LinkReader is not safe for concurrent use.
type LinkReader struct {
	ctx      context.Context
	snap     gorp.Snapshot
	svc      *Service
	readable func(resource.ID) bool
	keys     map[string]Key
	folders  map[string]group.Key
	missing  set.Set[string]
}

// NewLinkReader returns a LinkReader that resolves paths against snap through the
// folders and channels that readable allows, or through every one when readable is
// nil. Pass one value to every file of one import, so that Err lists every path that
// matches nothing. snap may be the live database. The reader keeps each folder that a
// path passes, so a later path through it reads it no more, and a path that matches
// nothing through a kept folder reads again without the kept folders before it counts
// as missing, as another writer can remake a folder during the import.
func (s *Service) NewLinkReader(
	ctx context.Context,
	snap gorp.Snapshot,
	readable func(resource.ID) bool,
) *LinkReader {
	return &LinkReader{
		ctx:      ctx,
		snap:     snap,
		svc:      s,
		readable: allowAll(readable),
		keys:     make(map[string]Key),
		folders:  make(map[string]group.Key),
		missing:  make(set.Set[string]),
	}
}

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

func (r *LinkReader) read(dec *jsontext.Decoder, k *Key) error {
	if dec.PeekKind() != '"' {
		return errors.ErrUnsupported
	}
	tok, err := dec.ReadToken()
	if err != nil {
		return err
	}
	*k, err = r.resolve(tok.String())
	return err
}

func (r *LinkReader) resolve(path string) (Key, error) {
	if k, ok := r.keys[path]; ok {
		return k, nil
	}
	// find keeps each folder that path passes, so check for kept folders before it.
	kept := r.passesKept(path)
	k, err := r.find(path, r.folders)
	if err == nil && k == 0 && kept {
		k, err = r.find(path, nil)
	}
	if err != nil {
		return 0, err
	}
	if k == 0 {
		r.missing.Add(path)
	}
	r.keys[path] = k
	return k, nil
}

// find returns the key of the channel at path that r can retrieve, or 0, reading each
// folder of known from known.
func (r *LinkReader) find(path string, known map[string]group.Key) (Key, error) {
	var found []Channel
	if err := r.svc.NewRetrieve().
		AllowFolders(r.readable).
		Where(matchNamedPaths(known, path)).
		Entries(&found).
		Exec(r.ctx, r.snap); err != nil {
		return 0, err
	}
	if i := slices.IndexFunc(found, func(ch Channel) bool {
		return r.readable(ch.ResourceID())
	}); i >= 0 {
		return found[i].Key(), nil
	}
	return 0, nil
}

// passesKept reports whether path passes a folder that r keeps.
func (r *LinkReader) passesKept(path string) bool {
	path = normalizeName(path)
	for i := range len(path) {
		if path[i] != pathSeparator {
			continue
		}
		if _, ok := r.folders[path[:i]]; ok {
			return true
		}
	}
	return false
}

// allowAll returns readable, or a function that allows every record when readable is
// nil.
func allowAll(readable func(resource.ID) bool) func(resource.ID) bool {
	if readable != nil {
		return readable
	}
	return func(resource.ID) bool { return true }
}
