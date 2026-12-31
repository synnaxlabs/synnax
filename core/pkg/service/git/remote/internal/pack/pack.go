// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package pack reads the objects of a pack that a Git host sends.
package pack

import (
	"encoding/binary"
	"fmt"
	"io"
	"iter"
	"math"
	"os"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/format/idxfile"
	"github.com/go-git/go-git/v5/plumbing/format/packfile"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// ErrTooLarge is returned when a pack passes one of its Limits.
var ErrTooLarge = errors.New("the repository is too large")

// Limits bound what a host can make the Core store.
type Limits struct {
	// Pack is the largest size of the whole pack, as the host sends it.
	Pack telem.Size
	// Object is the largest size of one object, such as a file.
	Object telem.Size
}

// Pack is a pack in a temporary file. Close it after use.
type Pack struct {
	file    file
	objects *packfile.Packfile
}

// file is a temporary file with the methods that go-git asks for.
type file struct{ *os.File }

// Lock implements billy.File. No other process opens the file.
func (file) Lock() error { return nil }

// Unlock implements billy.File.
func (file) Unlock() error { return nil }

// Open copies the pack in r to a temporary file and checks its content against its
// hashes. It returns ErrTooLarge when the pack passes a limit.
func Open(r io.Reader, limits Limits) (_ *Pack, err error) {
	f, err := os.CreateTemp("", "synnax-git-*.pack")
	if err != nil {
		return nil, err
	}
	p := &Pack{file: file{File: f}}
	defer func() {
		if err != nil {
			err = errors.Combine(err, p.Close())
		}
	}()
	size, err := io.Copy(f, io.LimitReader(r, int64(limits.Pack)+1))
	if err != nil {
		return nil, err
	}
	if telem.Size(size) > limits.Pack {
		return nil, errors.Wrapf(
			ErrTooLarge,
			"its download has more than the limit of %s",
			megabytes(limits.Pack),
		)
	}
	if err = p.checkObjects(limits.Object); err != nil {
		return nil, errors.Wrap(err, "read the pack")
	}
	index, err := p.index()
	if err != nil {
		return nil, errors.Wrap(err, "read the pack")
	}
	p.objects = packfile.NewPackfile(index, nil, p.file, 0)
	return p, nil
}

// checkObjects refuses an object over limit. It holds no object in memory, so it goes
// before the parser, which does. A small delta can rebuild a large object, so a delta
// counts as the object that it rebuilds.
func (p *Pack) checkObjects(limit telem.Size) error {
	if _, err := p.file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	s := packfile.NewScanner(p.file)
	_, count, err := s.Header()
	if err != nil {
		return err
	}
	for range count {
		header, err := s.NextObjectHeader()
		if err != nil {
			return err
		}
		size, name := telem.Size(header.Length), "one of its objects"
		if header.Type.IsDelta() {
			start := make(prefix, 0, 2*binary.MaxVarintLen64)
			if _, _, err = s.NextObject(&start); err != nil {
				return err
			}
			rebuilt, err := rebuiltSize(start)
			if err != nil {
				return err
			}
			size = max(size, rebuilt)
		} else if size > limit {
			hasher := plumbing.NewHasher(header.Type, header.Length)
			if _, _, err = s.NextObject(hasher); err != nil {
				return err
			}
			name = "its object " + hasher.Sum().String()
		}
		if size > limit {
			return errors.Wrapf(
				ErrTooLarge,
				"%s has %s, more than the limit of %s",
				name,
				megabytes(size),
				megabytes(limit),
			)
		}
	}
	return nil
}

// prefix keeps the first bytes written to it, up to its capacity.
type prefix []byte

// Write implements io.Writer.
func (p *prefix) Write(b []byte) (int, error) {
	*p = append(*p, b[:min(len(b), cap(*p)-len(*p))]...)
	return len(b), nil
}

// rebuiltSize returns the size of the object that a delta rebuilds, from the start of
// the delta: the size of the object that it builds on, then the size of the new one.
func rebuiltSize(delta []byte) (telem.Size, error) {
	if _, n := binary.Uvarint(delta); n > 0 {
		size, m := binary.Uvarint(delta[n:])
		if m > 0 && size <= math.MaxInt64 {
			return telem.Size(size), nil
		}
	}
	return 0, errors.New("a delta does not say the size of its object")
}

func megabytes(s telem.Size) string {
	return fmt.Sprintf("%.1f MB", float64(s)/float64(telem.Megabyte))
}

func (p *Pack) index() (*idxfile.MemoryIndex, error) {
	if _, err := p.file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	w := new(idxfile.Writer)
	parser, err := packfile.NewParser(packfile.NewScanner(p.file), w)
	if err != nil {
		return nil, err
	}
	if _, err = parser.Parse(); err != nil {
		return nil, err
	}
	return w.Index()
}

// Objects iterates over every object of the pack. It holds one object in memory, and a
// cache of the ones that others build on.
func (p *Pack) Objects() iter.Seq2[plumbing.EncodedObject, error] {
	return func(yield func(plumbing.EncodedObject, error) bool) {
		objects, err := p.objects.GetAll()
		if err != nil {
			yield(nil, err)
			return
		}
		defer objects.Close()
		for {
			o, err := objects.Next()
			if errors.Is(err, io.EOF) {
				return
			}
			if !yield(o, err) || err != nil {
				return
			}
		}
	}
}

// External returns the hashes that the objects of the pack point at and that the pack
// does not hold. A repository that lacks one of them would be broken with the pack.
func (p *Pack) External() (set.Set[plumbing.Hash], error) {
	var (
		held     = make(set.Set[plumbing.Hash])
		external = make(set.Set[plumbing.Hash])
	)
	for o, err := range p.Objects() {
		if err != nil {
			return nil, err
		}
		held.Add(o.Hash())
		targets, err := references(o)
		if err != nil {
			return nil, errors.Wrapf(err, "read object %s", o.Hash())
		}
		external.Add(targets...)
	}
	external.Remove(held.Slice()...)
	return external, nil
}

// references returns the hashes that o points at.
func references(o plumbing.EncodedObject) ([]plumbing.Hash, error) {
	if o.Type() == plumbing.CommitObject {
		var c object.Commit
		if err := c.Decode(o); err != nil {
			return nil, err
		}
		return append(c.ParentHashes, c.TreeHash), nil
	}
	if o.Type() != plumbing.TreeObject {
		return nil, nil
	}
	var t object.Tree
	if err := t.Decode(o); err != nil {
		return nil, err
	}
	targets := make([]plumbing.Hash, 0, len(t.Entries))
	for _, e := range t.Entries {
		// A submodule names a commit of another repository.
		if e.Mode != filemode.Submodule {
			targets = append(targets, e.Hash)
		}
	}
	return targets, nil
}

// Close removes the temporary file.
func (p *Pack) Close() error {
	return errors.Combine(p.file.Close(), os.Remove(p.file.Name()))
}
