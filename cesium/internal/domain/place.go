// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package domain

import (
	"cmp"
	"context"
	"slices"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
)

// Unplaced is a domain that readers do not see, because a delete of v0.62.0 stored a
// wrong start or end for it. Its entry stays in the index file, and no compaction
// touches its file.
type Unplaced struct {
	// TimeRange is the stored range: the start is 0, or the end is 1 ns.
	telem.TimeRange
	// File is the name of the file that holds the samples.
	File string
	// Size is the bytes of the samples.
	Size telem.Size
}

// Placer returns the time range of the samples of r, which the index file stores at
// stored. It returns false when it finds none.
type Placer = func(
	ctx context.Context,
	stored telem.TimeRange,
	r RangeReader,
) (telem.TimeRange, bool, error)

// lostBound reports whether p has the form that a delete of v0.62.0 left when it lost
// the start or the end of a domain with samples. The other bound of p is right.
func (p pointer) lostBound() bool {
	return p.size > 0 && ((p.Start == 0 && p.End > 0) || (p.End == 1 && p.Start > 1))
}

// unplaced reports whether p is an entry of index.mu.unplaced, which have no id.
func (p pointer) unplaced() bool { return p.id == 0 && p.lostBound() }

// rightBound returns the bound of p that is right when the other one is lost.
func (p pointer) rightBound() telem.TimeStamp {
	if p.Start == 0 {
		return p.End
	}
	return p.Start
}

// Unplaced returns the domains that no Place found a range for, in the order of the
// index file.
func (db *DB) Unplaced() []Unplaced {
	db.idx.mu.RLock()
	defer db.idx.mu.RUnlock()
	unplaced := make([]Unplaced, len(db.idx.mu.unplaced))
	for i, p := range db.idx.mu.unplaced {
		unplaced[i] = Unplaced{
			TimeRange: p.TimeRange,
			File:      fileKeyToName(p.fileKey),
			Size:      telem.Size(p.size),
		}
	}
	return unplaced
}

// Place gives each unplaced domain the range that find returns, so that readers see it,
// then writes the index once. A domain stays unplaced when find returns false or an
// error, or when its range overlaps another domain. Place returns the errors of find
// and of the write. A failed write leaves the domains placed until the DB closes. Place
// must run before any writer or iterator opens on db.
func (db *DB) Place(ctx context.Context, find Placer) error {
	if len(db.idx.mu.unplaced) == 0 {
		return nil
	}
	var (
		errs  error
		found = make([]telem.TimeRange, len(db.idx.mu.unplaced))
	)
	for i, p := range db.idx.mu.unplaced {
		tr, ok, err := db.find(ctx, p, find)
		if err != nil {
			errs = errors.Join(errs, errors.Wrapf(err, "domain %v", p.TimeRange))
		} else if ok {
			found[i] = tr
		}
	}
	db.idx.mu.Lock()
	if !db.idx.unprotectedPlace(found) {
		db.idx.mu.Unlock()
		return errs
	}
	write := db.idx.indexPersist.prepare(0)
	db.idx.mu.Unlock()
	return errors.Join(errs, db.idx.run(write))
}

// find returns the range that f finds for p.
func (db *DB) find(
	ctx context.Context,
	p pointer,
	f Placer,
) (tr telem.TimeRange, ok bool, err error) {
	r, err := db.newReader(ctx, p, 0)
	if err != nil {
		return telem.TimeRange{}, false, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	return f(ctx, p.TimeRange, r)
}

// unprotectedPlace moves each unplaced pointer to its range in found, unless the range
// is zero or overlaps another pointer. It returns whether the index file must change.
// The caller must hold idx.mu.
func (idx *index) unprotectedPlace(found []telem.TimeRange) (changed bool) {
	var left []pointer
	for i, p := range idx.mu.unplaced {
		at, overlap := idx.unprotectedSearch(found[i])
		if overlap || found[i] == telem.TimeRangeZero {
			left = append(left, p)
			continue
		}
		if found[i] == p.TimeRange {
			idx.indexPersist.adopt()
		} else {
			changed = true
		}
		p.TimeRange = found[i]
		p.id = idx.unprotectedNextID()
		idx.mu.pointers = slices.Insert(idx.mu.pointers, at+1, p)
		idx.totalSize.Add(int64(p.size))
		idx.checkApart(at+1, at+1)
	}
	idx.mu.unplaced = left
	return changed
}

// unprotectedEntries returns the entries of the index file: the pointers, with each
// unplaced one where its right bound puts it. The caller must hold idx.mu and must not
// change the result.
func (idx *index) unprotectedEntries() []pointer {
	if len(idx.mu.unplaced) == 0 {
		return idx.mu.pointers
	}
	var (
		rest    = idx.mu.pointers
		entries = make([]pointer, 0, len(rest)+len(idx.mu.unplaced))
	)
	for _, u := range idx.mu.unplaced {
		i, _ := slices.BinarySearchFunc(
			rest,
			u.rightBound(),
			func(p pointer, ts telem.TimeStamp) int { return cmp.Compare(p.Start, ts) },
		)
		entries = append(append(entries, rest[:i]...), u)
		rest = rest[i:]
	}
	return append(entries, rest...)
}
