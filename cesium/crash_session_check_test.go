// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cesium_test

import (
	"context"
	"encoding/binary"
	"math/rand/v2"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

const (
	sessionClock cesium.ChannelKey = iota + 1
	sessionData
	sessionInverse
	sessionLength
)

func sessionKeys() []cesium.ChannelKey {
	return []cesium.ChannelKey{sessionClock, sessionData, sessionInverse, sessionLength}
}

// crashSessionEngine adapts Cesium to the crash harness. One writer takes
// every record as a Write, a Commit, and a Sync, so records share the blocks of a
// segment, and each is durable once its Sync returns. A record holds one stamp for each
// payload byte, the payload, its bitwise inverse, and its length on each stamp, so a
// read can tell a correct prefix of a record from a wrong one.
type crashSessionEngine struct {
	db          *cesium.DB
	stop        func() error
	w           *cesium.Writer
	closeWriter func() error
}

// openCrashSessionEngine returns an Open function of an engine whose one writer takes
// every record. It opens Cesium with opts.
func openCrashSessionEngine(
	opts ...cesium.Option,
) func(context.Context, xfs.FS) (crash.Engine, error) {
	return func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
		return newCrashSessionEngine(ctx, fs, opts...)
	}
}

func newCrashSessionEngine(
	ctx context.Context,
	fs xfs.FS,
	opts ...cesium.Option,
) (*crashSessionEngine, error) {
	db, err := cesium.Open(ctx, "", append([]cesium.Option{
		cesium.WithFS(fs),
		cesium.WithPointerLog(),
		cesium.WithLogFileSize(minLogFileSize),
		cesium.WithRandom(rand.NewPCG(1, 2)),
		cesium.WithInstrumentation(PanicLogger()),
	}, opts...)...)
	if err != nil {
		return nil, err
	}
	e := &crashSessionEngine{db: db, stop: GoRun(ctx, db.Run)}
	// The writer closes on ctx, which outlives the stop of the run.
	e.closeWriter = GoRun(ctx, func(runCtx context.Context) error {
		<-runCtx.Done()
		if e.w == nil {
			return nil
		}
		return e.w.Close(ctx)
	})
	for _, ch := range []cesium.Channel{
		{Key: sessionClock, IsIndex: true, DataType: telem.TimestampT},
		{Key: sessionData, Index: sessionClock, DataType: telem.Uint8T},
		{
			Key:      sessionInverse,
			Index:    sessionClock,
			DataType: telem.Uint8T,
		},
		{
			Key:      sessionLength,
			Index:    sessionClock,
			DataType: telem.Uint32T,
		},
	} {
		_, err = db.RetrieveChannel(ctx, ch.Key)
		if errors.Is(err, cesium.ErrChannelNotFound) {
			err = db.CreateChannel(ctx, ch)
		}
		if err != nil {
			return nil, errors.Combine(err, e.Close())
		}
	}
	return e, nil
}

func (e *crashSessionEngine) Commit(
	ctx context.Context,
	r crash.Record,
	_ crash.Ack,
) (crash.Ack, error) {
	start := telem.TimeStamp(r.ID) * telem.SecondTS
	cfg := cesium.WriterConfig{
		Channels: sessionKeys(),
		Clock:    sessionClock,
		Start:    start,
	}
	if e.w == nil {
		w, err := e.db.OpenWriter(ctx, cfg)
		if err != nil {
			return 0, err
		}
		e.w = w
	}
	if _, _, err := e.w.Write(ctx, sessionFrame(r), nil); err != nil {
		return 0, err
	}
	if _, _, err := e.w.Commit(ctx, nil); err != nil {
		return 0, err
	}
	if err := e.w.Sync(ctx); err != nil {
		return 0, err
	}
	return crash.Durable, nil
}

// sessionFrame returns the frame of r on the keys of the session engine.
func sessionFrame(r crash.Record) cesium.Frame {
	n := len(r.Payload)
	inverse, lengths := make([]byte, n), make([]uint32, n)
	for i, b := range r.Payload {
		inverse[i], lengths[i] = ^b, uint32(n)
	}
	return telem.MultiFrame(sessionKeys(), []telem.Series{
		clock(r.ID, n),
		telem.NewSeries(r.Payload),
		telem.NewSeries(inverse),
		telem.NewSeries(lengths),
	})
}

// Recovered reads each record in the second of its ID. A record whose samples all agree
// and reach its length comes back whole. A correct prefix shorter than its length is a
// commit that lost its tail, and does not come back. Any other record comes back with
// no payload, so the harness sees a wrong payload.
func (e *crashSessionEngine) Recovered(ctx context.Context) ([]crash.Record, error) {
	fr, err := e.db.Read(ctx, telem.TimeRangeMax, sessionClock)
	if err != nil {
		return nil, err
	}
	var ids []uint64
	for _, s := range fr.Get(sessionClock).Series {
		for i := 0; i+8 <= len(s.Data); i += 8 {
			stamp := telem.TimeStamp(binary.LittleEndian.Uint64(s.Data[i:]))
			ids = append(ids, uint64(stamp/telem.SecondTS))
		}
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	records := make([]crash.Record, 0, len(ids))
	for _, id := range ids {
		start := telem.TimeStamp(id) * telem.SecondTS
		fr, err = e.db.Read(ctx, start.Range(start+telem.SecondTS), sessionKeys()...)
		if err != nil {
			return nil, err
		}
		bytesOf := func(k cesium.ChannelKey) []byte {
			var b []byte
			for _, s := range fr.Get(k).Series {
				b = append(b, s.Data...)
			}
			return b
		}
		stamps, data := bytesOf(sessionClock), bytesOf(sessionData)
		inverse, lengths := bytesOf(sessionInverse), bytesOf(sessionLength)
		n := len(data)
		whole := n > 0 && len(stamps) == 8*n && len(inverse) == n &&
			len(lengths) == 4*n
		var length uint32
		for i := 0; whole && i < n; i++ {
			stamp := telem.TimeStamp(binary.LittleEndian.Uint64(stamps[8*i:]))
			l := binary.LittleEndian.Uint32(lengths[4*i:])
			if i == 0 {
				length = l
			}
			whole = stamp == start+telem.TimeStamp(i) && inverse[i] == ^data[i] &&
				l == length && uint32(n) <= length
		}
		switch {
		case !whole:
			records = append(records, crash.Record{ID: id})
		case uint32(n) == length:
			records = append(records, crash.Record{ID: id, Payload: data})
		}
	}
	return records, nil
}

func (e *crashSessionEngine) Close() error {
	return errors.Join(e.closeWriter(), e.stop(), e.db.Close())
}

var _ = DescribeTable("Crash harness, pointer log, one writer",
	func(ctx SpecContext, profile crash.Profile) {
		var opts []cesium.Option
		if faultsReads(profile) {
			opts = append(opts, cesium.WithReadsChecked())
		}
		MustSucceed(crash.Run(ctx, crash.Config{
			Open:    openCrashSessionEngine(opts...),
			Commits: 8,
			Stride:  1,
			Profile: profile,
			Corrupt: func(err error) bool { return errors.Is(err, place.ErrCorrupt) },
		}))
	},
	Entry("Durable, Strict", crash.Strict),
	Entry("Durable, Partial", crash.Partial),
	Entry("Durable, OldCorruption", crash.OldCorruption),
	Entry("Durable, NewCorruption", crash.NewCorruption),
)
