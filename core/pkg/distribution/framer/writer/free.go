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
	"slices"
	"sync"

	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	xtime "github.com/synnaxlabs/x/time"
)

// freeWriteAlignments tracks a monotonically increasing alignment counter for each
// channel that Cesium does not store, shared across every writer opened on the service.
type freeWriteAlignments struct {
	// clock times the start of each counter.
	clock    xtime.Clock
	counters map[channel.Key]*telem.AlignmentCounter
	mu       sync.Mutex
}

// reserve returns the first alignment of a new domain for each key in keys.
func (f *freeWriteAlignments) reserve(
	keys []channel.Key,
) (map[channel.Key]telem.Alignment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	alignments := make(map[channel.Key]telem.Alignment, len(keys))
	for _, key := range keys {
		if _, ok := alignments[key]; ok {
			continue
		}
		c, ok := f.counters[key]
		if !ok {
			c = telem.NewAlignmentCounter(
				telem.LeadingDomainAt(telem.NewTimeStamp(f.clock.Now())),
			)
			f.counters[key] = c
		}
		a, err := c.Next()
		if err != nil {
			return nil, err
		}
		alignments[key] = a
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
	return &freeWriter{
		sync:         sync,
		writes:       s.cfg.Writes,
		relayStopped: s.cfg.RelayStopped,
		mode:         mode,
		group:        group,
		aligner:      a,
		gates:        g,
		controls:     s.controls,
		release:      release,
	}
}

// freeWriter writes the free channels of a writer into the distribution relay, and the
// leased virtual channels of a writer with no stored channels.
type freeWriter struct {
	branch
	aligner *aligner
	// writes is where the writer sends its frames for the relay to stream.
	writes       confluence.Inlet[relay.Response]
	relayStopped <-chan struct{}
	mode         Mode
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
func (w *freeWriter) Flow(sCtx signal.Context, opts ...confluence.Option) {
	o := confluence.NewOptions(opts)
	o.AttachClosables(w.Out)
	sCtx.Go(func(ctx context.Context) error {
		if w.release != nil {
			defer func() {
				w.controls.notify(w.gates.release())
				w.release()
			}()
		}
		return w.run(ctx, w.exec)
	}, o.Signal...)
}

func (w *freeWriter) exec(
	ctx context.Context,
	req Request,
) (telem.TimeStamp, bool, error) {
	switch req.Command {
	case CommandWrite:
		fr, refused := req.Frame, false
		if w.gates != nil {
			defer w.gates.end()
			fr, refused = w.gates.exclude(fr)
			if _, err := w.gates.drain(ctx, nil); err != nil {
				return 0, false, err
			}
			fr = w.gates.discard(fr)
			refused = refused || len(w.gates.dropped) > 0
		}
		w.writeRefused = w.writeRefused || refused
		if w.mode.stream() {
			if err := sendWrite(
				ctx,
				w.writes,
				w.relayStopped,
				relay.Response{
					Frame:   w.aligner.align(fr),
					Group:   w.group,
					Repeats: w.aligner.repeats(fr),
					Aligned: w.aligner.kept,
				},
			); err != nil {
				return 0, false, err
			}
		}
		return 0, !refused, nil
	case CommandCommit:
		authorized := !w.writeRefused
		w.writeRefused = false
		return 0, authorized, nil
	case CommandSetAuthority:
		if w.gates == nil {
			return 0, true, nil
		}
		transfers, err := w.gates.setAuthority(req.Config)
		if err != nil {
			return 0, false, err
		}
		w.controls.notify(transfers)
	case CommandOpen, CommandEndDomain:
		fallthrough
	default:
		return 0, true, nil
	}
	return 0, true, nil
}

// aligner sets the alignment and the unit of each series of a frame of channels that
// Cesium does not store, and times the series from the host's clock. It is not safe for
// concurrent use.
type aligner struct {
	// alignments is the next alignment of each channel.
	alignments map[channel.Key]telem.Alignment
	// units holds the unit of each channel that has one.
	units   map[channel.Key]uint16
	stamper *virtualStamper[channel.Key]
	// kept is true when the aligner keeps the alignment, the time range, and the unit
	// of each series.
	kept bool
}

// newAligner returns the aligner of channels. reserved holds the first alignment of
// each.
func newAligner(
	channels []channel.Channel,
	reserved map[channel.Key]telem.Alignment,
) *aligner {
	a := &aligner{
		alignments: make(map[channel.Key]telem.Alignment, len(channels)),
		units:      make(map[channel.Key]uint16),
	}
	keys := make([]channel.Key, len(channels))
	for i, ch := range channels {
		keys[i] = ch.Key()
		a.alignments[ch.Key()] = reserved[ch.Key()]
		if ch.Unit != 0 {
			a.units[ch.Key()] = ch.Unit
		}
	}
	a.stamper = newVirtualStamper(keys)
	return a
}

// repeats returns the clocks whose time series fr holds beside the samples of a
// calculation session. The writer of each clock streams the same stamps in a frame of
// its own.
func (a *aligner) repeats(fr frame.Frame) channel.Keys {
	if !a.kept {
		return nil
	}
	var clocks channel.Keys
	for i, key := range fr.RawKeys() {
		if fr.ShouldExcludeRaw(i) || fr.RawSeriesAt(i).Clock != uint32(key) {
			continue
		}
		if _, held := a.alignments[key]; !held && !slices.Contains(clocks, key) {
			clocks = append(clocks, key)
		}
	}
	return clocks
}

func (a *aligner) align(fr frame.Frame) frame.Frame {
	if a.kept {
		return fr
	}
	a.stamper.stamp(fr.Frame)
	for rawI, s := range fr.RawSeries() {
		if fr.ShouldExcludeRaw(rawI) {
			continue
		}
		key := fr.RawKeyAt(rawI)
		s.Alignment, s.Unit = a.alignments[key], a.units[key]
		a.alignments[key] = s.Alignment.AddSamples(uint32(s.Len()))
		fr.SetRawSeriesAt(rawI, s)
	}
	return fr
}
