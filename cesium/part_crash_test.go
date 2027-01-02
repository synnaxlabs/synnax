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
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/checkpoint"
	"github.com/synnaxlabs/cesium/internal/log"
	"github.com/synnaxlabs/cesium/internal/place"
	"github.com/synnaxlabs/cesium/internal/state"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

const (
	partDelIndex cesium.ChannelKey = 1
	partDelData  cesium.ChannelKey = 2
	// partDelNudge is a key apart from the workload. A switch waits for an entry in the
	// live log, so a commit to partDelNudge goes before each switch.
	partDelNudge cesium.ChannelKey = 3
	// partDelCommits is the number of commits of the workload, of ten samples each.
	partDelCommits = 6
)

// partDelChannels are the channels of the workload and partDelNudge.
var partDelChannels = []testutil.Channel{
	{Key: partDelIndex, IsIndex: true, DataType: telem.TimestampT},
	{Key: partDelData, Index: partDelIndex, DataType: telem.Float64T},
	{Key: partDelNudge, IsIndex: true, DataType: telem.TimestampT},
}

// partDelTypes holds the data type of each of partDelChannels.
var partDelTypes = testutil.Types(partDelChannels...)

// partDelValues returns the values of the workload, less the ones in deleted. Commit i
// holds the stamps from (i+1)*100 s to (i+1)*100+9 s, and each value is its stamp in
// seconds.
func partDelValues(deleted telem.TimeRange) []float64 {
	var out []float64
	for i := range partDelCommits {
		for j := range 10 {
			s := (i+1)*100 + j
			if !deleted.ContainsStamp(telem.TimeStamp(s) * telem.SecondTS) {
				out = append(out, float64(s))
			}
		}
	}
	return out
}

// partDelWrite writes the commits of the workload to db, with the data types of types.
func partDelWrite(
	ctx context.Context,
	db *cesium.DB,
	types map[cesium.ChannelKey]telem.DataType,
) {
	GinkgoHelper()
	keys := []cesium.ChannelKey{partDelIndex, partDelData}
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Clock:    partDelIndex,
		Start:    100 * telem.SecondTS,
		Types:    types,
	}))
	for i := range partDelCommits {
		stamps := make([]telem.TimeStamp, 10)
		values := make([]float64, 10)
		for j := range stamps {
			s := (i+1)*100 + j
			stamps[j] = telem.TimeStamp(s) * telem.SecondTS
			values[j] = float64(s)
		}
		MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
			telem.NewSeries(stamps),
			telem.NewSeries(values),
		}), nil))
		MustSucceed2(w.Commit(ctx, nil))
	}
	Expect(w.Close(ctx)).To(Succeed())
}

// partDelOpen opens a DB on fs with a part at each switch and the smallest log files.
// An open of a crash image writes a log file into the image, and the spec holds the
// image until its check ends.
func partDelOpen(
	ctx context.Context,
	fs xfs.FS,
	clock *timetestutil.Clock,
	sizeCap telem.Size,
	opts ...cesium.Option,
) (*cesium.DB, error) {
	return cesium.Open(ctx, "", append([]cesium.Option{
		cesium.WithFS(fs), heldIdentity(fs),
		cesium.WithLogDeleteReserve(log.MinDeleteReserve),
		cesium.WithLogFileSize(8 * log.MinDeleteReserve),
		cesium.WithPartSize(1),
		cesium.WithFileSizeCap(sizeCap),
		cesium.WithClock(clock),
	}, opts...)...)
}

func partDelRead(ctx context.Context, db *cesium.DB) ([]float64, error) {
	fr, err := db.Read(ctx, telem.TimeRangeMax, partDelData)
	if err != nil {
		return nil, err
	}
	var out []float64
	for _, s := range fr.Get(partDelData).Series {
		out = append(out, s.Unmarshal[float64]()...)
	}
	return out, nil
}

// partDelRecover opens a DB on fs and returns the values that it reads once the part
// tags of its open apply. A writer open queues behind those tags in the state.
func partDelRecover(
	ctx context.Context,
	fs xfs.FS,
	sizeCap telem.Size,
) (values []float64, err error) {
	clock := timetestutil.NewClock(time.Unix(2_000_000, 0))
	db, err := partDelOpen(ctx, fs, clock, sizeCap)
	if err != nil {
		return nil, errors.Wrap(err, "open")
	}
	stop := GoRun(ctx, db.Run)
	defer func() { err = errors.Join(err, stop(), db.Close(ctx)) }()
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{partDelIndex, partDelData},
		Clock:    partDelIndex,
		Start:    10_000 * telem.SecondTS,
		Types:    partDelTypes,
	})
	if err != nil {
		return nil, errors.Wrap(err, "open writer")
	}
	if err = w.Close(ctx); err != nil {
		return nil, errors.Wrap(err, "close writer")
	}
	return partDelRead(ctx, db)
}

// partDelNudges returns a func that commits one sample to partDelNudge in db, each
// later than the one before. types holds the data type of each channel of db.
func partDelNudges(
	ctx context.Context,
	db *cesium.DB,
	types map[cesium.ChannelKey]telem.DataType,
) func() {
	stamp := 10_000 * telem.SecondTS
	return func() {
		GinkgoHelper()
		stamp += telem.SecondTS
		fr := telem.UnaryFrame(partDelNudge, telem.NewSeries([]telem.TimeStamp{stamp}))
		Expect(commitOn(ctx, db, partDelNudge, stamp, types, fr)).To(Succeed())
	}
}

// partDelSwitch calls nudge, moves clock past the switch interval, and waits until the
// state takes the parts of the next head of the DB that logs to h.
func partDelSwitch(h *heads, clock *timetestutil.Clock, nudge func()) {
	GinkgoHelper()
	// A switch that a clock move asked for while the log held no entry goes on at the
	// nudge, so the head that it writes counts as new.
	before := h.count()
	nudge()
	Eventually(clock.Pending).Should(BeNumerically(">", 0))
	clock.Advance(25 * time.Hour)
	Eventually(h.count).Should(BeNumerically(">", before))
}

type partDelImage struct {
	strict, lossy *fault.FS
	// acked is true for an image taken after the delete returned.
	acked bool
}

// partDelImages takes a strict and a lossy crash image of disk after each call that
// changes it, while armed.
type partDelImages struct {
	mu    sync.Mutex
	disk  *fault.FS
	armed bool
	acked bool
	list  []partDelImage
	err   error
}

func (im *partDelImages) set(armed, acked bool) {
	im.mu.Lock()
	defer im.mu.Unlock()
	im.armed, im.acked = armed, acked
}

func (im *partDelImages) take() {
	im.mu.Lock()
	defer im.mu.Unlock()
	if !im.armed || im.err != nil {
		return
	}
	strict, lossy, err := crashPair(im.disk, uint64(len(im.list))+1)
	if err != nil {
		im.err = err
		return
	}
	im.list = append(
		im.list,
		partDelImage{strict: strict, lossy: lossy, acked: im.acked},
	)
}

// over returns disk with an image after each call that can change it.
func (im *partDelImages) over(disk xfs.FS) *fstestutil.Interceptor {
	GinkgoHelper()
	on := fstestutil.Intercept(disk)
	on.After(fstestutil.Changes, im.take)
	return on
}

// partDropCommits is the number of commits to the keys after the create again, of ten
// samples each.
const partDropCommits = 4

// partDropValues returns the values of the first n commits after the create again.
// Commit i holds the stamps from 2000+100i s to 2009+100i s, and each value is its
// stamp in seconds, negated, so no value equals one from before the drop.
func partDropValues(n int) []float64 {
	out := make([]float64, 0, 10*n)
	for i := range n {
		for j := range 10 {
			out = append(out, -float64(2000+100*i+j))
		}
	}
	return out
}

// partDropRecover opens a DB on fs and reads the data key once the part tags of its
// open apply. It returns missing when the DB does not hold the key.
func partDropRecover(
	ctx context.Context,
	fs xfs.FS,
	sizeCap telem.Size,
) (missing bool, values []float64, err error) {
	clock := timetestutil.NewClock(time.Unix(2_000_000, 0))
	db, err := partDelOpen(ctx, fs, clock, sizeCap)
	if err != nil {
		return false, nil, errors.Wrap(err, "open")
	}
	stop := GoRun(ctx, db.Run)
	defer func() { err = errors.Join(err, stop(), db.Close(ctx)) }()
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: []cesium.ChannelKey{partDelNudge},
		Clock:    partDelNudge,
		Start:    100_000 * telem.SecondTS,
		Types: testutil.Types(testutil.Channel{
			Key:      partDelNudge,
			IsIndex:  true,
			DataType: telem.TimestampT,
		}),
	})
	if err != nil {
		return false, nil, errors.Wrap(err, "open writer")
	}
	if err = w.Close(ctx); err != nil {
		return false, nil, errors.Wrap(err, "close writer")
	}
	stored, err := db.Keys()
	if err != nil {
		return false, nil, errors.Wrap(err, "keys")
	}
	if !slices.ContainsFunc(stored, func(k cesium.StoredKey) bool {
		return k.Key == partDelData && !k.Deleted
	}) {
		return true, nil, nil
	}
	values, err = partDelRead(ctx, db)
	return false, values, err
}

// partedFaultWait bounds the wait for the head of a switch once a call of the disk
// failed, since the head may then never come. It sets only the pace of the commits.
const partedFaultWait = 2 * time.Second

// partedTimeout ends an entry whose switch never comes on a disk with no fault.
const partedTimeout = SpecTimeout(5 * time.Minute)

// partedEngine moves the clock of its database past the switch interval after each
// commit, and waits for the head of that switch. Each segment seals at its first write,
// and each switch moves the sealed segments to a part, so each commit reaches a part. A
// switch on a disk with no fault always ends in a head, so the wait has no bound of its
// own until a call of the disk fails.
type partedEngine struct {
	crash.Engine
	disk xfs.FS
	// failed is true once a call of disk failed with a fault of the profile.
	failed *atomic.Bool
	clock  *timetestutil.Clock
	parts  *atomic.Int64
	// ended reports that the entry of the engine ended.
	ended func() bool
	// counted is the generation of the newest head whose parts are in parts.
	counted uint64
}

func (e *partedEngine) Commit(
	ctx context.Context,
	r crash.Record,
	want crash.Ack,
) (crash.Ack, error) {
	ack, err := e.Engine.Commit(ctx, r, want)
	if err != nil {
		return ack, err
	}
	e.count()
	before := e.counted
	e.waitUntil(ctx, func() bool { return e.clock.Pending() > 0 },
		fmt.Sprintf("timer for the switch after head %d", before))
	e.clock.Advance(25 * time.Hour)
	e.waitUntil(ctx, func() bool { e.count(); return e.counted > before },
		fmt.Sprintf("head from the switch after head %d", before))
	return ack, nil
}

// Close closes the database, and counts the parts of a head that came after the last
// wait.
func (e *partedEngine) Close(ctx context.Context) error {
	err := e.Engine.Close(ctx)
	e.count()
	return err
}

// waitUntil returns once done reports true, or partedFaultWait after it finds that a
// call of the disk failed. When the entry ends first, it fails the spec with awaited,
// the name of what never came. It also returns once ctx ends, since the harness ends it
// for a break that it reports itself.
func (e *partedEngine) waitUntil(
	ctx context.Context,
	done func() bool,
	awaited string,
) {
	GinkgoHelper()
	var faulted time.Time
	for !done() {
		if e.ended() {
			Fail("no " + awaited + " before the entry ended")
		}
		if ctx.Err() != nil {
			return
		}
		if e.failed.Load() {
			if faulted.IsZero() {
				faulted = time.Now()
			}
			if time.Since(faulted) > partedFaultWait {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
}

// count adds the parts of the newest head to parts, once for each head.
func (e *partedEngine) count() {
	if g, parts := partedNewest(e.disk); g > e.counted {
		e.counted = g
		e.parts.Add(int64(parts))
	}
}

// partedNewest returns the generation of the newest head in fs that reads, and the
// number of part files in fs.
func partedNewest(fs xfs.FS) (uint64, int) {
	entries, err := fs.List("")
	if err != nil {
		return 0, 0
	}
	var newest uint64
	parts := 0
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".part") {
			parts++
		}
		hex, ok := strings.CutSuffix(name, ".head")
		if !ok {
			continue
		}
		g, err := strconv.ParseUint(hex, 16, 64)
		if err != nil || g <= newest {
			continue
		}
		if _, _, err = checkpoint.Read(fs, g); err == nil {
			newest = g
		}
	}
	return newest, parts
}

// partedRunKeys are the run keys of each entry.
var partedRunKeys = []uint64{0, 1, 4, 5, 12, 25}

// partedOptions returns the options of a DB on clock with a part at each switch. It
// reads each write back under a profile with read faults.
func partedOptions(
	clock *timetestutil.Clock,
	profile crash.Profile,
) []func() cesium.Option {
	opts := []func() cesium.Option{
		func() cesium.Option { return cesium.WithRandom(rand.NewPCG(5, 6)) },
		func() cesium.Option {
			return cesium.WithLogDeleteReserve(log.MinDeleteReserve)
		},
		func() cesium.Option {
			return cesium.WithLogFileSize(8 * log.MinDeleteReserve)
		},
		func() cesium.Option { return cesium.WithPartSize(1) },
		func() cesium.Option { return cesium.WithFileSizeCap(1) },
		func() cesium.Option { return cesium.WithClock(clock) },
	}
	if faultsReads(profile) {
		opts = append(opts, cesium.WithReadsChecked)
	}
	return opts
}

// crashFaulted returns the image of fs, a fault.FS with more than one read fault, after
// a crash.
func crashFaulted(fs xfs.FS, runKey uint64) xfs.FS {
	GinkgoHelper()
	disk, ok := fs.(*fault.FS)
	Expect(ok).To(BeTrue(), "%T", fs)
	Expect(len(disk.ReadFaults())).To(BeNumerically(">", 1))
	return MustSucceed(disk.Crash(fault.CrashConfig{RunKey: runKey}))
}

// partedCorrupt reports whether err tells of corrupt data in a run of profile.
func partedCorrupt(profile crash.Profile, err error) bool {
	if profile == crash.NewCorruption && errors.Is(err, errOpenRefused) {
		return false
	}
	return errors.Is(err, place.ErrCorrupt) || skipped(err)
}

// noteFaults returns disk with a flag that is true once a call on it failed with an I/O
// error or a full disk.
func noteFaults(disk xfs.FS) (xfs.FS, *atomic.Bool) {
	GinkgoHelper()
	failed := &atomic.Bool{}
	on := fstestutil.Intercept(disk)
	on.Add(
		func(*fstestutil.Call) bool { return true },
		func(_ *fstestutil.Call, next func() error) error {
			err := next()
			if errors.Is(err, syscall.EIO) || errors.Is(err, syscall.ENOSPC) {
				failed.Store(true)
			}
			return err
		},
	)
	return on, failed
}

// runParted runs the harness on the pointer log with a part at each switch, and returns
// its counts and the number of part files that the heads of the workload named.
func runParted(
	ctx context.Context,
	runKey uint64,
	ack crash.Ack,
	profile crash.Profile,
	ordered bool,
) (crash.Result, int64) {
	GinkgoHelper()
	var (
		parts, skips atomic.Int64
		workload     atomic.Bool
		held         crashIdentity
	)
	ended := func() bool { return ctx.Err() != nil }
	open := func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
		GinkgoHelper()
		// The first call opens the workload. Its disk calls open the recoveries of
		// their images before it returns.
		first := workload.CompareAndSwap(false, true)
		clock := timetestutil.NewClock(time.Unix(1_000_000, 0))
		opts := append(
			partedOptions(clock, profile),
			held.option,
		)
		disk, failed := fs, (*atomic.Bool)(nil)
		if first {
			fs, failed = noteFaults(disk)
		}
		eng, err := openCrashEngine(ack, opts...)(ctx, fs)
		if profile == crash.RepeatedReadFaults && err != nil &&
			strings.Contains(err.Error(), "Open skipped a directory with its key") {
			// Both reads of a channel file failed, so the open skipped the channel and
			// keeps its files. An open after a crash, with no read fault, must have the
			// channel whole.
			skips.Add(1)
			fs = crashFaulted(fs, runKey)
			eng, err = openCrashEngine(ack, opts...)(ctx, fs)
		}
		if err != nil || !first {
			return eng, err
		}
		return &partedEngine{
			Engine: eng,
			disk:   disk,
			failed: failed,
			clock:  clock,
			parts:  &parts,
			ended:  ended,
		}, nil
	}
	res := MustSucceed(crash.Run(ctx, crash.Config{
		Open:           open,
		RunKey:         runKey,
		Commits:        8,
		Stride:         1,
		Profile:        profile,
		EntriesOrdered: ordered,
		// A failed sync can fail each later write. The first commit ends once its
		// switch made a part, so each workload names one.
		SyncErrorsAfter: 1,
		Corrupt:         func(err error) bool { return partedCorrupt(profile, err) },
	}))
	if n := skips.Load(); n > 0 {
		AddReportEntry("opens that skipped a channel", n)
	}
	return res, parts.Load()
}

// partFailGone is an index that a Drop takes out while the switches fail.
const partFailGone cesium.ChannelKey = 4

var errPartFail = errors.New("disk fault of the check")

// partFailStep is a call that a switch makes for a file with suffix.
type partFailStep struct {
	suffix, call string
	// stays fails the removal of the file too.
	stays bool
}

// partFailRule fails the calls of step on the files in the root of disk, before the
// call reaches the disk.
type partFailRule struct {
	step partFailStep
	disk xfs.FS
	mu   sync.Mutex
	// header and created are guarded by mu. header is true when the last write was that
	// of a header: one switch writes the files with a suffix at a time, so it tells
	// whether the next sync is that of the header. created is the file of step whose
	// directory entry no sync covered yet.
	header  bool
	created string
}

func (r *partFailRule) do(c *fstestutil.Call, next func() error) error {
	var err error
	if c.Op == fstestutil.OpSyncDir {
		err = r.syncDir(c.Path)
	} else if strings.HasSuffix(c.Path, r.step.suffix) && r.name(c) == r.step.call {
		err = errPartFail
	}
	if err != nil {
		return err
	}
	return next()
}

// name returns the name that a step gives c, or "" for a call that no step names.
func (r *partFailRule) name(c *fstestutil.Call) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch c.Op {
	case fstestutil.OpOpen:
		if c.Flag&os.O_CREATE == 0 {
			return "read"
		}
		if r.step.call == "directory sync" {
			r.created = c.Path
		}
		return "open"
	case fstestutil.OpWriteAt:
		r.header = c.Offset == 0
		return r.part("write")
	case fstestutil.OpSync:
		return r.part("sync")
	case fstestutil.OpRemove:
		// A removal of no file does no work.
		if exists, err := r.disk.Exists(
			c.Path,
		); r.step.stays &&
			(exists || err != nil) {
			return r.step.call
		}
	case fstestutil.OpRead, fstestutil.OpReadAt, fstestutil.OpWrite, fstestutil.OpSub,
		fstestutil.OpRename, fstestutil.OpTruncate, fstestutil.OpSyncDir:
	default:
	}
	return ""
}

func (r *partFailRule) part(call string) string {
	if r.header {
		return "header " + call
	}
	return "body " + call
}

// syncDir fails from the open of a file of the step until the sync after its removal.
func (r *partFailRule) syncDir(name string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.created == "" || name != "." {
		return nil
	}
	exists, err := r.disk.Exists(r.created)
	if !exists {
		r.created = ""
	}
	return errors.Join(errPartFail, err)
}

// inRoot matches each call on the root of a DB or on a file in it.
func inRoot(c *fstestutil.Call) bool { return path.Dir(c.Path) == "." }

// createsHead matches the open of a new head.
func createsHead(c *fstestutil.Call) bool {
	return c.Op == fstestutil.OpOpen && c.Flag&os.O_CREATE != 0 &&
		strings.HasSuffix(c.Path, ".head")
}

// partFailState is what the DB holds: the values of partDelData, and the stamps of
// partFailGone in seconds, with whether the DB has that channel.
type partFailState struct {
	data, gone []int
	missing    bool
}

func (s partFailState) String() string {
	if s.missing {
		return fmt.Sprintf("%v, no other channel", s.data)
	}
	return fmt.Sprintf("%v, %v", s.data, s.gone)
}

// partFailRead returns what db holds, or an error when the size of a key is not that of
// its samples.
func partFailRead(ctx context.Context, db *cesium.DB) (string, error) {
	return partFailReadKept(ctx, db, nil)
}

// partFailReadKept is partFailRead for a DB whose sizes also hold kept, by key.
func partFailReadKept(
	ctx context.Context,
	db *cesium.DB,
	kept map[cesium.ChannelKey]telem.Size,
) (string, error) {
	values, err := partDelRead(ctx, db)
	if err != nil {
		return "", err
	}
	var s partFailState
	for _, v := range values {
		s.data = append(s.data, int(v))
	}
	if err = partFailSizes(
		db, len(values), kept, partDelIndex, partDelData,
	); err != nil {
		return "", err
	}
	stored, err := db.Keys()
	if err != nil {
		return "", err
	}
	s.missing = !slices.ContainsFunc(stored, func(k cesium.StoredKey) bool {
		return k.Key == partFailGone && !k.Deleted
	})
	if s.missing {
		return s.String(), nil
	}
	fr, err := db.Read(ctx, telem.TimeRangeMax, partFailGone)
	if err != nil {
		return "", err
	}
	for _, series := range fr.Get(partFailGone).Series {
		for _, t := range series.Unmarshal[telem.TimeStamp]() {
			s.gone = append(s.gone, int(t/telem.SecondTS))
		}
	}
	return s.String(), partFailSizes(db, len(s.gone), kept, partFailGone)
}

// partFailSizes returns an error when DB.Keys gives a size other than that of samples
// samples of 8 bytes, and that of kept, for one of keys.
func partFailSizes(
	db *cesium.DB,
	samples int,
	kept map[cesium.ChannelKey]telem.Size,
	keys ...cesium.ChannelKey,
) error {
	stored, err := db.Keys()
	if err != nil {
		return err
	}
	for _, k := range stored {
		want := telem.Size(8*samples) + kept[k.Key]
		if slices.Contains(keys, k.Key) && k.Size != want {
			return errors.Newf("key %d has size %d, not %d", k.Key, k.Size, want)
		}
	}
	return nil
}

// partFailLive reports whether log generation of fs has a header.
func partFailLive(fs xfs.FS, generation uint64) (live bool, err error) {
	f, err := fs.Open(log.Name(generation), os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	header := make([]byte, 512)
	if _, err = f.ReadAt(header, 0); err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	return slices.ContainsFunc(header, func(b byte) bool { return b != 0 }), nil
}

// partFailRecover opens a DB on image and returns what it reads. The sizes of that DB
// come from its newest head, so they also hold each segment whose kill the head keeps.
// When the log after that head is live, the DB writes the head of that log at once. It
// folds those kills, and the sizes are then exact.
func partFailRecover(ctx context.Context, image xfs.FS) (got string, err error) {
	kept, err := partKeptSizes(image)
	if err != nil {
		return "", errors.Wrap(err, "kept kills")
	}
	head, _ := partedNewest(image)
	live, err := partFailLive(image, head+1)
	if err != nil {
		return "", errors.Wrap(err, "the log after the newest head")
	}
	clock := timetestutil.NewClock(time.Unix(2_000_000, 0))
	db, err := partDelOpen(ctx, image, clock, telem.Byte)
	if err != nil {
		return "", errors.Wrap(err, "open")
	}
	stop := GoRun(ctx, db.Run)
	defer func() { err = errors.Join(err, stop(), db.Close(ctx)) }()
	if got, err = partFailReadKept(ctx, db, kept); err != nil && live {
		got, err = partFailRead(ctx, db)
	}
	return got, err
}

// partFailOp is a change of the DB, and the same change of the state that it must hold.
type partFailOp struct {
	do     func()
	change func(s *partFailState)
}

// partFailRun is a DB whose switches fail at one step while its FS is armed.
type partFailRun struct {
	disk *fault.FS
	// fs is the disk with the images, on which armed fails the calls of step.
	fs    *fstestutil.Interceptor
	step  partFailStep
	armed *fstestutil.Rule
	im    *partDelImages
	clock *timetestutil.Clock
	// watch makes each open of the database log to taken.
	watch  cesium.Option
	taken  *heads
	db     *cesium.DB
	nudges int
	mu     struct {
		sync.Mutex
		events []string
	}
	// states holds the state from before the first op and after each one, and starts
	// and ends the number of images at the start and the end of each op.
	states       []partFailState
	starts, ends []int
	// blind skips the read after each op. A read caches the records of the parts, so a
	// later switch reads no file for them.
	blind bool
}

// arm fails the calls of the step of r from now on. Any call on the root counts as a
// hit of the rule, so the caller waits for the failure.
func (r *partFailRun) arm() {
	GinkgoHelper()
	r.armed = r.fs.Add(inRoot, (&partFailRule{step: r.step, disk: r.disk}).do)
}

func (r *partFailRun) event(e string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.mu.events = append(r.mu.events, e)
}

func (r *partFailRun) events() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.mu.events)
}

// images returns the number of crash images.
func (r *partFailRun) images() int {
	r.im.mu.Lock()
	defer r.im.mu.Unlock()
	return len(r.im.list)
}

// commit writes the stamps from first to last, in seconds, to the clock of keys, and
// the same values to the other key.
func (r *partFailRun) commit(
	ctx context.Context,
	first, last int,
	keys ...cesium.ChannelKey,
) {
	GinkgoHelper()
	var (
		stamps []telem.TimeStamp
		values []float64
	)
	for s := first; s <= last; s++ {
		stamps = append(stamps, telem.TimeStamp(s)*telem.SecondTS)
		values = append(values, float64(s))
	}
	series := []telem.Series{telem.NewSeries(stamps), telem.NewSeries(values)}
	fr := telem.MultiFrame(keys, series[:len(keys)])
	Expect(commitOn(ctx, r.db, keys[0], stamps[0], partFailTypes, fr)).To(Succeed())
}

func (r *partFailRun) nudge(ctx context.Context) {
	GinkgoHelper()
	r.nudges++
	r.commit(ctx, 10_000+r.nudges, 10_000+r.nudges, partDelNudge)
}

func (r *partFailRun) switchHead(ctx context.Context) {
	GinkgoHelper()
	partDelSwitch(r.taken, r.clock, func() { r.nudge(ctx) })
}

// failSwitch asks for a switch and waits until it fails.
func (r *partFailRun) failSwitch(ctx context.Context) {
	GinkgoHelper()
	r.nudge(ctx)
	before, n := r.newest(), len(r.events())
	Eventually(r.clock.Pending).Should(BeNumerically(">", 0))
	r.clock.Advance(25 * time.Hour)
	Eventually(func() []string { return r.events()[n:] }).Should(Equal([]string{
		"failed",
	}))
	if r.step.stays {
		// The failed head is whole on disk, so a crash from here on can open it.
		before++
	}
	Expect(r.newest()).To(Equal(before))
}

func (r *partFailRun) newest() uint64 {
	g, _ := partedNewest(r.disk)
	return g
}

func (r *partFailRun) op(ctx context.Context, op partFailOp) {
	GinkgoHelper()
	r.starts = append(r.starts, r.images())
	op.do()
	r.ends = append(r.ends, r.images())
	next := r.states[len(r.states)-1]
	next.data, next.gone = slices.Clone(next.data), slices.Clone(next.gone)
	op.change(&next)
	r.states = append(r.states, next)
	if !r.blind {
		Expect(partFailRead(ctx, r.db)).To(Equal(next.String()))
	}
}

// check returns an error for each crash image that opens with a state other than the
// one after the last op that returned, or the one after the op that was open.
func (r *partFailRun) check(ctx context.Context) []string {
	var failures []string
	for i, img := range r.im.list {
		started, ended := 0, 0
		for k := range r.starts {
			if i >= r.starts[k] {
				started++
			}
			if i >= r.ends[k] {
				ended++
			}
		}
		for _, image := range []*fault.FS{img.strict, img.lossy} {
			got, err := partFailRecover(ctx, image)
			if err == nil && slices.ContainsFunc(
				r.states[ended:started+1],
				func(s partFailState) bool { return s.String() == got },
			) {
				continue
			}
			failures = append(failures, fmt.Sprintf(
				"image %d (lossy %t), after op %d of %d: %s, %v",
				i, image == img.lossy, ended, started, got, err,
			))
		}
		r.im.list[i] = partDelImage{}
	}
	return failures
}

func openPartFailRun(
	ctx context.Context,
	step partFailStep,
	opts ...cesium.Option,
) *partFailRun {
	GinkgoHelper()
	disk := MustSucceed(fault.New(fault.Config{}))
	r := &partFailRun{
		disk:  disk,
		im:    &partDelImages{disk: disk},
		clock: timetestutil.NewClock(time.Unix(1_000_000, 0)),
		step:  step,
	}
	r.fs = r.im.over(r.disk)
	r.watch, r.taken = watchHeads()
	r.open(ctx, opts...)
	return r
}

// open opens the DB on the disk of r with opts.
func (r *partFailRun) open(ctx context.Context, opts ...cesium.Option) {
	GinkgoHelper()
	r.db = MustSucceed(partDelOpen(
		ctx,
		r.fs,
		r.clock,
		telem.Byte,
		append(opts, r.watch, cesium.WithErrorHandler(func(err error) {
			if errors.Is(err, cesium.ErrCheckpointFailed) &&
				errors.Is(err, errPartFail) {
				r.event("failed")
				return
			}
			r.event(err.Error())
		}), cesium.WithClearHandler(func(err error) {
			r.event(fmt.Sprintf("%v cleared at head %d", err, r.newest()))
		}))...,
	))
}

var (
	partFailKeys  = []cesium.ChannelKey{partDelIndex, partDelData}
	partFailTypes = testutil.Types(
		testutil.Channel{Key: partDelIndex, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{
			Key:      partDelData,
			Index:    partDelIndex,
			DataType: telem.Float64T,
		},
		testutil.Channel{Key: partDelNudge, IsIndex: true, DataType: telem.TimestampT},
		testutil.Channel{Key: partFailGone, IsIndex: true, DataType: telem.TimestampT},
	)
)

// create makes the channels with their first samples, and switches until parts hold
// them. It returns the event of the first switch.
func (r *partFailRun) create(ctx context.Context) string {
	GinkgoHelper()
	first := partFailState{gone: []int{50, 51, 52, 53}}
	for s := 100; s <= 600; s += 100 {
		r.commit(ctx, s, s+9, partFailKeys...)
		for j := range 10 {
			first.data = append(first.data, s+j)
		}
	}
	r.commit(ctx, 50, 53, partFailGone)
	r.states = []partFailState{first}
	r.switchHead(ctx)
	cleared := fmt.Sprintf(
		"%v cleared at head %d", cesium.ErrCheckpointFailed, r.newest(),
	)
	Eventually(r.events).Should(Equal([]string{cleared}))
	r.switchHead(ctx)
	_, parts := partedNewest(r.disk)
	Expect(parts).To(BeNumerically(">", 0), "parts before the fault")
	return cleared
}

// write commits the samples from first to last.
func (r *partFailRun) write(ctx context.Context, first, last int) {
	GinkgoHelper()
	r.op(ctx, partFailOp{
		do: func() { r.commit(ctx, first, last, partFailKeys...) },
		change: func(s *partFailState) {
			for v := first; v <= last; v++ {
				s.data = append(s.data, v)
			}
		},
	})
}

// cut deletes the samples from first up to last.
func (r *partFailRun) cut(ctx context.Context, first, last int) {
	GinkgoHelper()
	r.op(ctx, partFailOp{
		do: func() {
			Expect(r.db.DeleteTimeRange(ctx, partFailKeys, nil, telem.TimeRange{
				Start: telem.TimeStamp(first) * telem.SecondTS,
				End:   telem.TimeStamp(last) * telem.SecondTS,
			})).To(Succeed())
		},
		change: func(s *partFailState) {
			s.data = slices.DeleteFunc(s.data, func(v int) bool {
				return v >= first && v < last
			})
		},
	})
}

// drop deletes the channel partFailGone, and waits until Run removes its files. The
// removal starts once a later entry of the log covers the Drop, and it ends with a sync
// of the root, which the fault of a switch also fails. A commit after the Delete
// covers the Drop, so that the removal ends before the next switch. The fault can fail
// the removal, which goes to the events that each caller checks.
func (r *partFailRun) drop(ctx context.Context) {
	GinkgoHelper()
	r.op(ctx, partFailOp{
		do: func() {
			Expect(r.db.Delete([]cesium.ChannelKey{partFailGone})).To(Succeed())
			r.nudge(ctx)
			Expect(r.db.WaitRemoved(
				ctx, []cesium.ChannelKey{partFailGone},
			)).To(Or(Succeed(), SatisfyAll(
				beMarked(cesium.ErrRemoveFailed),
				MatchError(errPartFail),
			)))
		},
		change: func(s *partFailState) { s.gone, s.missing = nil, true },
	})
}

// partKeptSizes returns, by key, the size of the samples of each record in the parts of
// the newest head of fs that only a kill of its segment marks, and that the head keeps.
func partKeptSizes(fs xfs.FS) (map[cesium.ChannelKey]telem.Size, error) {
	sizes := map[cesium.ChannelKey]telem.Size{}
	g, _ := partedNewest(fs)
	if g == 0 {
		return sizes, nil
	}
	h, s, err := checkpoint.Read(fs, g)
	if err != nil {
		return nil, err
	}
	index := checkpoint.NewIndex(h, s)
	o, err := checkpoint.New(checkpoint.Config{
		FS:         fs,
		DB:         h.DB,
		LogSize:    1 << 20,
		OnPrepared: func(uint64, error) {},
		OnFailed:   func(uint64, error) {},
		Executor:   func(f func()) { f() },
		Parts:      index,
	})
	if err != nil {
		return nil, err
	}
	// A kill marks only the records of the parts before it, so the size is that of the
	// records that the Drops leave less that of the records that every kill leaves.
	add := func(sign telem.Size, drops bool) error {
		for _, p := range index.Parts() {
			if err := o.Cache().Scan(
				p,
				func(key uint32) ([]state.Kill, bool) {
					return slices.DeleteFunc(
						slices.Clone(s.Kills),
						func(k state.Kill) bool {
							return k.Key != key || drops && !k.All
						},
					), true
				},
				func(key uint32, seg state.Segment) {
					sizes[key] += sign * seg.Pointers.Size()
				},
			); err != nil {
				return err
			}
		}
		return nil
	}
	if err = errors.Join(add(1, true), add(-1, false)); err != nil {
		return nil, err
	}
	maps.DeleteFunc(sizes, func(_ cesium.ChannelKey, size telem.Size) bool {
		return size == 0
	})
	return sizes, nil
}

// partKeptExecutor lets the owner of the heads make the next log before it writes a
// head, so the log can switch again while that write is held.
func partKeptExecutor() cesium.Option {
	return cesium.WithExecutor(func(f func()) {
		go func() {
			time.Sleep(10 * time.Millisecond)
			f()
		}()
	})
}

// advance asks for a switch.
func (r *partFailRun) advance(ctx context.Context) {
	GinkgoHelper()
	r.nudge(ctx)
	Eventually(r.clock.Pending).Should(BeNumerically(">", 0))
	r.clock.Advance(25 * time.Hour)
}

// unreadSwitch calls during while the next head is open, and then arms the fault, so
// the head after it cannot read the part that the next head wrote.
func (r *partFailRun) unreadSwitch(ctx context.Context, during func()) {
	GinkgoHelper()
	before, hold := r.newest(), r.fs.Hold(createsHead)
	r.advance(ctx)
	Eventually(hold.Held).Should(BeClosed())
	during()
	r.arm()
	r.advance(ctx)
	Eventually(func() (bool, error) { return partFailLive(r.disk, before+2) }).
		Should(BeTrue(), "the switch to the log after the held head")
	r.nudge(ctx)
	Expect(r.newest()).To(Equal(before))
	hold.Release()
	r.taken.await(before + 2)
	Expect(r.newest()).To(Equal(before + 2))
	Eventually(r.events).Should(ContainElement(
		ContainSubstring(cesium.ErrPartReadFailed.Error()),
	))
}

// refuse asks for a delete of the samples from first up to last, some of which are in a
// part that cannot be read. The DB must refuse it.
func (r *partFailRun) refuse(ctx context.Context, first, last int) {
	GinkgoHelper()
	Expect(r.db.DeleteTimeRange(ctx, partFailKeys, nil, telem.TimeRange{
		Start: telem.TimeStamp(first) * telem.SecondTS,
		End:   telem.TimeStamp(last) * telem.SecondTS,
	})).To(SatisfyAll(
		MatchError(cesium.ErrPartReadFailed), MatchError(errPartFail),
	))
}

var _ = Describe("Part tags at shutdown", func() {
	It("Should finish a head after the state closes without reporting a fault",
		func(ctx SpecContext) {
			mem := newOpenFS(xfs.NewMem())
			disk := fstestutil.Intercept(mem)
			clock := timetestutil.NewClock(
				time.Date(2026, time.November, 1, 0, 0, 0, 0, time.UTC),
			)
			faults := make(chan error, 4)
			db := DeferCloseContext(openDBOnFS(ctx, disk,
				cesium.WithClock(clock),
				cesium.WithErrorHandler(func(err error) { faults <- err }),
			))
			runCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			stop := GoRun(runCtx, db.Run)
			DeferCleanup(func() { Expect(stop()).To(Succeed()) })
			awaitSwitchArmed(clock)
			chs := withIndex(1, 2, telem.Int64T)
			Expect(write(ctx, db, telem.SecondTS, telem.UnaryFrame(
				cesium.ChannelKey(1),
				telem.NewSeriesV(telem.SecondTS),
			), chs...)).To(Succeed())
			gate := disk.Hold(nth(1, at(".head", fstestutil.OpOpen)))
			clock.Advance(25 * time.Hour)
			Eventually(gate.Held).Should(BeClosed())
			const live = "0000000000000002.log"
			Expect(mem.openUnder(live)).To(Equal(live))
			cancel()
			Eventually(mem.openUnder).WithArguments(live).Should(BeEmpty())
			gate.Release()
			Expect(stop()).To(Succeed())
			Expect(faults).ToNot(Receive())
		})
})

var _ = Describe("Check: a crash from a delete over parted segments to the next head",
	func() {
		DescribeTable(
			"Should never read a deleted sample again, and read each other sample",
			func(ctx SpecContext, sizeCap telem.Size) {
				disk := MustSucceed(fault.New(fault.Config{}))
				im := &partDelImages{disk: disk}
				clock := timetestutil.NewClock(time.Unix(1_000_000, 0))
				fs := im.over(disk)
				watch, taken := watchHeads()
				db := MustSucceed(partDelOpen(ctx, fs, clock, sizeCap, watch))
				stop := StartRun(db.Run)
				keys := []cesium.ChannelKey{partDelIndex, partDelData}
				nudge := partDelNudges(ctx, db, partDelTypes)
				partDelWrite(ctx, db, partDelTypes)
				partDelSwitch(taken, clock, nudge)
				partDelSwitch(taken, clock, nudge)
				_, parts := partedNewest(disk)
				Expect(parts).To(BeNumerically(">", 0), "parts after two switches")
				all := partDelValues(telem.TimeRange{})
				Expect(partDelRead(ctx, db)).To(Equal(all))

				// The delete trims the tail of commit 1 and the head of commit 4, and
				// takes out commits 2 and 3.
				cut := telem.NewRangeSeconds(205, 505)
				rest := partDelValues(cut)
				im.set(true, false)
				Expect(db.DeleteTimeRange(ctx, keys, nil, cut)).To(Succeed())
				im.set(true, true)
				Expect(partDelRead(ctx, db)).To(Equal(rest), "a read after the delete")
				partDelSwitch(taken, clock, nudge)
				Expect(
					partDelRead(ctx, db),
				).To(Equal(rest), "a read after the next head")
				im.set(false, true)
				stop()
				Expect(db.Close(ctx)).To(Succeed())
				Expect(partDelRecover(ctx, disk, sizeCap)).
					To(Equal(rest), "a read after a reopen")

				Expect(im.err).ToNot(HaveOccurred())
				Expect(len(im.list)).To(BeNumerically(">", 10), "crash images")
				var failures []string
				for i, img := range im.list {
					for _, kind := range []string{"strict", "lossy"} {
						image := img.strict
						if kind == "lossy" {
							image = img.lossy
						}
						got, err := partDelRecover(ctx, image, sizeCap)
						switch {
						case err != nil:
							failures = append(failures,
								fmt.Sprintf("%s image %d: %v", kind, i, err))
						case slices.Equal(got, rest):
						case !img.acked && slices.Equal(got, all):
						default:
							failures = append(failures, fmt.Sprintf(
								"%s image %d, delete returned %v: %v",
								kind,
								i,
								img.acked,
								got,
							))
						}
					}
					im.list[i] = partDelImage{}
				}
				Expect(failures).To(BeEmpty())
			},
			Entry("segments of three commits", 200*telem.Byte),
			Entry("a segment for each commit", 1*telem.Byte),
		)
	})

var _ = Describe("Check: a drop of parted keys and a create of them again", func() {
	DescribeTable("Should never read a sample from before the drop again",
		func(ctx SpecContext, headFirst bool) {
			const sizeCap = 1 * telem.Byte
			disk := MustSucceed(fault.New(fault.Config{}))
			im := &partDelImages{disk: disk}
			mark := func() int {
				im.mu.Lock()
				defer im.mu.Unlock()
				return len(im.list)
			}
			clock := timetestutil.NewClock(time.Unix(1_000_000, 0))
			fs := im.over(disk)
			watch, taken := watchHeads()
			db := MustSucceed(partDelOpen(ctx, fs, clock, sizeCap, watch))
			stop := StartRun(db.Run)
			keys := []cesium.ChannelKey{partDelIndex, partDelData}
			index := testutil.Channel{
				Key:      partDelIndex,
				IsIndex:  true,
				DataType: telem.TimestampT,
			}
			data := testutil.Channel{
				Key:      partDelData,
				Index:    partDelIndex,
				DataType: telem.Float64T,
			}
			types := testutil.Types(index, data, testutil.Channel{
				Key:      partDelNudge,
				IsIndex:  true,
				DataType: telem.TimestampT,
			})
			nudge := partDelNudges(ctx, db, types)
			// commit writes ten samples from stamp first, each valued by sign times its
			// stamp in seconds.
			commit := func(w *cesium.Writer, first int, sign float64) {
				GinkgoHelper()
				stamps := make([]telem.TimeStamp, 10)
				values := make([]float64, 10)
				for j := range stamps {
					stamps[j] = telem.TimeStamp(first+j) * telem.SecondTS
					values[j] = sign * float64(first+j)
				}
				MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
					telem.NewSeries(stamps),
					telem.NewSeries(values),
				}), nil))
				MustSucceed2(w.Commit(ctx, nil))
			}
			w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
				Channels: keys,
				Clock:    partDelIndex,
				Start:    100 * telem.SecondTS,
				Types:    types,
			}))
			for i := range partDelCommits {
				commit(w, (i+1)*100, 1)
			}
			Expect(w.Close(ctx)).To(Succeed())
			partDelSwitch(taken, clock, nudge)
			partDelSwitch(taken, clock, nudge)
			_, parts := partedNewest(disk)
			Expect(parts).To(BeNumerically(">", 0), "parts after two switches")
			old := partDelValues(telem.TimeRange{})
			Expect(partDelRead(ctx, db)).To(Equal(old))

			im.set(true, false)
			Expect(db.Delete(keys)).To(Succeed())
			dropAt := mark()
			Expect(db.Keys()).ToNot(ContainElement(SatisfyAll(
				HaveField("Key", partDelData),
				HaveField("Deleted", false),
			)))
			if headFirst {
				partDelSwitch(taken, clock, nudge)
			}
			// A writer of a key waits for the files of its drop to go.
			Eventually(func() error {
				var err error
				w, err = db.OpenWriter(ctx, cesium.WriterConfig{
					Channels: keys,
					Clock:    partDelIndex,
					Start:    2000 * telem.SecondTS,
					Types:    types,
				})
				if err != nil && !errors.Is(err, cesium.ErrChannelNotFound) {
					return StopTrying("open refused").Wrap(err)
				}
				return err
			}).Should(Succeed())
			createAt := mark()
			commitAt := make([]int, partDropCommits)
			// A Commit is durable once a Sync returns, so each image after the Sync of
			// a commit must hold its samples.
			for i := range partDropCommits {
				commit(w, 2000+100*i, -1)
				Expect(w.Sync(ctx)).To(Succeed())
				commitAt[i] = mark()
			}
			Expect(w.Close(ctx)).To(Succeed())
			all := partDropValues(partDropCommits)
			Expect(partDelRead(ctx, db)).To(Equal(all), "a read after the create")
			partDelSwitch(taken, clock, nudge)
			Expect(partDelRead(ctx, db)).To(Equal(all), "a read after the next head")
			im.set(false, true)
			stop()
			Expect(db.Close(ctx)).To(Succeed())
			missing, got := MustSucceed2(partDropRecover(ctx, disk, sizeCap))
			Expect(missing).To(BeFalse())
			Expect(got).To(Equal(all), "a read after a reopen")

			Expect(im.err).ToNot(HaveOccurred())
			Expect(len(im.list)).To(BeNumerically(">", 10), "crash images")
			var failures []string
			for i, img := range im.list {
				acked := 0
				for _, at := range commitAt {
					if i >= at {
						acked++
					}
				}
				for _, kind := range []string{"strict", "lossy"} {
					image := img.strict
					if kind == "lossy" {
						image = img.lossy
					}
					missing, got, err := partDropRecover(ctx, image, sizeCap)
					fresh := slices.Equal(got, partDropValues(acked)) ||
						(acked < partDropCommits &&
							slices.Equal(got, partDropValues(acked+1)))
					switch {
					case err != nil:
						failures = append(failures,
							fmt.Sprintf("%s image %d: %v", kind, i, err))
					case missing && acked == 0:
					case !missing && i < dropAt && slices.Equal(got, old):
					case !missing && i >= dropAt && fresh:
					default:
						failures = append(failures, fmt.Sprintf(
							"%s image %d (drop at %d, create at %d, %d commits): "+
								"missing %v, %v",
							kind,
							i,
							dropAt,
							createAt,
							acked,
							missing,
							got,
						))
					}
				}
				im.list[i] = partDelImage{}
			}
			Expect(failures).To(BeEmpty())
		},
		Entry("a head between the drop and the create", true),
		Entry("the create before the next head", false),
	)
})

var _ = Describe("Check: the crash harness on the pointer log with a part at each "+
	"switch", func() {
	DescribeTable(
		"Should keep each acked commit that parts hold",
		func(ctx SpecContext, ack crash.Ack, profile crash.Profile) {
			var parts int64
			for _, key := range partedRunKeys {
				_, n := runParted(ctx, key, ack, profile, false)
				parts += n
			}
			Expect(parts).To(BeNumerically(">", 0), "parts that the workloads named")
		},
		Entry("Durable, Strict", partedTimeout, crash.Durable, crash.Strict),
		Entry("Durable, Partial", partedTimeout, crash.Durable, crash.Partial),
		Entry("Durable, SyncErrors", partedTimeout, crash.Durable, crash.SyncErrors),
		Entry("Durable, FullDisk", partedTimeout, crash.Durable, crash.FullDisk),
		Entry(
			"Durable, OneTimeReadFaults",
			partedTimeout,
			crash.Durable,
			crash.OneTimeReadFaults,
		),
		Entry(
			"Durable, OldCorruption",
			partedTimeout,
			crash.Durable,
			crash.OldCorruption,
		),
		Entry(
			"Durable, NewCorruption",
			partedTimeout,
			crash.Durable,
			crash.NewCorruption,
		),
		Entry(
			"Durable, RepeatedReadFaults",
			partedTimeout,
			crash.Durable,
			crash.RepeatedReadFaults,
		),
		Entry("Visible, Partial", partedTimeout, crash.Visible, crash.Partial),
	)

	DescribeTable("Should keep each acked commit that parts hold under Mixed",
		func(ctx SpecContext, ack crash.Ack, ordered bool) {
			var parts, unsynced, readFaults int64
			for _, key := range partedRunKeys {
				res, n := runParted(ctx, key, ack, crash.Mixed, ordered)
				parts += n
				unsynced += int64(res.Unsynced)
				readFaults += int64(res.ReadFaults)
			}
			Expect(parts).To(BeNumerically(">", 0), "parts that the workloads named")
			Expect(unsynced).To(BeNumerically(">", 0), "unsynced images")
			Expect(readFaults).To(BeNumerically(">", 0), "read faults")
		},
		Entry("Durable", partedTimeout, crash.Durable, false),
		Entry("Durable, ordered", partedTimeout, crash.Durable, true),
	)
})

var _ = Describe(
	"Check: writes, deletes, and a Drop while the switches of the log fail",
	func() {
		DescribeTable(
			"Should lose and double nothing at any crash, commit the next head "+
				"once the fault ends, and clear the fault there",
			func(
				ctx SpecContext,
				step partFailStep,
			) {
				r := openPartFailRun(ctx, step)
				stop := StartRun(r.db.Run)
				cleared := r.create(ctx)
				r.im.set(true, false)
				r.cut(ctx, 205, 305)
				r.arm()
				r.failSwitch(ctx)
				r.write(ctx, 700, 709)
				r.cut(ctx, 508, 703)
				r.drop(ctx)
				r.failSwitch(ctx)
				r.op(ctx, partFailOp{
					do: func() {
						Eventually(func() error {
							w, err := r.db.OpenWriter(ctx, cesium.WriterConfig{
								Channels: []cesium.ChannelKey{partFailGone},
								Clock:    partFailGone,
								Start:    80 * telem.SecondTS,
								Types:    partFailTypes,
							})
							if errors.Is(err, cesium.ErrChannelNotFound) {
								return err
							}
							if err != nil {
								return StopTrying("open refused").Wrap(err)
							}
							return w.Close(ctx)
						}).Should(Succeed())
						r.commit(ctx, 80, 82, partFailGone)
					},
					change: func(s *partFailState) {
						s.gone, s.missing = []int{80, 81, 82}, false
					},
				})
				r.write(ctx, 800, 809)
				Expect(r.events()).To(Equal([]string{cleared, "failed", "failed"}))

				r.armed.Stop()
				r.switchHead(ctx)
				events := []string{cleared, "failed", "failed", fmt.Sprintf(
					"%v cleared at head %d", cesium.ErrCheckpointFailed, r.newest(),
				)}
				Eventually(r.events).Should(Equal(events))
				r.cut(ctx, 100, 104)
				r.switchHead(ctx)
				r.im.set(false, true)
				want := r.states[len(r.states)-1].String()
				Expect(partFailRead(ctx, r.db)).To(Equal(want))
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				Expect(r.events()).To(Equal(events))
				Expect(partFailRecover(ctx, r.disk)).To(Equal(want), "after a reopen")
				Expect(r.im.err).ToNot(HaveOccurred())
				Expect(len(r.im.list)).To(BeNumerically(">", 30), "crash images")
				Expect(r.check(ctx)).To(BeEmpty())
			},
			Entry("at the open of a part", partFailStep{
				suffix: ".part", call: "open",
			}),
			Entry("at the directory sync of a part", partFailStep{
				suffix: ".part", call: "directory sync",
			}),
			Entry("at the body write of a head", partFailStep{
				suffix: ".head", call: "body write",
			}),
			Entry("at the body sync of a head", partFailStep{
				suffix: ".head", call: "body sync",
			}),
			Entry("at the directory sync of a head", partFailStep{
				suffix: ".head", call: "directory sync",
			}),
			Entry("at the header write of a head", partFailStep{
				suffix: ".head", call: "header write",
			}),
			Entry("at the header sync of a head", partFailStep{
				suffix: ".head", call: "header sync",
			}),
			Entry("at the header sync of a head that then stays", partFailStep{
				suffix: ".head", call: "header sync", stays: true,
			}),
		)
	},
)

var _ = Describe(
	"Check: deletes and a Drop while a switch cannot read the parts",
	func() {
		It(
			"Should commit each head, give back no deleted sample at any crash, "+
				"refuse a delete over those parts, and fold the deletes after a reopen",
			func(ctx SpecContext) {
				r := openPartFailRun(
					ctx,
					partFailStep{suffix: ".part", call: "read"},
					partKeptExecutor(),
				)
				stop := StartRun(r.db.Run)
				r.create(ctx)
				for s := 700; s <= 900; s += 100 {
					r.write(ctx, s, s+9)
				}
				r.blind = true
				r.im.set(true, false)
				r.unreadSwitch(ctx, func() { r.cut(ctx, 705, 803) })
				// The nudges put 10,000 in the time span of each part. Only later
				// samples fall outside the part that failed.
				r.write(ctx, 20_000, 20_009)
				r.refuse(ctx, 508, 703)
				r.refuse(ctx, 805, 20_003)
				r.cut(ctx, 20_003, 20_005)
				r.switchHead(ctx)
				r.drop(ctx)
				r.refuse(ctx, 20_000, 20_001)
				r.switchHead(ctx)
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				failed := len(r.events())
				Expect(r.events()[1:]).To(HaveEach(SatisfyAll(
					ContainSubstring(cesium.ErrPartReadFailed.Error()),
					ContainSubstring(errPartFail.Error()),
				)))

				r.armed.Stop()
				kept := MustSucceed(partKeptSizes(r.disk))
				Expect(kept).To(HaveKeyWithValue(partDelData, 20*8*telem.Byte))
				r.open(ctx)
				want := r.states[len(r.states)-1].String()
				stop = StartRun(r.db.Run)
				Expect(partFailReadKept(ctx, r.db, kept)).
					To(Equal(want), "after a reopen")
				r.cut(ctx, 508, 703)
				r.cut(ctx, 20_000, 20_001)
				r.switchHead(ctx)
				r.write(ctx, 21_000, 21_009)
				r.switchHead(ctx)
				r.im.set(false, true)
				want = r.states[len(r.states)-1].String()
				Expect(partFailRead(ctx, r.db)).To(Equal(want))
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				Expect(r.events()[failed:]).To(HaveExactElements(
					ContainSubstring("cleared at head"),
				), "no read fails after the reopen")
				Expect(partKeptSizes(r.disk)).To(BeEmpty())
				Expect(partFailRecover(ctx, r.disk)).To(Equal(want), "after the folds")
				Expect(r.im.err).ToNot(HaveOccurred())
				Expect(len(r.im.list)).To(BeNumerically(">", 30), "crash images")
				Expect(r.check(ctx)).To(BeEmpty())
			},
		)

		DescribeTable(
			"Should keep the rest of a segment that a delete cut while the head that "+
				"puts it in a part was open",
			func(ctx SpecContext, first, last int, refused bool) {
				r := openPartFailRun(
					ctx,
					partFailStep{suffix: ".part", call: "read"},
					partKeptExecutor(),
				)
				stop := StartRun(r.db.Run)
				r.create(ctx)
				r.write(ctx, 700, 709)
				r.blind = true
				r.unreadSwitch(ctx, func() { r.cut(ctx, 703, 706) })
				if refused {
					r.refuse(ctx, first, last)
					// The kill of the first cut stays over a second head.
					r.switchHead(ctx)
				}
				r.armed.Stop()
				if last > first {
					r.cut(ctx, first, last)
					r.switchHead(ctx)
				}
				want := r.states[len(r.states)-1].String()
				Expect(partFailRead(ctx, r.db)).To(Equal(want))
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				// A switch that reads the part folds the kill and takes the samples
				// off.
				kept := map[cesium.ChannelKey]telem.Size{}
				if last == first {
					kept[partDelIndex], kept[partDelData] = 80, 80
				}
				Expect(partKeptSizes(r.disk)).To(Equal(kept))
				Expect(partFailRecover(ctx, r.disk)).To(Equal(want), "after a reopen")
				// A reopen that runs reads the parts again and folds the kept kills.
				r.open(ctx)
				stop = StartRun(r.db.Run)
				r.switchHead(ctx)
				Expect(partFailRead(ctx, r.db)).To(Equal(want), "after the fold")
				stop()
				Expect(r.db.Close(ctx)).To(Succeed())
				Expect(partKeptSizes(r.disk)).To(BeEmpty())
				Expect(partFailRecover(ctx, r.disk)).To(Equal(want), "after the folds")
			},
			Entry("and no later cut", 0, 0, false),
			Entry("and a cut after it", 707, 709, false),
			Entry("and a cut after it, refused at first", 707, 709, true),
			Entry("and a cut of its start, refused at first", 700, 702, true),
			Entry("and a cut over the first one, refused at first", 702, 708, true),
			Entry("and a cut of all of it", 700, 710, false),
			Entry("and a cut of all of it, refused at first", 700, 710, true),
		)
	},
)
