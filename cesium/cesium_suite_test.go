// Copyright 2027 Synnax Labs, Inc.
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
	"encoding/binary"
	"fmt"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/cesium/internal/log"
	. "github.com/synnaxlabs/cesium/internal/testutil"
	"github.com/synnaxlabs/cesium/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// minLogFileSize is log.MinFileSizeAt of the default delete reserve, as a constant.
const minLogFileSize = 8 * log.DeleteReserve

// heldIdentity returns the option that holds the identity of the database whose files
// fs holds when Open applies the option, as the Core holds the identity that it stored,
// so that a reopen passes the identity check of the pointer log. A spec of that check
// states its own identity in a later option. It holds no identity for a root that no
// head names.
func heldIdentity(fs fs.FS) cesium.Option {
	return lateOption(func() cesium.Option {
		GinkgoHelper()
		id, _ := MustSucceed2(cesium.RootIdentity(fs))
		return cesium.WithIdentity(id)
	})
}

// lateOption returns the option that build returns, built when Open applies it, so that
// a list of options made before an Open reads the state of the Open.
func lateOption[O ~func(P), P any](build func() O) O {
	return func(p P) { build()(p) }
}

func openDBOnFS(ctx context.Context, fs fs.FS, opts ...cesium.Option) *cesium.DB {
	GinkgoHelper()
	return MustSucceed(cesium.Open(ctx,
		"",
		append([]cesium.Option{
			cesium.WithFS(fs),
			cesium.WithInstrumentation(PanicLogger()),
			cesium.WithLogFileSize(minLogFileSize),
			heldIdentity(fs),
		}, opts...)...,
	))
}

// runDB runs db until cancel or the end of the spec, and sends the error of Run on the
// returned channel.
func runDB(db *cesium.DB) (context.CancelFunc, chan error) {
	ctx, cancel := context.WithCancel(context.Background())
	DeferCleanup(cancel)
	ran := make(chan error, 1)
	go func() { ran <- db.Run(ctx) }()
	return cancel, ran
}

// readAuto reads the series of key from i in auto spans, backward from its end or
// forward from its start, and returns them in time order.
func readAuto(
	ctx context.Context,
	i *cesium.Iterator,
	key cesium.ChannelKey,
	backward bool,
) []telem.Series {
	GinkgoHelper()
	var got []telem.Series
	if backward {
		Expect(i.SeekLast(ctx)).To(BeTrue())
		for i.Prev(ctx, cesium.AutoSpan) {
			got = slices.Concat(i.Value().Get(key).Series, got)
		}
	} else {
		Expect(i.SeekFirst(ctx)).To(BeTrue())
		for i.Next(ctx, cesium.AutoSpan) {
			got = append(got, i.Value().Get(key).Series...)
		}
	}
	Expect(i.Error()).To(Succeed())
	return got
}

func mustOpenDBOnFS(ctx context.Context, fs fs.FS, opts ...cesium.Option) *cesium.DB {
	GinkgoHelper()
	db := DeferCloseContext(openDBOnFS(ctx, fs, opts...))
	StartRun(db.Run)
	return db
}

// errorLog holds the errors that a DB sends to its error handler.
type errorLog struct {
	mu   sync.Mutex
	errs []error
}

// handler returns the option that sends the errors of a DB to l.
func (l *errorLog) handler() cesium.Option {
	return cesium.WithErrorHandler(func(err error) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.errs = append(l.errs, err)
	})
}

// sent returns the errors that the DB sent to l.
func (l *errorLog) sent() []error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.errs)
}

// openReported opens a database on fs and returns it with the errors that the open
// sent.
func openReported(
	ctx context.Context,
	fs fs.FS,
	opts ...cesium.Option,
) (*cesium.DB, []error) {
	GinkgoHelper()
	var errs errorLog
	db := openDBOnFS(ctx, fs, append(opts, errs.handler())...)
	return db, errs.sent()
}

// awaitSwitchArmed waits until a DB that clock times arms the timer of its log switch,
// a day after now. Run arms it in a goroutine of its own, so a spec that counts the
// timers of clock, or moves clock past a day, waits for it first. Nothing may move
// clock between the start of Run and the call.
func awaitSwitchArmed(clock *timetestutil.Clock) {
	GinkgoHelper()
	Eventually(clock.Deadlines).
		Should(ContainElement(BeTemporally("==", clock.Now().Add(24*time.Hour))))
}

// headTaken is the debug log of the engine as the state takes the parts of a head. The
// publish count has moved by then, so the next call of a parked read loads again.
const headTaken = "the state takes the parts of a head"

// switchHead moves fake past the switch interval of the DB that logs to logs, and waits
// until the state takes the parts of the next head. The file of the head reads whole
// before the state takes its parts, so a wait on the file ends too early.
func switchHead(fake *timetestutil.Clock, logs *observer.ObservedLogs) {
	GinkgoHelper()
	h := &heads{logs: logs}
	before := h.count()
	fake.Advance(25 * time.Hour)
	Eventually(h.count).Should(BeNumerically(">", before))
}

// heads sees each head whose parts the state of a DB takes, from the debug log of its
// engine.
type heads struct{ logs *observer.ObservedLogs }

// count returns the number of heads whose parts the state took.
func (h *heads) count() int { return h.logs.FilterMessage(headTaken).Len() }

// has reports whether the state took the parts of the head of generation.
func (h *heads) has(generation uint64) bool {
	return h.logs.FilterMessage(headTaken).
		FilterField(zap.Uint64("generation", generation)).Len() > 0
}

// await waits until the state takes the parts of the head of generation.
func (h *heads) await(generation uint64) {
	GinkgoHelper()
	Eventually(func() bool { return h.has(generation) }).
		Should(BeTrue(), "the state takes the parts of head %d", generation)
}

// watchHeads returns the option that makes a DB log to the returned heads.
func watchHeads() (cesium.Option, *heads) {
	ins, logs := ObservedInstrumentation(zapcore.DebugLevel)
	return cesium.WithInstrumentation(ins), &heads{logs: logs}
}

// switchTwice moves clock a day on before each of two switches of the pointer log of
// the DB that logs to h, and waits until the state takes the parts of each head. The
// first switch seals a segment that no writer holds past its bound, and the second
// moves its record to a part when the sealed records pass the part size.
func switchTwice(clock *timetestutil.Clock, h *heads) {
	GinkgoHelper()
	for range 2 {
		awaitSwitchArmed(clock)
		switchHead(clock, h.logs)
	}
}

// withIndex returns an index channel with key index and a data channel with key data
// and type dt on it, for the Types of a writer of either.
func withIndex(index, data cesium.ChannelKey, dt telem.DataType) []testutil.Channel {
	return []testutil.Channel{
		{Key: index, IsIndex: true, DataType: telem.TimestampT},
		{Key: data, Index: index, DataType: dt},
	}
}

// store writes a sample each second from first to last to keys, as storeAt does.
func store(
	ctx context.Context,
	db *cesium.DB,
	index cesium.ChannelKey,
	first, last int64,
	keys ...cesium.ChannelKey,
) {
	GinkgoHelper()
	seconds := make([]int64, 0, last-first+1)
	for sec := first; sec <= last; sec++ {
		seconds = append(seconds, sec)
	}
	storeAt(ctx, db, index, seconds, keys...)
}

// storeAt writes a sample at each of seconds to keys, on the clock of index, in one
// write. The value of a sample is its second.
func storeAt(
	ctx context.Context,
	db *cesium.DB,
	index cesium.ChannelKey,
	seconds []int64,
	keys ...cesium.ChannelKey,
) {
	GinkgoHelper()
	stamps := make([]telem.TimeStamp, len(seconds))
	for i, sec := range seconds {
		stamps[i] = telem.TimeStamp(sec) * telem.SecondTS
	}
	fr := telem.UnaryFrame(index, telem.NewSeries(stamps))
	chs := make([]testutil.Channel, 1, 1+len(keys))
	chs[0] = testutil.Channel{Key: index, IsIndex: true, DataType: telem.TimestampT}
	for _, key := range keys {
		chs = append(chs, testutil.Channel{
			Key: key, Index: index, DataType: telem.Int64T,
		})
		fr = fr.Append(key, telem.NewSeries(seconds))
	}
	Expect(write(ctx, db, stamps[0], fr, chs...)).To(Succeed())
}

// valuesIn returns the samples of key in fr.
func valuesIn[T telem.Sample](fr cesium.Frame, key cesium.ChannelKey) []T {
	series := fr.Get(key)
	out := make([]T, 0, series.Len())
	for _, s := range series.Series {
		out = append(out, s.Unmarshal[T]()...)
	}
	return out
}

// int64s returns the int64 samples or the stamps of key in fr.
func int64s(fr cesium.Frame, key cesium.ChannelKey) []int64 {
	return valuesIn[int64](fr, key)
}

// wholeSeconds returns the stamps of the index key in fr in seconds, and fails when one
// is not on a whole second.
func wholeSeconds(fr cesium.Frame, key cesium.ChannelKey) []int64 {
	GinkgoHelper()
	stamps := int64s(fr, key)
	for i, stamp := range stamps {
		Expect(stamp%int64(telem.SecondTS)).To(BeZero(), "stamp %d", stamp)
		stamps[i] = stamp / int64(telem.SecondTS)
	}
	return stamps
}

// skipping returns a filter that skips keys, or nil when keys is empty.
func skipping(keys ...cesium.ChannelKey) func(cesium.ChannelKey) bool {
	if len(keys) == 0 {
		return nil
	}
	return set.New(keys...).Contains
}

// sampleSize returns the size of the samples that db stores.
func sampleSize(db *cesium.DB) (size telem.Size) {
	GinkgoHelper()
	for _, key := range MustSucceed(db.Keys()) {
		size += key.Size
	}
	return size
}

// segmentFiles returns the size of each segment file of key in fs, by name.
func segmentFiles(fs fs.FS, key cesium.ChannelKey) map[string]int64 {
	GinkgoHelper()
	sizes := make(map[string]int64)
	for _, info := range MustSucceed(fs.List(channelKeyToPath(key))) {
		if strings.HasSuffix(info.Name(), ".seg") {
			sizes[info.Name()] = info.Size()
		}
	}
	return sizes
}

// readValues returns every sample of key in db.
func readValues[T telem.Sample](
	ctx context.Context,
	db *cesium.DB,
	key cesium.ChannelKey,
) []T {
	GinkgoHelper()
	return valuesIn[T](MustSucceed(db.Read(ctx, telem.TimeRangeMax, key)), key)
}

// segments returns the paths of the segment files of key in fs.
func segments(fs fs.FS, key cesium.ChannelKey) []string {
	GinkgoHelper()
	dir := channelKeyToPath(key)
	var names []string
	for _, info := range MustSucceed(fs.List(dir)) {
		if strings.HasSuffix(info.Name(), ".seg") {
			names = append(names, path.Join(dir, info.Name()))
		}
	}
	return names
}

// segmentNames returns the names of the segment files of key in fs. A missing
// directory has none.
func segmentNames(fs fs.FS, key cesium.ChannelKey) ([]string, error) {
	infos, err := listDir(fs, channelKeyToPath(key))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, info := range infos {
		if strings.HasSuffix(info.Name(), ".seg") {
			names = append(names, info.Name())
		}
	}
	return names, nil
}

// segmentSync matches a sync of a segment file.
func segmentSync(c *fstestutil.Call) bool {
	return c.Op == fstestutil.OpSync && strings.HasSuffix(c.Path, ".seg")
}

// logWrite matches a write to a log file.
func logWrite(c *fstestutil.Call) bool {
	return c.Op == fstestutil.OpWriteAt && strings.HasSuffix(c.Path, ".log")
}

// logSync matches a sync of a log file.
func logSync(c *fstestutil.Call) bool {
	return c.Op == fstestutil.OpSync && strings.HasSuffix(c.Path, ".log")
}

// logWriteOf returns a Match for a write to a log file that holds marker.
func logWriteOf(marker []byte) fstestutil.Match {
	return func(c *fstestutil.Call) bool {
		return logWrite(c) && bytes.Contains(c.Data, marker)
	}
}

// tombstoneWrite returns a Match for the log write of a Tombstone of tr.
func tombstoneWrite(tr telem.TimeRange) fstestutil.Match {
	start := binary.LittleEndian.AppendUint64(nil, uint64(tr.Start))
	return logWriteOf(binary.LittleEndian.AppendUint64(start, uint64(tr.End)))
}

// segmentRead matches a read of a segment file.
func segmentRead(c *fstestutil.Call) bool {
	return c.Op == fstestutil.OpReadAt && strings.HasSuffix(c.Path, ".seg")
}

// segmentRemove matches a remove of a segment file.
func segmentRemove(c *fstestutil.Call) bool {
	return c.Op == fstestutil.OpRemove && strings.HasSuffix(c.Path, ".seg")
}

// removeOf returns a Match for a remove of name.
func removeOf(name string) fstestutil.Match {
	return func(c *fstestutil.Call) bool {
		return c.Op == fstestutil.OpRemove && c.Path == name
	}
}

// removesIn returns a Match for a remove of the directory of key or of a file below it.
func removesIn(key cesium.ChannelKey) fstestutil.Match {
	dir := channelKeyToPath(key)
	return func(c *fstestutil.Call) bool {
		return c.Op == fstestutil.OpRemove &&
			(c.Path == dir || strings.HasPrefix(c.Path, dir+"/"))
	}
}

// syncOf returns a Match for a sync of the file at name.
func syncOf(name string) fstestutil.Match {
	return func(c *fstestutil.Call) bool {
		return c.Op == fstestutil.OpSync && c.Path == name
	}
}

// rootSync matches a sync of the root of a database.
func rootSync(c *fstestutil.Call) bool {
	return c.Op == fstestutil.OpSyncDir && c.Path == "."
}

// failEach makes each call of disk that match accepts fail with err, until the Stop of
// the Rule that it returns.
func failEach(
	disk *fstestutil.Interceptor,
	match fstestutil.Match,
	err error,
) *fstestutil.Rule {
	GinkgoHelper()
	return disk.Add(match, func(*fstestutil.Call, func() error) error { return err })
}

// failWhile returns mem with a rule that fails each call that match accepts with err
// while failing holds.
func failWhile(
	mem fs.FS,
	match fstestutil.Match,
	failing *atomic.Bool,
	err error,
) *fstestutil.Interceptor {
	GinkgoHelper()
	disk := fstestutil.Intercept(mem)
	disk.Add(match, func(_ *fstestutil.Call, next func() error) error {
		if failing.Load() {
			return err
		}
		return next()
	})
	return disk
}

// failNext makes the next call of disk that match accepts fail with err.
func failNext(disk *fstestutil.Interceptor, match fstestutil.Match, err error) {
	GinkgoHelper()
	var failed atomic.Bool
	disk.Add(match, func(_ *fstestutil.Call, next func() error) error {
		if failed.CompareAndSwap(false, true) {
			return err
		}
		return next()
	})
}

// errSyncRefused is the error of a sync that refuseSync refuses.
var errSyncRefused = errors.New("sync refused")

// refuseSync makes disk refuse the first sync of the directory dir after each removal
// of target.
func refuseSync(disk *fstestutil.Interceptor, dir, target string) {
	GinkgoHelper()
	var removed atomic.Bool
	disk.Add(removeOf(target), func(_ *fstestutil.Call, next func() error) error {
		err := next()
		if err == nil {
			removed.Store(true)
		}
		return err
	})
	disk.Add(func(c *fstestutil.Call) bool {
		return c.Op == fstestutil.OpSyncDir && c.Path == dir && removed.Load()
	}, func(_ *fstestutil.Call, next func() error) error {
		if removed.Swap(false) {
			return errSyncRefused
		}
		return next()
	})
}

func channelKeyToPath(key cesium.ChannelKey) string { return strconv.Itoa(int(key)) }

// listDir returns the files in dir of fs. A missing dir has none: a DB removes the
// directory of a key in the background.
func listDir(fs fs.FS, dir string) ([]fs.FileInfo, error) {
	infos, err := fs.List(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return infos, err
}

// beMarked matches an error that ref marks.
func beMarked(ref error) types.GomegaMatcher {
	return Satisfy(func(err error) bool { return errors.Is(err, ref) })
}

// matchHeld matches the refusal of an open or a delete on the channel with key, for the
// part tr of its time range that another writer holds.
func matchHeld(key cesium.ChannelKey, tr telem.TimeRange) types.GomegaMatcher {
	return SatisfyAll(
		MatchError(func(err error) bool {
			_, ok := errors.AsType[cesium.HeldError](err)
			return ok
		}, "a held refusal"),
		MatchError(ContainSubstring(fmt.Sprintf(
			"channel <%d>: time range %v: held by another writer",
			key,
			tr,
		))),
	)
}

func TestCesium(t *testing.T) {
	RegisterFailHandler(Fail)
	SetDefaultEventuallyTimeout(EventuallyTimeout)
	RunSpecs(t, "Cesium Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// dirNames returns the names in dir, or nil when dir does not exist.
func dirNames(fsys fs.FS, dir string) ([]string, error) {
	infos, err := fsys.List(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	names := make([]string, 0, len(infos))
	for _, info := range infos {
		names = append(names, info.Name())
	}
	return names, err
}
