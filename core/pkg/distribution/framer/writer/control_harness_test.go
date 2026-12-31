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
	"context"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	cesiumtestutil "github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/relay"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/x/confluence"
	xcontrol "github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/observe"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtime "github.com/synnaxlabs/x/time"
	"github.com/synnaxlabs/x/validate"
)

// The control specs ran against Cesium writers before control moved to the framer.
// testDB and storageWriter give framer writers the Cesium API those specs use, so their
// assertions run unchanged.

// testDB is a Cesium DB whose writers are framer writers. It holds the records of the
// channels that a spec creates, as the channel table of the Core does, and resolves
// them for the framer.
type testDB struct {
	*cesium.DB
	svc    *writer.Service
	writes *confluence.Stream[relay.Response]
	// virtual holds the records of the virtual channels, and stored the records of the
	// others. CreateChannel makes each map when it is nil.
	virtual map[channel.Key]channel.Channel
	stored  map[channel.Key]channel.Channel
	mu      sync.Mutex
	// full is what the writers read as the state of the disk.
	full atomic.Bool
}

// storageConfig is the configuration of a Cesium writer before control moved to the
// framer.
type storageConfig struct {
	ErrOnUnauthorized *bool
	ControlSubject    xcontrol.Subject
	Channels          []cesium.ChannelKey
	// TimeGroups holds the stored channels that take their time together. With none,
	// all of them do.
	TimeGroups [][]cesium.ChannelKey
	// TimeOf is the channel whose stamps the stored channels take, or zero.
	TimeOf      cesium.ChannelKey
	Authorities []xcontrol.Authority
	Start       telem.TimeStamp
	Mode        writer.Mode
}

// controlUpdate is a batch of control transfers in Cesium keys.
type controlUpdate struct {
	Transfers []xcontrol.Transfer[cesium.ChannelKey]
}

// logFileSize is the smallest log file of the pointer log. Each open writes the whole
// file, and the default of 64 MiB takes about 0.35 s under the race detector.
const logFileSize = 8 << 20

var testKeys, testClocks atomic.Uint32

// openClockedDB opens a DB in fsys whose sessions read now as the time. Its close is
// bounded, so a session that never closes fails its spec and does not stall the suite.
func openClockedDB(
	ctx context.Context,
	fsys fs.FS,
	now xtime.Clock,
	opts ...cesium.Option,
) *testDB {
	GinkgoHelper()
	db := newTestDBOn(ctx, fsys, newTestRelay(10_000), now, opts...)
	DeferCleanup(func(ctx SpecContext) {
		Expect(within(
			"the close of the DB",
			func() error { return db.DB.Close(ctx) },
		)).To(Succeed())
	})
	StartRun(db.Run)
	return db
}

// expectSeconds expects ts to hold a sample of key at each of seconds, whose value is
// the second.
func expectSeconds(
	ctx context.Context,
	ts *cesium.DB,
	key channel.Key,
	seconds []telem.TimeStamp,
) {
	GinkgoHelper()
	Expect(storedValues(ctx, ts, telem.TimeRangeMax, uint32(key))).To(Equal(lo.Map(
		seconds, func(t telem.TimeStamp, _ int) int64 { return int64(t) },
	)))
	Expect(storedTimes(ctx, ts, uint32(key))).To(Equal(lo.Map(
		seconds,
		func(t telem.TimeStamp, _ int) telem.TimeStamp { return t * telem.SecondTS },
	)))
}

// newClockKeys returns n clock keys that name no channel, as the Core leases them.
func newClockKeys(_ context.Context, n int) ([]cesium.ChannelKey, error) {
	return lo.Times(n, func(int) cesium.ChannelKey {
		return uint32(channel.NewKey(1, channel.LocalKey(1_000_000+testClocks.Add(1))))
	}), nil
}

// GenerateChannelKey returns a channel key that no other spec uses.
func GenerateChannelKey() cesium.ChannelKey {
	return uint32(channel.NewKey(1, channel.LocalKey(60_000+testKeys.Add(1))))
}

// mustOpenDBOnFS opens a Cesium DB on fsys with opts, and a writer service over it. The
// DB closes when the spec or container that opens it ends.
func mustOpenDBOnFS(ctx context.Context, fsys fs.FS, opts ...cesium.Option) *testDB {
	GinkgoHelper()
	return openTestDBOn(ctx, fsys, newTestRelay(10_000), opts...)
}

// mustOpenRelayDB opens a test DB in memory whose writes go into a stream of buffer
// frames through r, which a spec can hook and stop.
func mustOpenRelayDB(ctx context.Context, r *testRelay) *testDB {
	GinkgoHelper()
	return openTestDBOn(ctx, fs.NewMem(), r)
}

func openTestDBOn(
	ctx context.Context,
	fsys fs.FS,
	r *testRelay,
	extra ...cesium.Option,
) *testDB {
	GinkgoHelper()
	db := newTestDBOn(ctx, fsys, r, xtime.Real, extra...)
	DeferCloseContext(db.DB)
	StartRun(db.Run)
	return db
}

// newTestDBOn opens a test DB that the caller runs and closes.
func newTestDBOn(
	ctx context.Context,
	fsys fs.FS,
	r *testRelay,
	now xtime.Clock,
	extra ...cesium.Option,
) *testDB {
	GinkgoHelper()
	// The DB takes the identity of the files in fsys, as the Core keeps it.
	id, _ := MustSucceed2(cesium.RootIdentity(fsys))
	opts := append(
		[]cesium.Option{
			cesium.WithFS(fsys),
			cesium.WithIdentity(id),
			cesium.WithLogFileSize(logFileSize),
			cesium.WithClockKeys(newClockKeys),
		},
		extra...,
	)
	db := MustSucceed(cesium.Open(ctx, "", opts...))
	db.SetRecordedClocks(nil)
	tdb := &testDB{
		DB:      db,
		writes:  r.Stream,
		virtual: make(map[channel.Key]channel.Channel),
	}
	tdb.svc = MustSucceed(writer.NewService(writer.ServiceConfig{
		TS:           db,
		Writes:       r,
		RelayStopped: r.stopped,
		Clock:        now,
		DiskFull:     tdb.full.Load,
	}))
	tdb.svc.SetChannelResolver(tdb)
	return tdb
}

// testRelay is the writes inlet of a test DB. Once armed, it runs a hook in the next
// send of a writer, before the frame goes into its stream. Closing stopped stops it as
// a relay that stops.
type testRelay struct {
	*confluence.Stream[relay.Response]
	stopped chan struct{}
	hook    func()
	armed   atomic.Bool
}

// newTestRelay returns a relay into a stream of buffer frames.
func newTestRelay(buffer int) *testRelay {
	return &testRelay{
		Stream:  confluence.NewStream[relay.Response](buffer),
		stopped: make(chan struct{}),
	}
}

// Inlet implements confluence.Inlet.
func (r *testRelay) Inlet() chan<- relay.Response {
	if r.armed.CompareAndSwap(true, false) {
		r.hook()
	}
	return r.Stream.Inlet()
}

// onSend runs hook in the next send of a writer, before the frame goes into the stream.
func (r *testRelay) onSend(hook func()) {
	r.hook = hook
	r.armed.Store(true)
}

// CreateChannel records chs. It fails on a key that is already recorded, as Cesium
// did.
func (db *testDB) CreateChannel(
	_ context.Context,
	chs ...cesiumtestutil.Channel,
) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.virtual == nil {
		db.virtual = make(map[channel.Key]channel.Channel)
	}
	if db.stored == nil {
		db.stored = make(map[channel.Key]channel.Channel)
	}
	for _, ch := range chs {
		key := channel.Key(ch.Key)
		if _, ok := db.record(key); ok {
			return errors.Wrapf(
				validate.ErrValidation,
				"channel %v already exists",
				key,
			)
		}
		records := db.stored
		if ch.Virtual {
			records = db.virtual
		}
		records[key] = channel.Channel{
			RawKey:   key,
			Virtual:  ch.Virtual,
			DataType: ch.DataType,
		}
	}
	return nil
}

// record returns the record of key. The caller holds db.mu.
func (db *testDB) record(key channel.Key) (channel.Channel, bool) {
	if ch, ok := db.virtual[key]; ok {
		return ch, true
	}
	ch, ok := db.stored[key]
	return ch, ok
}

// createStored creates a stored channel of dataType, and returns its key.
func (db *testDB) createStored(
	ctx context.Context,
	dataType telem.DataType,
) cesium.ChannelKey {
	GinkgoHelper()
	key := GenerateChannelKey()
	Expect(db.CreateChannel(
		ctx,
		cesiumtestutil.Channel{Key: key, DataType: dataType},
	)).To(Succeed())
	return key
}

// values returns the stored int64 samples of key in tr.
func (db *testDB) values(
	ctx context.Context,
	tr telem.TimeRange,
	key cesium.ChannelKey,
) []int64 {
	GinkgoHelper()
	return storedValues(ctx, db.DB, tr, key)
}

// storedValues returns the int64 samples of key that ts stores in tr.
func storedValues(
	ctx context.Context,
	ts *cesium.DB,
	tr telem.TimeRange,
	key cesium.ChannelKey,
) []int64 {
	GinkgoHelper()
	stored := MustSucceed(ts.Read(ctx, tr, key)).Get(key)
	values := make([]int64, 0, stored.Len())
	for _, s := range stored.Series {
		values = append(values, s.Unmarshal[int64]()...)
	}
	return values
}

// stamps returns the time of each stored sample of key.
func (db *testDB) stamps(ctx context.Context, key cesium.ChannelKey) []telem.TimeStamp {
	GinkgoHelper()
	return storedTimes(ctx, db.DB, key)
}

// storedTimes returns the time of each sample of key that ts stores.
func storedTimes(
	ctx context.Context,
	ts *cesium.DB,
	key cesium.ChannelKey,
) []telem.TimeStamp {
	GinkgoHelper()
	iter := MustSucceed(ts.OpenIterator(cesium.IteratorConfig{
		Channels: []cesium.ChannelKey{key},
		Timed:    []cesium.ChannelKey{key},
		Bounds:   telem.TimeRangeMax,
	}))
	defer func() { Expect(iter.Close()).To(Succeed()) }()
	stamps := []telem.TimeStamp{}
	for ok := iter.SeekFirst(ctx) && iter.Next(ctx, telem.TimeSpanMax); ok; ok = iter.
		Next(ctx, telem.TimeSpanMax) {
		for k, s := range iter.Value().Entries() {
			if k != key {
				stamps = append(stamps, s.Unmarshal[telem.TimeStamp]()...)
			}
		}
	}
	return stamps
}

// dropRecord removes the record of the channel key, as a committed delete does.
func (db *testDB) dropRecord(key cesium.ChannelKey) {
	db.mu.Lock()
	defer db.mu.Unlock()
	delete(db.virtual, channel.Key(key))
	delete(db.stored, channel.Key(key))
}

// setUnit gives the record of the stored channel key the unit, as a committed change
// does.
func (db *testDB) setUnit(key channel.Key, unit uint16) {
	db.mu.Lock()
	defer db.mu.Unlock()
	ch := db.stored[key]
	ch.Unit = unit
	db.stored[key] = ch
}

// addUnit gives the channel with key an entry for a unit with text.
func (db *testDB) addUnit(key channel.Key, unit uint16, text string) {
	db.mu.Lock()
	defer db.mu.Unlock()
	records := db.stored
	if _, ok := db.virtual[key]; ok {
		records = db.virtual
	}
	ch := records[key]
	ch.Units = maps.Clone(ch.Units)
	if ch.Units == nil {
		ch.Units = make(map[uint16]string)
	}
	ch.Units[unit] = text
	records[key] = ch
}

// Resolve implements channel.Resolver.
func (db *testDB) Resolve(
	_ context.Context,
	keys channel.Keys,
) (map[channel.Key]channel.Channel, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	records := make(map[channel.Key]channel.Channel, len(keys))
	for _, k := range keys {
		if r, ok := db.record(k); ok {
			records[k] = r
		}
	}
	return records, nil
}

// OpenWriter opens a framer writer on the channels of cfg.
func (db *testDB) OpenWriter(
	ctx context.Context,
	cfg storageConfig,
) (*storageWriter, error) {
	// The writer runs until it closes, as a Cesium writer did, not until the node that
	// opens it ends.
	w, err := db.svc.Open(context.WithoutCancel(ctx), writer.Config{
		ControlSubject: cfg.ControlSubject,
		Keys:           channel.KeysFromUint32(cfg.Channels),
		TimeGroups: lo.Map(
			cfg.TimeGroups,
			func(group []cesium.ChannelKey, _ int) channel.Keys {
				return channel.KeysFromUint32(group)
			},
		),
		TimeOf:            channel.Key(cfg.TimeOf),
		Start:             cfg.Start,
		Authorities:       cfg.Authorities,
		ErrOnUnauthorized: cfg.ErrOnUnauthorized,
		Mode:              cfg.Mode,
		EnableAutoCommit:  new(false),
		Sync:              new(true),
	})
	if err != nil {
		return nil, err
	}
	db.mu.Lock()
	virtual := lo.CountBy(cfg.Channels, func(k cesium.ChannelKey) bool {
		_, ok := db.virtual[channel.Key(k)]
		return ok
	})
	db.mu.Unlock()
	return &storageWriter{
		w:       w,
		writes:  db.writes,
		streams: len(cfg.Channels) > 0 && cfg.Mode != writer.ModePersistOnly,
		virtual: virtual == len(cfg.Channels),
	}, nil
}

// openSession opens a writer named name in mode on keys from start at auths. The writer
// syncs each commit and persists its auto-index each hour.
func (db *testDB) openSession(
	ctx context.Context,
	name string,
	mode writer.Mode,
	keys []cesium.ChannelKey,
	start telem.TimeStamp,
	autoCommit bool,
	auths ...xcontrol.Authority,
) *writer.Writer {
	GinkgoHelper()
	return MustSucceed(db.svc.Open(ctx, writer.Config{
		ControlSubject:           xcontrol.Subject{Key: name, Name: name},
		Keys:                     channel.KeysFromUint32(keys),
		Start:                    start,
		Mode:                     mode,
		Authorities:              auths,
		EnableAutoCommit:         new(autoCommit),
		AutoIndexPersistInterval: telem.Hour,
		Sync:                     new(true),
	}))
}

// Write writes fr through a writer of its own that starts at start, commits it, also
// after a write refused for no control, and closes the writer.
func (db *testDB) Write(
	ctx context.Context,
	start telem.TimeStamp,
	fr cesium.Frame,
) error {
	w, err := db.OpenWriter(ctx, storageConfig{
		ControlSubject: testSubject,
		Start:          start,
		Channels:       fr.KeysSlice(),
	})
	if err != nil {
		return err
	}
	_, err = w.Write(ctx, fr)
	if err == nil || errors.Is(err, xcontrol.ErrUnauthorized) {
		_, commitErr := w.Commit(ctx)
		err = errors.Join(err, commitErr)
	}
	return errors.Join(err, w.Close())
}

// writeSeconds writes, commits, and closes a writer of keys, stored int64 channels,
// with a sample of each at each of seconds. The value of a sample is its second.
func (db *testDB) writeSeconds(
	ctx context.Context,
	keys []cesium.ChannelKey,
	seconds ...telem.TimeStamp,
) error {
	GinkgoHelper()
	w, err := db.OpenWriter(ctx, storageConfig{
		ControlSubject: testSubject,
		Start:          seconds[0] * telem.SecondTS,
		Channels:       keys,
	})
	if err != nil {
		return err
	}
	_, err = w.Write(ctx, w.frame(keys, seconds...))
	if err == nil || errors.Is(err, xcontrol.ErrUnauthorized) {
		_, commitErr := w.Commit(ctx)
		err = errors.Join(err, commitErr)
	}
	return errors.Join(err, w.Close())
}

// ControlStates returns the state of control over each controlled channel.
func (db *testDB) ControlStates() controlUpdate {
	return controlUpdate{Transfers: lo.Map(
		db.svc.ControlStates(),
		func(s writer.ControlState, _ int) xcontrol.Transfer[cesium.ChannelKey] {
			return xcontrol.Transfer[cesium.ChannelKey]{To: toStorageState(&s)}
		},
	)}
}

// OnControlUpdate calls handler with each batch of control transfers.
func (db *testDB) OnControlUpdate(handler func(controlUpdate)) observe.Disconnect {
	return db.svc.OnControlUpdate(func(_ context.Context, u writer.ControlUpdate) {
		handler(controlUpdate{Transfers: lo.Map(
			u.Transfers,
			func(
				t xcontrol.Transfer[channel.Key],
				_ int,
			) xcontrol.Transfer[cesium.ChannelKey] {
				return xcontrol.Transfer[cesium.ChannelKey]{
					From: toStorageState(t.From),
					To:   toStorageState(t.To),
				}
			},
		)})
	})
}

func toStorageState(s *writer.ControlState) *xcontrol.State[cesium.ChannelKey] {
	if s == nil {
		return nil
	}
	return &xcontrol.State[cesium.ChannelKey]{
		Subject:   s.Subject,
		Resource:  uint32(s.Resource),
		Authority: s.Authority,
	}
}

// storageWriter gives a framer writer the API of a Cesium writer: a refusal for no
// control is an error that wraps control.ErrUnauthorized.
type storageWriter struct {
	w      *writer.Writer
	writes *confluence.Stream[relay.Response]
	// streams is true when the writer streams one frame for each write.
	streams bool
	// virtual is true when the writer holds only virtual channels, which commit
	// nothing.
	virtual bool
}

// clock returns the clock that storage picked for key, a stored channel of the writer.
func (w *storageWriter) clock(key cesium.ChannelKey) cesium.ChannelKey {
	GinkgoHelper()
	Expect(w.w.Clocks()).To(HaveKey(channel.Key(key)))
	return uint32(w.w.Clocks()[channel.Key(key)])
}

// frame returns a frame that holds a sample of each of keys, stored int64 channels, at
// each of seconds. The value of a sample is its second.
func (w *storageWriter) frame(
	keys []cesium.ChannelKey,
	seconds ...telem.TimeStamp,
) cesium.Frame {
	GinkgoHelper()
	return clockedFrame(w.w, channel.KeysFromUint32(keys), seconds...).ToStorage()
}

// clockedFrame returns a frame for w that holds a sample of each of keys, stored int64
// channels, at each of seconds. The value of a sample is its second.
func clockedFrame(
	w *writer.Writer,
	keys channel.Keys,
	seconds ...telem.TimeStamp,
) frame.Frame {
	GinkgoHelper()
	values := lo.Map(seconds, func(s telem.TimeStamp, _ int) int64 { return int64(s) })
	series := make([]telem.Series, len(keys))
	for i := range series {
		series[i] = telem.NewSeries(slices.Clone(values))
	}
	return timedFrame(w, seconds, keys, series...)
}

// timedFrame returns a frame for w that holds the series of each of keys, stored
// channels, at seconds.
func timedFrame(
	w *writer.Writer,
	seconds []telem.TimeStamp,
	keys channel.Keys,
	series ...telem.Series,
) frame.Frame {
	GinkgoHelper()
	var fr frame.Frame
	for i, key := range keys {
		Expect(w.Clocks()).To(HaveKey(key))
		clock := w.Clocks()[key]
		if len(fr.Get(clock).Series) == 0 {
			fr = fr.Append(clock, telem.NewSeriesSecondsTSV(seconds...))
		}
		fr = fr.Append(key, series[i])
	}
	return fr
}

// clocksOf returns the clocks that storage picked for keys, stored channels of w.
func clocksOf(w *writer.Writer, keys channel.Keys) channel.Keys {
	GinkgoHelper()
	return lo.Uniq(lo.Map(keys, func(key channel.Key, _ int) channel.Key {
		Expect(w.Clocks()).To(HaveKey(key))
		return w.Clocks()[key]
	}))
}

// createData creates a stored int64 channel on host for each of names, and returns
// their keys.
func createData(ctx context.Context, host testutil.Node, names ...string) channel.Keys {
	GinkgoHelper()
	return testutil.ChannelKeys(MustSucceed(host.CreateChannels(
		ctx,
		lo.Map(names, func(name string, _ int) channel.Channel {
			return channel.Channel{Name: name, DataType: telem.Int64T}
		}),
	)))
}

// Write writes fr and returns the frame the writer streams.
func (w *storageWriter) Write(
	_ context.Context,
	fr cesium.Frame,
) (cesium.Frame, error) {
	authorized, err := w.w.Write(frame.NewFromStorage(fr))
	if err != nil {
		return cesium.Frame{}, err
	}
	var written frame.Frame
	if w.streams {
		written = (<-w.writes.Outlet()).Frame
	}
	if !authorized {
		return written.ToStorage(), errors.Wrap(
			xcontrol.ErrUnauthorized,
			"write refused",
		)
	}
	return written.ToStorage(), nil
}

// Commit commits the channels the writer controls. A commit that only follows a refused
// write succeeds, as it did in Cesium: the writer returns its end. A writer of virtual
// channels commits nothing, so its commit is never refused.
func (w *storageWriter) Commit(context.Context) (telem.TimeStamp, error) {
	end, authorized, err := w.w.Commit()
	if err != nil {
		return 0, err
	}
	if !authorized && end == 0 && !w.virtual {
		return 0, errors.Wrap(xcontrol.ErrUnauthorized, "commit refused")
	}
	return end, nil
}

// SetAuthority sets the authority of the writer over the channels of cfg.
func (w *storageWriter) SetAuthority(cfg storageConfig) error {
	return w.w.SetAuthority(writer.Config{
		Keys:        channel.KeysFromUint32(cfg.Channels),
		Authorities: cfg.Authorities,
	})
}

// Close closes the writer.
func (w *storageWriter) Close() error { return w.w.Close() }

// expectUnauthorized asserts that a write was refused for lack of control. It does not
// check the frame, which holds the channels that the write did not refuse.
func expectUnauthorized(_ cesium.Frame, err error) {
	GinkgoHelper()
	Expect(err).To(MatchError(xcontrol.ErrUnauthorized))
}

// virtualChannel returns a virtual channel with the given key.
func virtualChannel(key cesium.ChannelKey) cesiumtestutil.Channel {
	return cesiumtestutil.Channel{Key: key, DataType: telem.Int64T, Virtual: true}
}

// controlRecorder holds each batch of control transfers that a service delivers.
type controlRecorder struct {
	mu      sync.Mutex
	updates []writer.ControlUpdate
}

func (r *controlRecorder) record(_ context.Context, u writer.ControlUpdate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updates = append(r.updates, u)
}

func (r *controlRecorder) batches() []writer.ControlUpdate {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.updates)
}

// storedChannel returns the record of a stored int64 channel with no index.
func storedChannel(key channel.Key) cesiumtestutil.Channel {
	return cesiumtestutil.Channel{Key: uint32(key), DataType: telem.Int64T}
}

// controlConfig returns the configuration of a sync writer of the subject name that
// starts at 10s with auth on keys and does not auto commit. The key of the subject is
// not its name, so a spec sees a mix of the two.
func controlConfig(
	name string,
	auth xcontrol.Authority,
	keys ...channel.Key,
) writer.Config {
	return writer.Config{
		ControlSubject:   xcontrol.Subject{Key: name + "-key", Name: name},
		Keys:             keys,
		Start:            10 * telem.SecondTS,
		Authorities:      []xcontrol.Authority{auth},
		EnableAutoCommit: new(false),
		Sync:             new(true),
	}
}

// domainDataFile matches the name of a domain data file of a channel.
var domainDataFile = regexp.MustCompile(`^[0-9a-f]{16}\.seg$`)

// errSegmentSyncFault is the error of a Sync of a segment file that a
// segmentSyncFaultFS fails.
var errSegmentSyncFault = errors.New("segment sync fault")

// segmentSyncFaultFS fails each Sync of a segment file while failing is set.
type segmentSyncFaultFS struct {
	fs.FS
	failing *atomic.Bool
}

func (f *segmentSyncFaultFS) Sub(name string) (fs.FS, error) {
	sub, err := f.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return &segmentSyncFaultFS{FS: sub, failing: f.failing}, nil
}

func (f *segmentSyncFaultFS) Open(name string, flag int) (fs.File, error) {
	file, err := f.FS.Open(name, flag)
	if err != nil || !strings.HasSuffix(name, ".seg") {
		return file, err
	}
	return segmentSyncFaultFile{File: file, failing: f.failing}, nil
}

type segmentSyncFaultFile struct {
	fs.File
	failing *atomic.Bool
}

func (f segmentSyncFaultFile) Sync() error {
	if f.failing.Load() {
		return errSegmentSyncFault
	}
	return f.File.Sync()
}

// dataSync matches the sync of a data file of key.
func dataSync(key channel.Key) Match { return dataCalls(key, OpSync) }

// dataCalls matches each of ops on a data file of key.
func dataCalls(key channel.Key, ops ...Op) Match {
	return func(c *Call) bool {
		dir, file := path.Split(c.Path)
		return slices.Contains(ops, c.Op) && domainDataFile.MatchString(file) &&
			path.Base(dir) == strconv.FormatUint(uint64(key), 10)
	}
}
