// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package checkpoint

import (
	"cmp"
	"os"
	"slices"

	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/set"
)

// defaultPartSize is the size of the sealed segment records in a head at which a switch
// moves them to a part.
const defaultPartSize = 8 << 20

// Index holds the parts that a head names, with the segment records of each. A switch
// finds the dead and cut records of each part against it.
type Index struct {
	parts []indexed
	// limit is the part identity limit.
	limit uint64
}

// indexed is a part with its segment records, in record order.
type indexed struct {
	part
	keys []uint32
	segs []state.Segment
}

// LoadParts reads each part that h names in the root fs, adds the segments of the parts
// that are not dead to s, the state that Read returns for h, and returns the index of
// the parts. It returns an error that wraps place.ErrCorrupt when a part is missing or
// fails its checks.
func LoadParts(fs xfs.FS, h Header, s *state.Snapshot) (*Index, error) {
	x := &Index{limit: s.Limits.Parts}
	for _, p := range h.parts {
		channels, err := readPart(fs, h.DB, p)
		if errors.Is(err, os.ErrNotExist) {
			err = errors.Wrapf(
				place.ErrCorrupt,
				"part %d that head %d names is missing",
				p.ID,
				h.Generation,
			)
		}
		if err != nil {
			return nil, err
		}
		x.parts = append(x.parts, index(p, channels))
	}
	x.merge(s)
	return x, nil
}

func index(p part, channels []channel) indexed {
	ip := indexed{part: p}
	for _, c := range channels {
		for _, seg := range c.segs {
			ip.keys = append(ip.keys, c.key)
			ip.segs = append(ip.segs, seg)
		}
	}
	return ip
}

// merge adds the segments of the parts of x that are not dead to s.
func (x *Index) merge(s *state.Snapshot) {
	added := make(map[uint32][]state.Segment)
	for _, p := range x.parts {
		for i, seg := range p.segs {
			if !p.dead(i) {
				added[p.keys[i]] = append(added[p.keys[i]], seg)
			}
		}
	}
	if len(added) == 0 {
		return
	}
	for i, c := range s.Channels {
		segs, ok := added[c.Key]
		if !ok {
			continue
		}
		delete(added, c.Key)
		for seg := range c.All() {
			segs = append(segs, *seg)
		}
		s.Channels[i] = newChannel(c.Key, segs)
	}
	for key, segs := range added {
		s.Channels = append(s.Channels, newChannel(key, segs))
	}
	slices.SortFunc(s.Channels, func(a, b *state.Channel) int {
		return cmp.Compare(a.Key, b.Key)
	})
}

// newChannel returns the state channel of key with segs, in any order.
func newChannel(key uint32, segs []state.Segment) *state.Channel {
	slices.SortFunc(
		segs,
		func(a, b state.Segment) int { return cmp.Compare(a.ID, b.ID) },
	)
	return state.NewChannel(key, segs...)
}

// tags returns a tag for each segment of the parts of x that is not dead.
func (x *Index) tags() []state.Tag {
	var tags []state.Tag
	for _, p := range x.parts {
		for i, seg := range p.segs {
			if !p.dead(i) {
				tags = append(tags, state.Tag{Part: p.ID, Segment: seg})
			}
		}
	}
	return tags
}

// refs returns the records of the parts of x that a head holds.
func (x *Index) refs() []part {
	refs := make([]part, len(x.parts))
	for i, p := range x.parts {
		refs[i] = p.part
	}
	return refs
}

// ids returns the identities of the parts of x.
func (x *Index) ids() set.Set[uint64] {
	ids := set.New[uint64]()
	for _, p := range x.parts {
		ids.Add(p.ID)
	}
	return ids
}

func (p *indexed) dead(i int) bool {
	return i/8 < len(p.Dead) && p.Dead[i/8]&(1<<(i%8)) != 0
}

func (p *indexed) kill(i int) {
	if len(p.Dead) == 0 {
		p.Dead = make([]byte, (len(p.segs)+7)/8)
	}
	p.Dead[i/8] |= 1 << (i % 8)
}

// deadCount returns the number of dead segment records of p.
func (p *indexed) deadCount() int {
	n := 0
	for i := range p.segs {
		if p.dead(i) {
			n++
		}
	}
	return n
}
