// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package writer_test

import (
	"bytes"
	"context"
	"math/rand/v2"
	"slices"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
)

// takerAt is the time from the start of a record's second to the sample of the session
// that takes the channels.
const takerAt = 500 * telem.MillisecondTS

// handoffChannels holds the two channels of the handoff engine, which the first open
// creates. kv is the disk of the key-value store of the
// first open, which no crash reaches.
type handoffChannels struct {
	channels []channel.Channel
	kv       *vfs.MemFS
}

// disk returns the disk of the key-value store for an open: that of the first open, or
// a copy of it, since the harness recovers an image while the first engine is open.
func (h *handoffChannels) disk() vfs.FS {
	if h.kv == nil {
		h.kv = vfs.NewCrashableMem()
		return h.kv
	}
	return h.kv.CrashClone(vfs.CrashCloneCfg{
		UnsyncedDataPercent: 100,
		RNG:                 rand.New(rand.NewPCG(1, 2)),
	})
}

// Resolve implements channel.Resolver.
func (h *handoffChannels) Resolve(
	_ context.Context,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	found := make(map[channel.Key]channel.Channel, len(keys))
	for _, ch := range h.channels {
		if slices.Contains(keys, ch.Key()) {
			found[ch.Key()] = ch
		}
	}
	return found, nil
}

func (h *handoffChannels) keys() channel.Keys {
	return channel.KeysFromChannels(h.channels)
}

// handoffEngine runs each record as a handoff of two channels between two sessions of a
// node on the pointer log. The holder writes the record at the second of its ID, one
// stamp per byte, with the bytes on one data channel and their reverse on the other,
// and commits none of them. The taker takes control, writes one sample after them, and
// commits, so the holder's samples commit first. The record is durable once both
// sessions close.
type handoffEngine struct {
	layer    *storage.Layer
	node     testutil.Node
	stop     func() error
	channels *handoffChannels
}

func openHandoffEngine(
	channels *handoffChannels,
) func(context.Context, xfs.FS) (crash.Engine, error) {
	return func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
		// The layer makes its directories with no directory sync, so the engine makes
		// them durable before Cesium writes in them.
		if _, err := fs.Sub("data/cesium"); err != nil {
			return nil, err
		}
		if err := errors.Join(fs.SyncDir(""), fs.SyncDir("data")); err != nil {
			return nil, err
		}
		logger, err := alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.NewNop()})
		if err != nil {
			return nil, err
		}
		layer, err := storage.OpenLayer(ctx, storage.LayerConfig{
			Instrumentation: alamos.New("crash", alamos.WithLogger(logger)),
			Dirname:         "data",
			Version:         "0.0.0",
			KVFS:            channels.disk(),
			TSFS:            fs,
			Random:          rand.NewPCG(1, 2),
			// A small log keeps the scan of the log at each recovery short.
			LogFileSize: 8 << 20,
			ClockKeys:   newClockKeys,
		})
		if err != nil {
			return nil, err
		}
		e := &handoffEngine{
			layer:    layer,
			stop:     GoRun(ctx, layer.Run),
			channels: channels,
		}
		e.node = testutil.OpenNode(ctx, distribution.LayerConfig{Storage: layer})
		if err = e.create(ctx); err != nil {
			return nil, errors.Join(err, e.Close(ctx))
		}
		e.node.Framer.SetChannelResolver(channels)
		layer.TS.SetRecordedClocks(nil)
		return e, nil
	}
}

// create makes the channels of e on the first open of a run. A later open makes
// nothing: the writer takes the type of each channel from the records of e.channels.
func (e *handoffEngine) create(ctx context.Context) error {
	if len(e.channels.channels) > 0 {
		return nil
	}
	created, err := e.node.CreateChannels(ctx, []channel.Channel{
		{Name: "bytes", DataType: telem.Uint8T},
		{Name: "mirror", DataType: telem.Uint8T},
	})
	if err != nil {
		return err
	}
	e.channels.channels = created
	return nil
}

func (e *handoffEngine) open(
	ctx context.Context,
	subject string,
	authority control.Authority,
	start telem.TimeStamp,
) (*writer.Writer, error) {
	return e.node.Framer.OpenWriter(ctx, writer.Config{
		ControlSubject:   control.Subject{Key: subject, Name: subject},
		Keys:             e.channels.keys(),
		Start:            start,
		Authorities:      []control.Authority{authority},
		EnableAutoCommit: new(false),
		Sync:             new(true),
	})
}

// write writes fr in w, and returns an error when w does not hold a channel of fr.
func write(w *writer.Writer, fr frame.Frame) error {
	authorized, err := w.Write(fr)
	if err == nil && !authorized {
		err = errors.New("the session does not hold a channel of the write")
	}
	return err
}

func (e *handoffEngine) Commit(
	ctx context.Context,
	r crash.Record,
	want crash.Ack,
) (crash.Ack, error) {
	start := telem.TimeStamp(r.ID) * telem.SecondTS
	holder, err := e.open(ctx, "holder", 100, start)
	if err != nil {
		return 0, err
	}
	if err = write(holder, e.frame(holder, start, r.Payload)); err != nil {
		return 0, errors.Join(err, holder.Close())
	}
	taker, err := e.open(ctx, "taker", 200, start)
	if err != nil {
		return 0, errors.Join(err, holder.Close())
	}
	err = write(taker, e.frame(taker, start+takerAt, []byte{0xA5}))
	if err == nil {
		_, _, err = taker.Commit()
	}
	if err = errors.Join(err, taker.Close(), holder.Close()); err != nil {
		return 0, err
	}
	return want, nil
}

// frame holds payload on the channels of e for w, at stamps one nanosecond apart from
// start.
func (e *handoffEngine) frame(
	w *writer.Writer,
	start telem.TimeStamp,
	payload []byte,
) frame.Frame {
	keys := e.channels.keys()
	return frame.NewMulti(
		channel.Keys{w.Clocks[keys[0]], keys[0], keys[1]},
		[]telem.Series{
			telem.NewSeries(stampsFrom(start, len(payload))),
			telem.NewSeries(slices.Clone(payload)),
			telem.NewSeries(reversedBytes(payload)),
		},
	)
}

func reversedBytes(p []byte) []byte {
	out := slices.Clone(p)
	slices.Reverse(out)
	return out
}

// read returns the samples of the two channels of e in tr, and the time of each sample
// of the first in rising order.
func (e *handoffEngine) read(
	ctx context.Context,
	tr telem.TimeRange,
) (stamps []telem.TimeStamp, data, mirror []byte, err error) {
	keys := e.channels.keys().Uint32()
	stamps, data, err = e.readTimed(ctx, tr, keys[0])
	if err != nil {
		return nil, nil, nil, err
	}
	_, mirror, err = e.readTimed(ctx, tr, keys[1])
	if err != nil {
		return nil, nil, nil, err
	}
	return stamps, data, mirror, nil
}

// readTimed returns the samples of key in tr, and their times in rising order.
func (e *handoffEngine) readTimed(
	ctx context.Context,
	tr telem.TimeRange,
	key cesium.ChannelKey,
) (stamps []telem.TimeStamp, data []byte, err error) {
	iter, err := e.layer.TS.OpenIterator(cesium.IteratorConfig{
		Channels: []cesium.ChannelKey{key},
		Timed:    []cesium.ChannelKey{key},
		Bounds:   tr,
	})
	if err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, iter.Close()) }()
	for ok := iter.SeekFirst(ctx) && iter.Next(ctx, telem.TimeSpanMax); ok; ok = iter.
		Next(ctx, telem.TimeSpanMax) {
		for k, s := range iter.Value().Entries() {
			if k == key {
				data = append(data, s.Data...)
			} else {
				stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
			}
		}
	}
	// Samples of two sessions have two clocks, whose series come apart.
	slices.Sort(stamps)
	return stamps, data, iter.Error()
}

// Recovered reads each record's samples. A record whose channels do not agree, or whose
// taker sample stands without the holder's samples, comes back with no payload, so the
// harness sees a wrong payload.
func (e *handoffEngine) Recovered(ctx context.Context) ([]crash.Record, error) {
	stamps, _, _, err := e.read(ctx, telem.TimeRangeMax)
	if err != nil {
		return nil, err
	}
	var records []crash.Record
	for _, stamp := range stamps {
		id := uint64(stamp / telem.SecondTS)
		if n := len(records); n == 0 || records[n-1].ID != id {
			records = append(records, crash.Record{ID: id})
		}
	}
	for i := range records {
		start := telem.TimeStamp(records[i].ID) * telem.SecondTS
		stamps, data, mirror, err := e.read(ctx, start.Range(start+takerAt))
		if err != nil {
			return nil, err
		}
		mirrored, _, err := e.readTimed(
			ctx,
			start.Range(start+takerAt),
			e.channels.keys().Uint32()[1],
		)
		if err != nil {
			return nil, err
		}
		at := start + takerAt
		taken, takenData, takenMirror, err := e.read(ctx, at.Range(at+1))
		if err != nil {
			return nil, err
		}
		holder := len(data) > 0 &&
			slices.Equal(stamps, stampsFrom(start, len(data))) &&
			slices.Equal(mirrored, stamps) &&
			bytes.Equal(mirror, reversedBytes(data))
		taker := len(taken)+len(takenData)+len(takenMirror) == 0 ||
			(slices.Equal(taken, []telem.TimeStamp{at}) &&
				bytes.Equal(takenData, []byte{0xA5}) &&
				bytes.Equal(takenMirror, []byte{0xA5}))
		if holder && taker {
			records[i].Payload = data
		}
	}
	return records, nil
}

// stampsFrom returns n stamps one nanosecond apart from start.
func stampsFrom(start telem.TimeStamp, n int) []telem.TimeStamp {
	stamps := make([]telem.TimeStamp, n)
	for i := range stamps {
		stamps[i] = start + telem.TimeStamp(i)
	}
	return stamps
}

func (e *handoffEngine) Close(ctx context.Context) error {
	return errors.Join(e.node.Close(), e.stop(), e.layer.Close(ctx))
}

// Each entry holds on the pointer log when each record's holder hands its channels to a
// taker with its samples uncommitted, and a crash comes before or after the commit of
// the holder's samples at the taker's first write. Reads check no segment byte by
// default, so Mixed, whose read faults can give back a wrong block, is left out.
var _ = DescribeTable("Handoff crash check",
	func(ctx SpecContext, ack crash.Ack, profile crash.Profile, ordered bool) {
		MustSucceed(crash.Run(ctx, crash.Config{
			Open:           openHandoffEngine(&handoffChannels{}),
			Commits:        8,
			Stride:         1,
			Profile:        profile,
			EntriesOrdered: ordered,
		}))
	},
	Entry("Durable, Strict", crash.Durable, crash.Strict, false),
	Entry("Durable, SyncErrors", crash.Durable, crash.SyncErrors, false),
	Entry("Durable, FullDisk", crash.Durable, crash.FullDisk, false),
	Entry("Durable, Partial", crash.Durable, crash.Partial, false),
	Entry("Durable, Partial, ordered", crash.Durable, crash.Partial, true),
)
