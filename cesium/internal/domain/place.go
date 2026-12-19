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
	"os"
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

// placer returns the time range of the samples of r, which the index file stores at
// stored. It returns false when it finds none.
type placer = func(
	ctx context.Context,
	stored telem.TimeRange,
	r RangeReader,
) (telem.TimeRange, bool, error)

// locator returns the time range that holds the samples of r, which the index file
// stores at stored, or zero when it is unknown. It also returns whether the next Place
// can give the domain a range.
type locator = func(
	ctx context.Context,
	stored telem.TimeRange,
	r RangeReader,
) (place telem.TimeRange, returns bool, err error)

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
	return describe(db.idx.unplacedEntries())
}

func describe(ptrs []pointer) []Unplaced {
	unplaced := make([]Unplaced, len(ptrs))
	for i, p := range ptrs {
		unplaced[i] = Unplaced{
			TimeRange: p.TimeRange,
			File:      fileKeyToName(p.fileKey),
			Size:      telem.Size(p.size),
		}
	}
	return unplaced
}

// Place gives each unplaced domain the range that find returns, so that readers see it,
// then writes the index once, unless every such range is the stored one. A domain stays
// unplaced when find returns false or an error, or when its range overlaps another
// domain. Place returns the errors of find and of the write. After a failed write,
// readers still see the placed domains, and the next write of the index saves them.
// Place must run before any writer or iterator opens on db.
func (db *DB) Place(ctx context.Context, find placer) error {
	var (
		idx     = db.idx
		left    []pointer
		changed bool
		errs    error
	)
	for _, p := range idx.mu.unplaced {
		tr, ok, err := db.find(ctx, p, find)
		if err == nil && ok && !idx.overlap(tr) {
			placed := p
			placed.TimeRange = tr
			if _, err = idx.insert(ctx, placed, false, nil); err == nil {
				changed = changed || tr != p.TimeRange
				continue
			}
		}
		if err != nil {
			errs = errors.Join(errs, errors.Wrapf(err, "domain %v", p.TimeRange))
		}
		left = append(left, p)
	}
	idx.mu.Lock()
	idx.mu.unplaced = left
	idx.mu.Unlock()
	if !changed {
		return errs
	}
	return errors.Join(errs, idx.persist())
}

// find returns the range that f finds for p.
func (db *DB) find(
	ctx context.Context,
	p pointer,
	f placer,
) (tr telem.TimeRange, ok bool, err error) {
	r, err := db.newReader(ctx, p, 0)
	if err != nil {
		return telem.TimeRange{}, false, err
	}
	defer func() { err = errors.Combine(err, r.Close()) }()
	return f(ctx, p.TimeRange, r)
}

// UnplacedIn returns the unplaced domains whose samples are all in tr, the range of a
// delete. The samples of a domain are in the range that locate returns, or in the gap
// beside its right bound when that range is unknown. UnplacedIn returns an error when
// tr reaches only a part of that range and the next open can place the domain, as
// deleted samples would then come back.
func (db *DB) UnplacedIn(
	ctx context.Context,
	tr telem.TimeRange,
	locate locator,
) ([]Unplaced, error) {
	var inside []pointer
	for _, p := range db.idx.unplacedEntries() {
		place, returns, err := db.reach(ctx, p, tr, locate)
		if tr.ContainsRange(place) {
			inside = append(inside, p)
			continue
		}
		if returns {
			return nil, errors.Join(errors.Newf(
				"cannot delete a part of the domain %v, which is out of reads but "+
					"can come back at the next open: delete all of %v, or restart "+
					"the Core and delete again",
				p.TimeRange,
				place,
			), err)
		}
	}
	return describe(inside), nil
}

// CheckUnplaced returns an error when tr reaches samples of an unplaced domain that the
// next open can place. Such samples need the timestamps in tr.
func (db *DB) CheckUnplaced(
	ctx context.Context,
	tr telem.TimeRange,
	locate locator,
) error {
	for _, p := range db.idx.unplacedEntries() {
		place, returns, err := db.reach(ctx, p, tr, locate)
		if returns {
			return errors.Join(errors.Newf(
				"cannot delete the timestamps of the domain %v, which is out of reads "+
					"but can come back at the next open: delete all of %v from this "+
					"channel first, or restart the Core to read it again",
				p.TimeRange,
				place,
			), err)
		}
	}
	return nil
}

// reach returns the range that holds the samples of the unplaced p, as locate does, or
// the gap beside its right bound when that range is unknown. It also returns whether tr
// reaches samples of p that the next open can place, and the error of a failed read.
func (db *DB) reach(
	ctx context.Context,
	p pointer,
	tr telem.TimeRange,
	locate locator,
) (place telem.TimeRange, returns bool, err error) {
	place, returns, err = db.find(ctx, p, locate)
	if err != nil {
		place, returns = telem.TimeRange{}, !errors.Is(err, os.ErrNotExist)
	}
	if place != (telem.TimeRange{}) {
		return place, returns &&
			max(tr.Start, place.Start) < min(tr.End, place.End) &&
			!db.idx.takenOutside(place, tr), err
	}
	// A domain that ends the gap can have taken the place of p, so a delete of that
	// domain counts too.
	place = db.idx.gap(p)
	return place, returns && tr.Start <= place.End && place.Start <= tr.End, err
}

func (idx *index) unplacedEntries() []pointer {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.mu.unplaced
}

// takenOutside reports whether a placed domain takes a part of place outside tr.
func (idx *index) takenOutside(place, tr telem.TimeRange) bool {
	return (place.Start < tr.Start && idx.overlap(place.Start.Range(tr.Start))) ||
		(tr.End < place.End && idx.overlap(tr.End.Range(place.End)))
}

// gap returns the time range from the right bound of the unplaced p to the next placed
// domain on the side of the lost bound, or all time when both bounds are lost. A placed
// domain that reaches the right bound took the place of p, so it does not end the gap.
func (idx *index) gap(p pointer) telem.TimeRange {
	if p.Start == 0 && p.End == 1 {
		return telem.TimeRangeMax
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	ptrs := idx.mu.pointers
	if p.Start == 0 {
		gap := p.TimeRange
		if i := idx.unprotectedFirstEndAfter(p.End - 1); i > 0 {
			gap.Start = ptrs[i-1].End
		}
		return gap
	}
	gap := p.Start.Range(telem.TimeStampMax)
	if i := slices.IndexFunc(
		ptrs,
		func(next pointer) bool { return next.Start > p.Start },
	); i >= 0 {
		gap.End = ptrs[i].Start
	}
	return gap
}

// DeleteUnplaced removes domains from the unplaced domains, so that no later Place
// shows them. Their bytes wait for a compaction. It returns the error of a failed write
// of the index, and then the next write saves the removal.
func (db *DB) DeleteUnplaced(domains []Unplaced) error {
	if len(domains) == 0 {
		return nil
	}
	idx := db.idx
	idx.mu.Lock()
	defer idx.mu.Unlock()
	var left []pointer
	for i, u := range describe(idx.mu.unplaced) {
		if !slices.Contains(domains, u) {
			left = append(left, idx.mu.unplaced[i])
		}
	}
	idx.mu.unplaced = left
	return idx.unprotectedPersist(0)
}

// unprotectedEntries returns the entries of the index file: the pointers, with each
// unplaced one where its right bound puts it. The caller must hold idx.mu and must not
// change the result.
func (idx *index) unprotectedEntries() []pointer {
	if len(idx.mu.unplaced) == 0 {
		return idx.mu.pointers
	}
	entries := slices.Concat(idx.mu.unplaced, idx.mu.pointers)
	slices.SortStableFunc(entries, func(a, b pointer) int {
		return cmp.Compare(a.rightBound(), b.rightBound())
	})
	return entries
}
