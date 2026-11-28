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
	"os"
	"slices"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/segment"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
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

// crashSessionEngine adapts Cesium to the crash harness. By default one writer takes
// every record as a Write, a Commit, and a Sync, so records share the blocks of a
// segment, and each is durable once its Sync returns. A record holds one stamp for each
// payload byte, the payload, its bitwise inverse, and its length on each stamp, so a
// read can tell a correct prefix of a record from a wrong one.
type crashSessionEngine struct {
	db   *cesium.DB
	stop func() error
	w    *cesium.Writer
	// perRecord opens and closes a writer for each record, and ack is the promise of
	// its commit then.
	perRecord bool
	ack       crash.Ack
}

// openCrashEnginePerRecord returns an Open function of an engine that writes each
// record through a writer of its own, and reads its commit as ack. It opens Cesium with
// opts.
func openCrashEnginePerRecord(
	ack crash.Ack,
	opts ...cesium.Option,
) func(context.Context, xfs.FS) (crash.Engine, error) {
	return func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
		e, err := newCrashSessionEngine(ctx, fs, opts...)
		if err != nil {
			return nil, err
		}
		e.perRecord, e.ack = true, ack
		return e, nil
	}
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
		cesium.WithRandom(rand.NewPCG(1, 2)),
		cesium.WithInstrumentation(PanicLogger()),
	}, opts...)...)
	if err != nil {
		return nil, err
	}
	e := &crashSessionEngine{db: db, stop: GoRun(ctx, db.Run)}
	for _, ch := range []cesium.Channel{
		{Key: sessionClock, Name: "clock", IsIndex: true, DataType: telem.TimestampT},
		{Key: sessionData, Name: "data", Index: sessionClock, DataType: telem.Uint8T},
		{
			Key:      sessionInverse,
			Name:     "inverse",
			Index:    sessionClock,
			DataType: telem.Uint8T,
		},
		{
			Key:      sessionLength,
			Name:     "length",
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
	if e.perRecord {
		w, err := e.db.OpenWriter(ctx, cfg)
		if err != nil {
			return 0, err
		}
		if _, _, err = w.Write(ctx, sessionFrame(r), nil); err == nil {
			_, _, err = w.Commit(ctx, nil)
		}
		if err = errors.Join(err, w.Close()); err != nil {
			return 0, err
		}
		return e.ack, nil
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
	if err := e.w.Sync(); err != nil {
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
	var err error
	if e.w != nil {
		err = e.w.Close()
	}
	return errors.Join(err, e.stop(), e.db.Close())
}

var _ = DescribeTable("Crash harness, pointer log, one writer",
	func(ctx SpecContext, profile crash.Profile) {
		MustSucceed(crash.Run(ctx, crash.Config{
			Open:      openCrashSessionEngine(checkedReads(profile)...),
			Commits:   8,
			Stride:    1,
			Profile:   profile,
			Corrupt:   func(err error) bool { return errors.Is(err, place.ErrCorrupt) },
			LossStart: segmentLossStart,
		}))
	},
	Entry("Durable, Strict", crash.Strict),
	Entry("Durable, Partial", crash.Partial),
	Entry("Durable, OldCorruption", crash.OldCorruption),
	Entry("Durable, NewCorruption", crash.NewCorruption),
)

var _ = Describe("Check: a bad tail of a clock segment at open", func() {
	It("Should drop the commits with stamps in the tail from every key on the clock",
		func(ctx SpecContext) {
			disk := MustSucceed(fault.New(fault.Config{}))
			e := MustSucceed(newCrashSessionEngine(ctx, disk))
			// The stamps of record 1 fill the first block of the clock segment, so
			// records 2 and 3 are its tail.
			var first []byte
			for _, r := range []struct {
				id uint64
				n  int
			}{{1, segment.BlockSize / 8}, {2, 10}, {3, 10}} {
				payload := make([]byte, r.n)
				for i := range payload {
					payload[i] = byte(r.id + uint64(i))
				}
				if r.id == 1 {
					first = payload
				}
				MustSucceed(e.Commit(ctx, crash.Record{ID: r.id, Payload: payload}, 0))
			}
			image := MustSucceed(disk.Crash(fault.CrashConfig{}))
			// The run of the engine ends with the spec's context, so it closes here.
			Expect(e.Close()).To(Succeed())
			segs := sessionSegments(image, sessionClock)
			Expect(segs).To(HaveLen(1))
			f := MustSucceed(image.Open(
				strconv.FormatUint(uint64(sessionClock), 10)+"/"+segs[0],
				os.O_RDWR,
			))
			// The tail runs from the trailer of the first block to the end of its 4 KiB
			// disk block.
			from := int64(segment.BlockSize + segment.FixedTrailer)
			MustSucceed(f.WriteAt(make([]byte, 4096-from%4096), from))
			Expect(f.Close()).To(Succeed())
			re := MustSucceed(newCrashSessionEngine(ctx, image))
			DeferCleanup(func() { Expect(re.Close()).To(Succeed()) })
			Expect(re.Recovered(ctx)).To(Equal([]crash.Record{{ID: 1, Payload: first}}))
		})
})

var _ = Describe("Check: a bad tail of a data key's segment at open", func() {
	It("Should drop the commits with samples in the tail from every key on its clock, "+
		"and from no key on another clock", func(ctx SpecContext) {
		const otherClock, otherData = cesium.ChannelKey(5), cesium.ChannelKey(6)
		disk := MustSucceed(fault.New(fault.Config{}))
		e := MustSucceed(newCrashSessionEngine(ctx, disk))
		db := e.db
		Expect(db.CreateChannel(
			ctx,
			cesium.Channel{
				Key:      otherClock,
				Name:     "other_clock",
				IsIndex:  true,
				DataType: telem.TimestampT,
			},
			cesium.Channel{
				Key:      otherData,
				Name:     "other_data",
				Index:    otherClock,
				DataType: telem.Int64T,
			},
		)).To(Succeed())
		payload := func(id uint64, n int) []byte {
			b := make([]byte, n)
			for i := range b {
				b[i] = byte(id + uint64(i))
			}
			return b
		}
		// The 4-byte lengths of record 1 fill the first checked block of the length
		// segment, so record 2 alone has samples in the unfinished block after it.
		first := payload(1, segment.BlockSize/4)
		MustSucceed(e.Commit(ctx, crash.Record{ID: 1, Payload: first}, 0))
		other := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
			Channels: []cesium.ChannelKey{otherClock, otherData},
			Clock:    otherClock,
			Start:    100 * telem.SecondTS,
		}))
		MustSucceed2(other.Write(ctx, telem.MultiFrame(
			[]cesium.ChannelKey{otherClock, otherData},
			[]telem.Series{
				telem.NewSeriesSecondsTSV(100, 101, 102),
				telem.NewSeriesV[int64](100, 101, 102),
			},
		), nil))
		MustSucceed2(other.Commit(ctx, nil))
		Expect(other.Sync()).To(Succeed())
		Expect(other.Close()).To(Succeed())
		MustSucceed(e.Commit(ctx, crash.Record{ID: 2, Payload: payload(2, 10)}, 0))
		image := MustSucceed(disk.Crash(fault.CrashConfig{}))
		// The run of the engine ends with the spec's context, so it closes here.
		Expect(e.Close()).To(Succeed())
		segs := sessionSegments(image, sessionLength)
		Expect(segs).To(HaveLen(1))
		f := MustSucceed(image.Open(
			strconv.FormatUint(uint64(sessionLength), 10)+"/"+segs[0],
			os.O_RDWR,
		))
		size := MustSucceed(f.Stat()).Size()
		tail := segment.Config{}.FileOffset(segment.BlockSize)
		MustSucceed(f.WriteAt(make([]byte, size-tail), tail))
		Expect(f.Close()).To(Succeed())
		re := MustSucceed(newCrashSessionEngine(ctx, image))
		DeferCleanup(func() { Expect(re.Close()).To(Succeed()) })
		Expect(re.Recovered(ctx)).To(Equal([]crash.Record{{ID: 1, Payload: first}}))
		fr := MustSucceed(re.db.Read(
			ctx,
			telem.TimeRangeMax,
			otherClock,
			otherData,
		))
		Expect(fr.Get(otherClock).Len()).To(Equal(int64(3)))
		Expect(fr.Get(otherData).Len()).To(Equal(int64(3)))
	})
})
