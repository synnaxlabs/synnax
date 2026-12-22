// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package signals

import (
	"context"
	"slices"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

// referenceChangeName is the name of the channel that announces the records whose
// holders changed.
const referenceChangeName = "sy_reference_change"

// PublishReferenceChanges declares the channel sy_reference_change. For each commit
// that adds or removes a link, Run writes to it the resource ID of each target of those
// links, once. A stream sends each sample only to a subject that can retrieve its
// target, as for the channels of PublishTable. It announces no link to a record of the
// private tables, which hold records that are not resources. Call it once every table
// with references is open: it fails when any other table that a reference points at
// names
// no resource type.
func (p *Provider) PublishReferenceChanges(
	ctx context.Context,
	private ...string,
) error {
	f := newReferenceFeed(private)
	for _, table := range p.cfg.DB.ReferencedTables() {
		if !f.private.Contains(table) && !resource.Type(table).IsValid() {
			return errors.Newf(
				"[signals] - referenced table %q names no resource type",
				table,
			)
		}
	}
	if err := p.add(ctx, f, &f.ch); err != nil {
		return err
	}
	// The feed goes first, so it starts each frame that it writes to.
	p.feeds = slices.Insert(p.feeds[:len(p.feeds)-1], 0, feed(f))
	return nil
}

// referenceFeed writes the target of each link that a commit adds or removes.
type referenceFeed struct {
	ch channel.Channel
	// private holds the tables whose records the feed does not announce.
	private set.Set[string]
	// targets and seen hold the work of one commit. Commits append one at a time, so
	// the feed reuses them.
	targets []gorp.Target
	seen    set.Set[gorp.Target]
	// peak is the most targets of a commit since the feed last freed them.
	peak int
}

// referenceRetained is the most targets that a referenceFeed keeps room for after a
// commit that uses less than a quarter of its peak.
const referenceRetained = 1024

func newReferenceFeed(private []string) *referenceFeed {
	return &referenceFeed{
		ch:      channel.Channel{Name: referenceChangeName, DataType: telem.StringT},
		private: set.New(private...),
		seen:    make(set.Set[gorp.Target]),
	}
}

func (f *referenceFeed) append(c gorp.Commit, fr framer.Frame) framer.Frame {
	defer f.reset()
	for _, ch := range c.Changes {
		for _, links := range [2][]gorp.Link{ch.Added, ch.Removed} {
			for _, l := range links {
				f.addTarget(l.Target)
			}
		}
	}
	if len(f.targets) == 0 {
		return fr
	}
	size := 0
	for _, target := range f.targets {
		size += 4 + len(target.Table) + 1 + len(target.Key)
	}
	data := make([]byte, 0, size)
	for _, target := range f.targets {
		data = appendSample(data, resourceOf(target))
	}
	series := telem.Series{DataType: telem.StringT, Data: data}
	if !fr.Empty() {
		return fr.Append(f.ch.Key(), series)
	}
	e := &referenceFrame{}
	e.keys[0], e.series[0] = f.ch.Key(), series
	return frame.NewMulti(e.keys[:1], e.series[:1])
}

// referenceFrame holds the entries of a frame that the feed starts, with room for the
// entry of one more feed, so the frame of a commit takes one allocation.
type referenceFrame struct {
	keys   [2]channel.Key
	series [2]telem.Series
}

// reset empties the work of a commit. It frees the work when the peak outgrew
// referenceRetained and the commit used less than a quarter of it, so commits of one
// size keep their room.
func (f *referenceFeed) reset() {
	used := len(f.targets)
	f.peak = max(f.peak, used)
	if f.peak > referenceRetained && used < f.peak/4 {
		f.targets = nil
		f.seen = make(set.Set[gorp.Target])
		f.peak = 0
		return
	}
	clear(f.targets)
	f.targets = f.targets[:0]
	clear(f.seen)
}

func (f *referenceFeed) addTarget(target gorp.Target) {
	if !f.private.Contains(target.Table) && !f.seen.Contains(target) {
		f.seen.Add(target)
		f.targets = append(f.targets, target)
	}
}

// records returns the Record of the channel: each sample is the resource ID of a
// target.
func (f *referenceFeed) records() map[channel.Key]Record {
	return map[channel.Key]Record{f.ch.Key(): {Of: parseTarget}}
}

func parseTarget(sample []byte) (resource.ID, error) {
	return resource.ParseID(string(sample))
}

// resourceOf returns the resource of target. The name of a referenced table is its
// resource type, which PublishReferenceChanges checks.
func resourceOf(target gorp.Target) resource.ID {
	return resource.ID{Type: resource.Type(target.Table), Key: target.Key}
}

// appendSample appends the text of id to data as one variable-length sample.
func appendSample(data []byte, id resource.ID) []byte {
	n := len(id.Type) + 1 + len(id.Key)
	data = telem.ByteOrder.AppendUint32(data, uint32(n))
	data = append(data, id.Type...)
	data = append(data, ':')
	return append(data, id.Key...)
}
