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
	"bytes"
	"context"
	"os"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/telem/testutil"
	"github.com/synnaxlabs/x/testutil"
)

const (
	crashClock cesium.ChannelKey = iota + 1
	crashData
	crashMirror
)

// crashEngine adapts Cesium to the crash harness. One record is one DB.Write of a frame
// at the second of its ID: one timestamp for each payload byte on the clock, the
// payload on a data channel, and the payload in reverse on a second data channel.
type crashEngine struct {
	db   *cesium.DB
	stop func() error
	// ack is the promise that the adapter reads into a commit of Cesium.
	ack crash.Ack
	// torn holds the keys of the segments that the error handler got as corrupt
	// before Open returned.
	torn set.Set[cesium.ChannelKey]
}

// errOpenRefused marks the error of an Open that the adapter could not finish.
var errOpenRefused = errors.New("crash adapter: open refused")

// segmentOfKey matches a segment and its key in the text of an error.
var segmentOfKey = regexp.MustCompile(`segment \d+ of channel (\d+)`)

// tornKeys records the keys of the segments that each error that wraps place.ErrCorrupt
// names, from the error handler of Cesium.
type tornKeys struct {
	mu   sync.Mutex
	keys set.Set[cesium.ChannelKey]
}

func (t *tornKeys) handle(err error) {
	if !errors.Is(err, place.ErrCorrupt) {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, m := range segmentOfKey.FindAllStringSubmatch(err.Error(), -1) {
		key, parseErr := strconv.ParseUint(m[1], 10, 32)
		if parseErr == nil {
			t.keys.Add(cesium.ChannelKey(key))
		}
	}
}

// snapshot returns the keys that t holds now.
func (t *tornKeys) snapshot() set.Set[cesium.ChannelKey] {
	t.mu.Lock()
	defer t.mu.Unlock()
	return set.New(t.keys.Slice()...)
}

// crashIdentity holds the identity of the database of a crash test off its disk, as the
// Core holds it in its metadata store, so a read fault in a recovery never hides it.
// Cesium stores the identity before it writes the first head, so each image that holds
// a head opens with it. Each crash test on the pointer log fixes the random source, so
// each new database of the test, in the workload or in a recovery, draws one identity.
type crashIdentity struct{ id atomic.Uint64 }

// option opens the database with the identity of c, and stores the identity of a new
// database in c.
func (c *crashIdentity) option() cesium.Option {
	return bothOptions(
		cesium.WithIdentity(c.id.Load()),
		cesium.WithIdentityStore(func(id uint64) error {
			if c.id.CompareAndSwap(0, id) || c.id.Load() == id {
				return nil
			}
			return errors.Newf(
				"a new database drew identity %016x, not the %016x of the test",
				id,
				c.id.Load(),
			)
		}),
	)
}

// bothOptions returns the option that applies a, then b.
func bothOptions[O ~func(P), P any](a, b O) O { return func(p P) { a(p); b(p) } }

// openCrashEngine returns an Open function that reads each Cesium commit as ack, and
// opens Cesium with opts.
func openCrashEngine(
	ack crash.Ack,
	opts ...func() cesium.Option,
) func(context.Context, xfs.FS) (crash.Engine, error) {
	var held crashIdentity
	return func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
		torn := &tornKeys{keys: set.New[cesium.ChannelKey]()}
		options := make([]cesium.Option, 0, 4+len(opts))
		options = append(
			options,
			cesium.WithFS(fs),
			held.option(),
			cesium.WithInstrumentation(PanicLogger()),
			cesium.WithErrorHandler(torn.handle),
		)
		for _, opt := range opts {
			options = append(options, opt())
		}
		db, err := cesium.Open(ctx, "", options...)
		if err != nil {
			return nil, errors.Mark(err, errOpenRefused)
		}
		// Open checks the tails of the open segments after an unclean stop, and hands
		// the error handler the ones that fail before it returns.
		e := &crashEngine{
			db:   db,
			stop: testutil.GoRun(ctx, db.Run),
			ack:  ack,
			torn: torn.snapshot(),
		}
		for _, ch := range []cesium.Channel{
			{Key: crashClock, IsIndex: true, DataType: telem.TimestampT},
			{Key: crashData, Index: crashClock, DataType: telem.Uint8T},
			{Key: crashMirror, Index: crashClock, DataType: telem.Uint8T},
		} {
			_, err = db.RetrieveChannel(ctx, ch.Key)
			if errors.Is(err, cesium.ErrChannelNotFound) {
				err = db.CreateChannel(ctx, ch)
			}
			if err != nil {
				return nil, errors.Combine(err, e.Close(ctx))
			}
		}
		return e, nil
	}
}

func reversed(payload []byte) []byte {
	out := slices.Clone(payload)
	slices.Reverse(out)
	return out
}

// clock returns the timestamps of the record id with n payload bytes: one for each
// byte, from the second of id.
func clock(id uint64, n int) telem.Series {
	start := telem.TimeStamp(id) * telem.SecondTS
	stamps := make([]telem.TimeStamp, n)
	for i := range stamps {
		stamps[i] = start + telem.TimeStamp(i)
	}
	return telem.NewSeries(stamps)
}

func (e *crashEngine) Commit(
	ctx context.Context,
	r crash.Record,
	_ crash.Ack,
) (crash.Ack, error) {
	frame := telem.MultiFrame(
		[]cesium.ChannelKey{crashClock, crashData, crashMirror},
		[]telem.Series{
			clock(r.ID, len(r.Payload)),
			telem.NewSeries(r.Payload),
			telem.NewSeries(reversed(r.Payload)),
		},
	)
	start := telem.TimeStamp(r.ID) * telem.SecondTS
	if err := commitFrame(ctx, e.db, start, frame); err != nil {
		return 0, err
	}
	return e.ack, nil
}

// Recovered reads all three channels. A commit whose channels do not agree comes back
// unreadable when Open named a segment of one of its keys as corrupt, and with no
// payload otherwise, so the harness sees a wrong payload.
func (e *crashEngine) Recovered(ctx context.Context) ([]crash.Record, error) {
	frame, err := e.db.Read(ctx, telem.TimeRangeMax, crashClock, crashData, crashMirror)
	if err != nil {
		return nil, err
	}
	parts := map[uint64]map[cesium.ChannelKey][]byte{}
	for i, key := range frame.KeysSlice() {
		s := SeriesAt(frame, i)
		id := uint64(s.TimeRange.Start / telem.SecondTS)
		if parts[id] == nil {
			parts[id] = map[cesium.ChannelKey][]byte{}
		}
		parts[id][key] = append(parts[id][key], s.Data...)
	}
	records := make([]crash.Record, 0, len(parts))
	for id, p := range parts {
		r := crash.Record{ID: id}
		data := p[crashData]
		whole := bytes.Equal(p[crashClock], clock(id, len(data)).Data) &&
			bytes.Equal(p[crashMirror], reversed(data))
		if whole {
			r.Payload = data
		} else {
			r.Unreadable = e.torn.Contains(crashClock) ||
				e.torn.Contains(crashData) ||
				e.torn.Contains(crashMirror)
		}
		records = append(records, r)
	}
	slices.SortFunc(records, func(a, b crash.Record) int {
		return int(a.ID) - int(b.ID)
	})
	return records, nil
}

func (e *crashEngine) Close(ctx context.Context) error {
	return errors.Combine(e.stop(), e.db.Close(ctx))
}

// skipped reports if err is the error of a retrieve of a key whose directory Open
// skipped, which a damaged meta file or index causes.
func skipped(err error) bool { return errors.Is(err, cesium.ErrMetaInvalid) }

// run runs the harness on the adapter with one reading of a commit, one fault profile,
// and one run key. As Durable, a commit promises to survive a crash. As Visible, it
// promises only that a read sees it.
func run(
	ctx context.Context,
	ack crash.Ack,
	profile crash.Profile,
	runKey uint64,
	ordered bool,
) error {
	_, err := crash.Run(ctx, crash.Config{
		RunKey:         runKey,
		Open:           openCrashEngine(ack),
		Corrupt:        skipped,
		Commits:        8,
		Stride:         1,
		Profile:        profile,
		EntriesOrdered: ordered,
	})
	return err
}

// Each entry is what the harness finds in Cesium today, and why.
var _ = DescribeTable("Crash harness",
	func(
		ctx SpecContext,
		ack crash.Ack,
		profile crash.Profile,
		runKey uint64,
		rule crash.Rule,
		cause string,
	) {
		var v *crash.Violation
		err := run(ctx, ack, profile, runKey, false)
		Expect(errors.As(err, &v)).To(BeTrue(), "no violation: %v", err)
		Expect(v.Rule).To(Equal(rule))
		Expect(v.Detail).To(ContainSubstring(cause))
	},
	// No commit syncs a file, so a crash loses commits that Cesium acked.
	Entry("Durable, Strict: R1", crash.Durable, crash.Strict, uint64(0), crash.R1,
		"durable commit 1 is missing"),
	Entry("Durable, SyncErrors: R1", crash.Durable, crash.SyncErrors, uint64(0),
		crash.R1, "durable commit 1 is missing"),
	Entry("Durable, FullDisk: R1", crash.Durable, crash.FullDisk, uint64(0), crash.R1,
		"durable commit 1 is missing"),
	// A crash can tear the meta file of a channel that a create did not finish. Open
	// skips its directory, and the recovery fails at the retrieve of its key.
	Entry("Durable, Partial: R4", crash.Durable, crash.Partial, uint64(0), crash.R4,
		"Open skipped the directory of the channel"),
	Entry("Visible, Partial: R4", crash.Visible, crash.Partial, uint64(0), crash.R4,
		"Open skipped the directory of the channel"),
	Entry("Durable, Mixed: R4", crash.Durable, crash.Mixed, uint64(0), crash.R4,
		"Open skipped the directory of the channel"),
	Entry("Visible, Mixed: R4", crash.Visible, crash.Mixed, uint64(0), crash.R4,
		"Open skipped the directory of the channel"),
	// A meta file has no checksum. Open skips the directory of one that a corruption
	// damaged, and the recovery fails at the retrieve of its key, as R4 allows on a
	// damaged image. No commit syncs a file, so an image that it opens loses commits.
	Entry("Durable, OldCorruption: R1", crash.Durable, crash.OldCorruption, uint64(0),
		crash.R1, "durable commit 1 is missing"),
	// Open reads a meta file again after a bad read, so a one-time fault loses only the
	// commits that no sync made durable.
	Entry("Durable, OneTimeReadFaults: R1", crash.Durable, crash.OneTimeReadFaults,
		uint64(0), crash.R1, "durable commit 1 is missing"),
	// Open skips a channel whose meta file no read returns, and the recovery fails at
	// the retrieve of its key, as R4 allows. An image that it opens loses commits.
	Entry("Durable, RepeatedReadFaults: R1", crash.Durable, crash.RepeatedReadFaults,
		uint64(0), crash.R1, "durable commit 1 is missing"),
)

// With the directory changes in order, as ext4, XFS, APFS, and NTFS journals keep them,
// Cesium breaks the same rules.
var _ = DescribeTable("Crash harness, ordered entries",
	func(
		ctx SpecContext,
		ack crash.Ack,
		profile crash.Profile,
		rule crash.Rule,
		cause string,
	) {
		var v *crash.Violation
		err := run(ctx, ack, profile, 0, true)
		Expect(errors.As(err, &v)).To(BeTrue(), "no violation: %v", err)
		Expect(v.Rule).To(Equal(rule))
		Expect(v.Detail).To(ContainSubstring(cause))
	},
	Entry("Durable, Partial: R4", crash.Durable, crash.Partial, crash.R4,
		"Open skipped the directory of the channel"),
	Entry("Visible, Partial: R4", crash.Visible, crash.Partial, crash.R4,
		"Open skipped the directory of the channel"),
	Entry("Durable, Mixed: R4", crash.Durable, crash.Mixed, crash.R4,
		"Open skipped the directory of the channel"),
	Entry("Visible, Mixed: R4", crash.Visible, crash.Mixed, crash.R4,
		"Open skipped the directory of the channel"),
)

// Each entry holds. A Visible commit promises only that a read sees it, and each crash
// image holds the channels that CreateChannel made durable, which open whole.
var _ = DescribeTable(
	"Crash harness, holding",
	func(ctx SpecContext, ack crash.Ack, profile crash.Profile, runKey uint64) {
		Expect(run(ctx, ack, profile, runKey, false)).To(Succeed())
	},
	Entry("Visible, Strict", crash.Visible, crash.Strict, uint64(0)),
	Entry("Visible, FullDisk", crash.Visible, crash.FullDisk, uint64(0)),
	// Open reads a meta file again after a bad read.
	Entry(
		"Visible, OneTimeReadFaults",
		crash.Visible,
		crash.OneTimeReadFaults,
		uint64(0),
	),
	// Open skips a channel whose meta file no read returns, and the recovery fails at
	// the retrieve of its key, as R4 allows.
	Entry(
		"Visible, RepeatedReadFaults",
		crash.Visible,
		crash.RepeatedReadFaults,
		uint64(0),
	),
	// NewCorruption spoils each image that holds a change that no sync made durable.
	// The recovery refuses one whose meta file it damaged, as R4 allows, and loses no
	// commit on the others.
	Entry(
		"Durable, NewCorruption",
		crash.Durable,
		crash.NewCorruption,
		uint64(0),
	),
)

var _ = Describe("Crash adapter", func() {
	// open returns an adapter on an empty disk in memory.
	open := func(ctx SpecContext) *crashEngine {
		GinkgoHelper()
		e := testutil.MustSucceed(openCrashEngine(crash.Durable)(ctx, xfs.NewMem()))
		engine, ok := e.(*crashEngine)
		Expect(ok).To(BeTrue())
		return engine
	}
	// writeParts writes the record id to the channels of keys alone, as a crash that
	// keeps some of its files would leave it.
	writeParts := func(
		ctx SpecContext,
		e *crashEngine,
		id uint64,
		payload []byte,
		keys []cesium.ChannelKey,
	) {
		GinkgoHelper()
		start := telem.TimeStamp(id) * telem.SecondTS
		stamps := make([]telem.TimeStamp, len(payload))
		for i := range stamps {
			stamps[i] = start + telem.TimeStamp(i)
		}
		all := map[cesium.ChannelKey]telem.Series{
			crashClock:  telem.NewSeries(stamps),
			crashData:   telem.NewSeries(payload),
			crashMirror: telem.NewSeries(reversed(payload)),
		}
		series := make([]telem.Series, len(keys))
		for i, k := range keys {
			series[i] = all[k]
		}
		Expect(commitFrame(ctx, e.db, start, telem.MultiFrame(keys, series))).
			To(Succeed())
	}

	DescribeTable("Should return no payload for a commit whose channels do not agree",
		func(ctx SpecContext, keys []cesium.ChannelKey) {
			e := open(ctx)
			defer func() { Expect(e.Close(ctx)).To(Succeed()) }()
			payload := []byte("tacocat burrito")
			testutil.MustSucceed(
				e.Commit(ctx, crash.Record{ID: 1, Payload: payload}, crash.Durable),
			)
			writeParts(ctx, e, 2, payload, keys)
			records := testutil.MustSucceed(e.Recovered(ctx))
			Expect(records).To(HaveLen(2))
			Expect(records[0]).To(Equal(crash.Record{ID: 1, Payload: payload}))
			Expect(records[1].ID).To(Equal(uint64(2)))
			Expect(records[1].Payload).To(BeEmpty())
		},
		Entry("no mirror", []cesium.ChannelKey{crashClock, crashData}),
		Entry("no data", []cesium.ChannelKey{crashClock, crashMirror}),
	)

	It("Should return no payload for a commit whose clock is longer than its data",
		func(ctx SpecContext) {
			e := open(ctx)
			defer func() { Expect(e.Close(ctx)).To(Succeed()) }()
			payload := []byte("tacocat burrito")
			testutil.MustSucceed(
				e.Commit(ctx, crash.Record{ID: 2, Payload: payload}, crash.Durable),
			)
			// One more stamp in the same second, as a clock file that kept more than
			// its data files would read.
			after := 2*telem.SecondTS + telem.TimeStamp(len(payload))
			extra := telem.MultiFrame(
				[]cesium.ChannelKey{crashClock},
				[]telem.Series{telem.NewSeries([]telem.TimeStamp{after})},
			)
			Expect(commitFrame(ctx, e.db, after, extra)).To(Succeed())
			records := testutil.MustSucceed(e.Recovered(ctx))
			Expect(records).To(HaveLen(1))
			Expect(records[0].ID).To(Equal(uint64(2)))
			Expect(records[0].Payload).To(BeEmpty())
		},
	)

	DescribeTable(
		"Should return no payload for a commit whose clock file a crash changed",
		func(ctx SpecContext, change func(f xfs.File, size int64) error) {
			open := openCrashEngine(crash.Visible)
			disk := testutil.MustSucceed(fault.New(fault.Config{}))
			e := testutil.MustSucceed(open(ctx, disk))
			payload := bytes.Repeat([]byte{7}, 1400)
			for id := uint64(1); id <= 2; id++ {
				testutil.MustSucceed(
					e.Commit(
						ctx,
						crash.Record{ID: id, Payload: payload},
						crash.Visible,
					),
				)
			}
			Expect(e.Close(ctx)).To(Succeed())
			image := testutil.MustSucceed(disk.Crash(fault.CrashConfig{
				DataSurvivalRate:  1,
				EntrySurvivalRate: 1,
			}))
			f := testutil.MustSucceed(image.Open("1/1.domain", os.O_RDWR))
			Expect(change(f, testutil.MustSucceed(f.Stat()).Size())).To(Succeed())
			Expect(f.Close()).To(Succeed())
			e = testutil.MustSucceed(open(ctx, image))
			defer func() { Expect(e.Close(ctx)).To(Succeed()) }()
			records := testutil.MustSucceed(e.Recovered(ctx))
			Expect(records).To(HaveLen(2))
			Expect(records[0]).To(Equal(crash.Record{ID: 1, Payload: payload}))
			Expect(records[1].ID).To(Equal(uint64(2)))
			Expect(records[1].Payload).To(BeEmpty())
		},
		Entry("a block of zeros", func(f xfs.File, size int64) error {
			_, err := f.WriteAt(make([]byte, 4096), size-4096)
			return err
		}),
		Entry("a lost tail", func(f xfs.File, size int64) error {
			return f.Truncate(size - 4096)
		}),
	)
})

// commitFrame writes fr from start with one writer on the clock of its first channel,
// commits it, and closes the writer.
func commitFrame(
	ctx context.Context,
	db *cesium.DB,
	start telem.TimeStamp,
	fr cesium.Frame,
) error {
	keys := fr.KeysSlice()
	first, err := db.RetrieveChannel(ctx, keys[0])
	if err != nil {
		return err
	}
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    first.Clock(),
		Start:    start,
	})
	if err != nil {
		return err
	}
	if _, _, err = w.Write(ctx, fr, nil); err == nil {
		_, _, err = w.Commit(ctx, nil)
	}
	return errors.Join(err, w.Close(ctx))
}
