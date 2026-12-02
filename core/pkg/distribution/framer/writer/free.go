// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer

import (
	"context"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
)

// freeWriteAlignments tracks a monotonically increasing alignment counter for each free
// index channel and each free channel with no index, shared across every writer opened
// on the service.
type freeWriteAlignments struct {
	counters map[channel.Key]*telem.AlignmentCounter
	mu       sync.Mutex
}

// reserve returns the first alignment of a new domain for the index channel of each key
// in keys, or for the key itself when indexes holds no index for it.
func (f *freeWriteAlignments) reserve(
	keys []channel.Key,
	indexes map[channel.Key]channel.Key,
) (map[channel.Key]telem.Alignment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	alignments := make(map[channel.Key]telem.Alignment, len(keys))
	for _, key := range keys {
		idx, indexed := indexes[key]
		if !indexed {
			idx = key
		}
		if _, ok := alignments[idx]; ok {
			continue
		}
		c, ok := f.counters[idx]
		if !ok {
			c = telem.NewAlignmentCounter(telem.LeadingDomain)
			f.counters[idx] = c
		}
		a, err := c.Next()
		if err != nil {
			return nil, err
		}
		alignments[idx] = a
	}
	return alignments, nil
}

func (s *Service) newFree(
	mode Mode,
	sync bool,
	a *aligner,
	group uint32,
	g *gates,
	release func(),
) StreamWriter {
	w := &freeWriter{
		writes:       s.cfg.Writes,
		relayStopped: s.cfg.RelayStopped,
		mode:         mode,
		sync:         sync,
		group:        group,
		aligner:      a,
		gates:        g,
		controls:     s.controls,
		release:      release,
	}
	w.Transform = w.transform
	return w
}

// freeWriter writes the free channels of a writer into the distribution relay, and the
// leased virtual channels of a writer with no stored channels.
type freeWriter struct {
	aligner *aligner
	confluence.LinearTransform[Request, Response]
	// writes is where the writer sends its frames for the relay to stream.
	writes       confluence.Inlet[relay.Response]
	relayStopped <-chan struct{}
	// mode is the mode of the writer.
	mode Mode
	// sync is true if the writer should receive acknowledgments for all requests,
	// including Write commands.
	sync bool
	// gates gate the writes of the writer on its control of each leased virtual
	// channel. Free channels have no control, so gates is nil when the writer holds no
	// leased virtual channel.
	gates    *gates
	controls *controls
	// release releases the writer's hold on its leased virtual channels. It is nil for
	// a writer that holds none.
	release func()
	// group is the writer group identifier, used for server-side deduplication.
	group uint32
	// writeRefused is true when a write was refused for no control since the last
	// commit.
	writeRefused bool
}

// Flow implements confluence.Flow. A writer that holds leased virtual channels releases
// its gates and its hold when it exits.
func (w *freeWriter) Flow(ctx signal.Context, opts ...confluence.Option) {
	if w.release != nil {
		opts = append(opts, confluence.Defer(func() {
			w.controls.notify(w.gates.release())
			w.release()
		}))
	}
	w.LinearTransform.Flow(ctx, opts...)
}

func (w *freeWriter) transform(
	ctx context.Context,
	req Request,
) (res Response, ok bool, err error) {
	res = Response{Command: req.Command, SeqNum: req.SeqNum, Authorized: true}
	switch req.Command {
	case CommandWrite:
		fr, refused := req.Frame, false
		if w.gates != nil {
			fr, refused = w.gates.exclude(fr)
		}
		w.writeRefused = w.writeRefused || refused
		if w.mode.Stream() {
			if err = sendWrite(
				ctx,
				w.writes,
				w.relayStopped,
				relay.Response{Frame: w.aligner.align(fr), Group: w.group},
			); err != nil {
				return res, false, err
			}
		}
		res.Authorized = !refused
		return res, w.sync, nil
	case CommandCommit:
		res.Authorized = !w.writeRefused
		w.writeRefused = false
	case CommandSetAuthority:
		if w.gates == nil {
			break
		}
		var transfers []transfer
		transfers, res.Err = w.gates.setAuthority(req.Config)
		res.Authorized = res.Err == nil
		w.controls.notify(transfers)
	case CommandOpen, CommandEndDomain:
	}
	return res, true, nil
}

// aligner sets the alignment of each series of a frame of channels that Cesium does not
// store, and times the series of the channels with no index from the host's clock. It
// is not safe for concurrent use.
type aligner struct {
	// indexes maps each channel with an index to that index channel's key.
	indexes map[channel.Key]channel.Key
	// alignments is the next alignment of each index channel and each channel with no
	// index.
	alignments map[channel.Key]telem.Alignment
	stamper    *unindexedStamper[channel.Key]
}

// newAligner returns the aligner of keys. indexes maps each key with an index to that
// index, and reserved holds the first alignment of each index and each key with no
// index.
func newAligner(
	keys []channel.Key,
	indexes map[channel.Key]channel.Key,
	reserved map[channel.Key]telem.Alignment,
) *aligner {
	a := &aligner{
		indexes:    indexes,
		alignments: make(map[channel.Key]telem.Alignment, len(keys)),
	}
	var unindexed []channel.Key
	for _, key := range keys {
		idx, indexed := indexes[key]
		if !indexed {
			idx = key
			unindexed = append(unindexed, key)
		}
		a.alignments[idx] = reserved[idx]
	}
	a.stamper = newUnindexedStamper(unindexed)
	return a
}

func (a *aligner) align(fr frame.Frame) frame.Frame {
	a.stamper.stamp(fr.Frame)
	var (
		idx channel.Key
		ok  bool
	)
	for rawI, s := range fr.RawSeries() {
		if fr.ShouldExcludeRaw(rawI) {
			continue
		}
		key := fr.RawKeyAt(rawI)
		if idx, ok = a.indexes[key]; ok {
			s.Alignment = a.alignments[idx]
		} else {
			s.Alignment = a.alignments[key]
			a.alignments[key] = s.Alignment.AddSamples(uint32(s.Len()))
		}
		fr.SetRawSeriesAt(rawI, s)
	}
	for rawI, rawKey := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(rawI) {
			continue
		}
		idx, ok = a.indexes[rawKey]
		if !ok || rawKey != idx {
			continue
		}
		s := fr.RawSeriesAt(rawI)
		a.alignments[idx] = a.alignments[idx].AddSamples(uint32(s.Len()))
	}
	return fr
}
