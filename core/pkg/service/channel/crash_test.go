// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package channel_test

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
	"time"

	"github.com/cockroachdb/pebble/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	"github.com/synnaxlabs/x/io/fs/testutil/crash"
	"github.com/synnaxlabs/x/io/fs/testutil/fault"
	"github.com/synnaxlabs/x/io/fs/testutil/pebblefs"
	"github.com/synnaxlabs/x/kv"
	"github.com/synnaxlabs/x/kv/pebblekv"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// crashEngine runs the channel services of the Core on one disk: Gorp on Pebble in kv,
// and Cesium in cesium. Record k is the channel d<k>, with the payload as its samples.
// Each commit also writes the payload to the channel s<k>, writes the disk back, and
// deletes s<k>, so a crash can land in each step of the delete. Each ack is Durable:
// the commit writes the disk back before it deletes s<k>.
type crashEngine struct {
	fs      xfs.FS
	ts      xfs.FS
	pebble  *pebble.DB
	db      *gorp.DB
	store   kv.DB
	cesium  *cesium.DB
	svc     *channel.Service
	holders *gorp.Table[string, *restrictingHolder]
	closers []func() error
	clock   channel.Channel
	// broken is the first invariant that Recovered found broken, for Audit.
	broken error
	// removing counts the removals of Cesium that are not yet durable.
	removing *atomic.Int32
}

// durableDirs syncs the directory of each create, remove, and rename of Cesium, as a
// Cesium that makes its directory changes durable would. It syncs no file.
type durableDirs struct {
	xfs.FS
	// mu makes a remove and its sync one step to List, so a removal that List shows is
	// durable. Cesium removes in the background.
	mu *sync.Mutex
}

// parent returns the directory of name, "" for the root of the FS.
func parent(name string) string {
	if dir := path.Dir(name); dir != "." {
		return dir
	}
	return ""
}

func (d durableDirs) Open(name string, flag int) (xfs.File, error) {
	f, err := d.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	if flag&os.O_CREATE == 0 {
		return f, nil
	}
	if err = d.SyncDir(parent(name)); err != nil {
		return nil, errors.Combine(err, f.Close())
	}
	return f, nil
}

func (d durableDirs) Sub(name string) (xfs.FS, error) {
	sub, err := d.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	if err := d.SyncDir(parent(name)); err != nil {
		return nil, err
	}
	return durableDirs{FS: sub, mu: d.mu}, nil
}

func (d durableDirs) Remove(name string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := d.FS.Remove(name); err != nil {
		return err
	}
	return d.SyncDir(parent(name))
}

func (d durableDirs) List(name string) ([]xfs.FileInfo, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.FS.List(name)
}

// removalCount counts a Cesium removal from the remove of its channel directory until
// the next sync of the root makes it durable.
type removalCount struct {
	xfs.FS
	removing *atomic.Int32
}

// Sub keeps the count on the root, which Cesium opens with Sub(""). A remove in a
// channel directory removes no channel, so a channel FS goes without the count.
func (r removalCount) Sub(name string) (xfs.FS, error) {
	sub, err := r.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	if name != "" {
		return sub, nil
	}
	r.FS = sub
	return r, nil
}

func (r removalCount) Remove(name string) error {
	if !strings.Contains(name, "/") {
		r.removing.Add(1)
	}
	return r.FS.Remove(name)
}

func (r removalCount) SyncDir(name string) error {
	err := r.FS.SyncDir(name)
	if err != nil || name != "" {
		return err
	}
	for n := r.removing.Load(); n > 0; n = r.removing.Load() {
		if r.removing.CompareAndSwap(n, n-1) {
			break
		}
	}
	return nil
}

func (d durableDirs) Rename(from, to string) error {
	if err := d.FS.Rename(from, to); err != nil {
		return err
	}
	return errors.Join(d.SyncDir(parent(from)), d.SyncDir(parent(to)))
}

func openCrashEngine(ctx context.Context, fs xfs.FS) (_ *crashEngine, err error) {
	return openEngine(ctx, fs, false)
}

// openEngine opens the engine on fs. With dirsDurable, Cesium makes each of its
// directory changes durable.
func openEngine(
	ctx context.Context,
	fs xfs.FS,
	dirsDurable bool,
) (*crashEngine, error) {
	return openEngineHeld(ctx, fs, dirsDurable, 0)
}

// openEngineHeld opens the engine as openEngine does. A held identity that is not 0
// goes into the store first, as an undo restores the store with the identity in it.
func openEngineHeld(
	ctx context.Context,
	fs xfs.FS,
	dirsDurable bool,
	held uint64,
) (_ *crashEngine, err error) {
	e := &crashEngine{fs: fs, removing: &atomic.Int32{}}
	defer func() {
		if err != nil {
			err = errors.Combine(err, e.Close(ctx))
		}
	}()
	kv, err := fs.Sub("kv")
	if err != nil {
		return nil, err
	}
	if e.ts, err = fs.Sub("cesium"); err != nil {
		return nil, err
	}
	// The folders of the stores are durable before the workload, as the data folder of
	// a Core is, so no crash image depends on when a sync first reaches them.
	if err := fs.SyncDir(""); err != nil {
		return nil, err
	}
	if dirsDurable {
		e.ts = durableDirs{FS: e.ts, mu: &sync.Mutex{}}
	}
	e.ts = removalCount{FS: e.ts, removing: e.removing}
	if err := e.openKV(ctx, kv); err != nil {
		return nil, err
	}
	if err = e.openCesium(ctx, held); err != nil {
		return nil, err
	}
	if err := e.openServices(ctx, e.store); err != nil {
		return nil, err
	}
	e.clock = channel.Channel{Name: "clock", DataType: telem.TimestampT}
	err = e.svc.NewRetrieve().
		Where(channel.MatchNames(e.clock.Name)).
		Entry(&e.clock).
		Exec(ctx, e.db)
	if errors.Is(err, query.ErrNotFound) {
		err = e.create(ctx, &e.clock)
	}
	if err != nil {
		return nil, err
	}
	return e, nil
}

// crashLogDeleteReserve is the smallest log delete reserve that Cesium accepts.
const crashLogDeleteReserve telem.Size = 64 << 10

// openCrashCesium opens Cesium on the image fs with the smallest log that Cesium
// accepts, which keeps the check of each crash image short. Every open of an image
// uses it: Cesium does not open a log under 8 times its delete reserve.
func openCrashCesium(
	ctx context.Context,
	fs xfs.FS,
	opts ...cesium.Option,
) (*cesium.DB, error) {
	return cesium.Open(ctx, "", append([]cesium.Option{
		cesium.WithFS(fs),
		cesium.WithLogDeleteReserve(crashLogDeleteReserve),
		cesium.WithLogFileSize(8 * crashLogDeleteReserve),
	}, opts...)...)
}

// openCesium opens Cesium on the identity of the store, or puts held into the store
// first when held is not 0.
func (e *crashEngine) openCesium(ctx context.Context, held uint64) (err error) {
	if held == 0 {
		held, err = e.identity()
	} else {
		err = e.store.Set(ctx, identityKey, binary.LittleEndian.AppendUint64(nil, held))
	}
	if err != nil {
		return err
	}
	if e.cesium, err = openCrashCesium(
		ctx,
		e.ts,
		cesium.WithIdentity(held),
		cesium.WithIdentityStore(func(id uint64) error {
			return e.store.Set(
				ctx,
				identityKey,
				binary.LittleEndian.AppendUint64(nil, id),
			)
		}),
	); err != nil {
		return err
	}
	e.closers = append(
		e.closers,
		func() error { return e.cesium.Close(ctx) },
		goRun(ctx, e.cesium.Run),
	)
	return nil
}

// goRun calls run in a goroutine with a child of ctx, and returns a stop that ends the
// child and returns the error of run. It skips the settle wait of GoRun, which costs
// milliseconds: a crash run opens an engine for each of thousands of crash images.
func goRun(ctx context.Context, run func(context.Context) error) func() error {
	ctx, cancel := context.WithCancel(ctx)
	errs := make(chan error, 1)
	go func() { errs <- run(ctx) }()
	return sync.OnceValue(func() error {
		cancel()
		return <-errs
	})
}

// openKV opens Pebble on fs, and Gorp on it.
func (e *crashEngine) openKV(ctx context.Context, fs xfs.FS) (err error) {
	logger := pebblekv.NewNoopLogger()
	opts := &pebble.Options{
		FS:                 pebblefs.New(fs),
		FormatMajorVersion: pebble.FormatNewest,
		Logger:             logger,
	}
	// An open that fails leaves the scheduler of Pebble registered, and its granter
	// running. The workload runs no compaction, so a scheduler with no granter is
	// enough.
	scheduler := pebble.NewConcurrencyLimitSchedulerWithNoPeriodicGrantingForTest()
	opts.Experimental.CompactionScheduler = scheduler
	if e.pebble, err = pebble.Open("", opts); err != nil {
		return err
	}
	// Closing Gorp closes the store and Pebble under it.
	e.store = pebblekv.Wrap(e.pebble, pebblekv.Config{Logger: logger})
	e.db = gorp.Wrap(e.store)
	e.closers = append(e.closers, e.db.Close, goRun(ctx, e.db.Run))
	return nil
}

// identityKey holds the Cesium database identity in the store, as the storage layer
// of the Core holds it.
var identityKey = []byte("cesium.identity")

// identity returns the Cesium database identity that the store holds, or 0 when it
// holds none.
func (e *crashEngine) identity() (uint64, error) {
	b, closer, err := e.store.Get(identityKey)
	if errors.Is(err, query.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var id uint64
	if len(b) == 8 {
		id = binary.LittleEndian.Uint64(b)
	} else {
		err = errors.Newf("the Cesium identity has %d bytes, not 8", len(b))
	}
	return id, errors.Combine(err, closer.Close())
}

// openServices opens the channel services of the Core on store and on the Gorp and
// Cesium of e.
func (e *crashEngine) openServices(ctx context.Context, store kv.DB) (err error) {
	dist, err := distchannel.NewService(ctx, distchannel.ServiceConfig{
		HostKey: 1,
		KV:      store,
	})
	if err != nil {
		return err
	}
	groups, err := group.OpenService(ctx, group.ServiceConfig{
		DB:        e.db,
		NameRules: channeltestutil.NameRules(),
	})
	if err != nil {
		return err
	}
	e.closers = append(e.closers, groups.Close)
	labels, err := label.OpenService(ctx, label.ServiceConfig{DB: e.db})
	if err != nil {
		return err
	}
	e.closers = append(e.closers, labels.Close)
	statuses, err := status.OpenService(ctx, status.ServiceConfig{DB: e.db})
	if err != nil {
		return err
	}
	e.closers = append(e.closers, statuses.Close)
	frames, err := framer.OpenService(framer.ServiceConfig{TS: e.cesium})
	if err != nil {
		return err
	}
	e.closers = append(e.closers, frames.Close)
	if e.svc, err = channel.OpenService(ctx, channel.ServiceConfig{
		Channel: dist,
		TS:      e.cesium,
		DB:      e.db,
		HostKey: 1,
		Status:  statuses,
		Group:   groups,
		Framer:  frames,
	}); err != nil {
		return err
	}
	e.closers = append(e.closers, e.svc.Close, goRun(ctx, e.svc.Run))
	if e.holders, err = openRestricting(ctx, e.db); err != nil {
		return err
	}
	e.closers = append(e.closers, e.holders.Close)
	return nil
}

func (e *crashEngine) create(ctx context.Context, ch *channel.Channel) error {
	return e.db.WithTx(ctx, func(tx gorp.Tx) error {
		return e.svc.NewWriter(tx).Create(ctx, ch)
	})
}

// samples returns a channel named name for the samples of the clock.
func (e *crashEngine) samples(name string) channel.Channel {
	return channel.Channel{Name: name, DataType: telem.Uint8T}
}

// stamps returns the timestamps of the record id with n payload bytes: one for each
// byte, from the second of id.
func stamps(id uint64, n int) telem.Series {
	start := telem.TimeStamp(id) * telem.SecondTS
	out := make([]telem.TimeStamp, n)
	for i := range out {
		out[i] = start + telem.TimeStamp(i)
	}
	return telem.NewSeries(out)
}

func (e *crashEngine) Commit(
	ctx context.Context,
	r crash.Record,
	_ crash.Ack,
) (crash.Ack, error) {
	data := e.samples("d" + strconv.FormatUint(r.ID, 10))
	scratch := e.samples("s" + strconv.FormatUint(r.ID, 10))
	if err := e.create(ctx, &data); err != nil {
		return 0, err
	}
	if err := e.create(ctx, &scratch); err != nil {
		return 0, err
	}
	if err := writePair(ctx, e, r.ID, data, scratch, r.Payload); err != nil {
		return 0, err
	}
	if err := crash.Writeback(e.fs); err != nil {
		return 0, err
	}
	// The samples of the scratch channel are durable from here on.
	if err := e.store.Set(ctx, written(scratch), nil); err != nil {
		return 0, err
	}
	if err := e.db.WithTx(ctx, func(tx gorp.Tx) error {
		return e.svc.NewWriter(tx).Delete(ctx, scratch.Key(), false)
	}); err != nil {
		return 0, err
	}
	return crash.Durable, e.removed(cesium.ChannelKey(scratch.Key()))
}

// removalTimeout bounds the wait of removed. Under the race detector on a loaded CI
// runner, a removal can take more than a second.
const removalTimeout = 30 * time.Second

// removed waits until Cesium removed the directory of each of keys and synced the root,
// so the removals add their events before the next commit. A delete through
// the channel service reaches Cesium on its drops routine after the commit, and the
// directory stays until then.
func (e *crashEngine) removed(keys ...cesium.ChannelKey) error {
	for deadline := time.Now().Add(removalTimeout); time.Now().Before(deadline); {
		infos, err := e.ts.List("")
		if err != nil {
			return err
		}
		if e.removing.Load() == 0 && !slices.ContainsFunc(
			infos,
			func(info xfs.FileInfo) bool {
				return slices.ContainsFunc(keys, func(key cesium.ChannelKey) bool {
					return info.Name() == strconv.FormatUint(uint64(key), 10)
				})
			},
		) {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return errors.New("cesium: a deleted channel was not removed")
}

// read returns the samples of the channel in Cesium, or nil when Cesium has no such
// channel.
func (e *crashEngine) read(ctx context.Context, ch channel.Channel) ([]byte, error) {
	frame, err := e.cesium.Read(ctx, telem.TimeRangeMax, cesium.ChannelKey(ch.Key()))
	if errors.Is(err, cesium.ErrChannelNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []byte
	for _, s := range frame.SeriesSlice() {
		out = append(out, s.Data...)
	}
	return out, nil
}

// Recovered returns a record for each channel d<k> with samples. It also checks the
// invariants of the delete order, for Audit: each channel directory in Cesium has a
// Gorp record, and a channel s<k> that still has its record holds the samples of d<k>.
func (e *crashEngine) Recovered(ctx context.Context) ([]crash.Record, error) {
	var channels []channel.Channel
	if err := e.svc.NewRetrieve().Entries(&channels).Exec(ctx, e.db); err != nil {
		return nil, err
	}
	stored := set.Set[cesium.ChannelKey]{}
	byName := map[string]channel.Channel{}
	for _, ch := range channels {
		stored.Add(cesium.ChannelKey(ch.Key()))
		byName[ch.Name] = ch
	}
	// Cesium removes the directory of a deleted channel in the background, so a key
	// whose delete is live holds no data with no record.
	keys, err := e.cesium.Keys()
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		if k.Deleted {
			stored.Add(k.Key)
		}
	}
	infos, err := e.ts.List("")
	if err != nil {
		return nil, err
	}
	for _, info := range infos {
		key, err := strconv.ParseUint(info.Name(), 10, 32)
		if err == nil && !stored.Contains(cesium.ChannelKey(key)) && e.broken == nil {
			e.broken = errors.Newf("cesium channel %d has no record", key)
		}
	}
	var records []crash.Record
	for _, ch := range channels {
		name, ok := strings.CutPrefix(ch.Name, "d")
		if !ok {
			continue
		}
		id, err := strconv.ParseUint(name, 10, 64)
		if err != nil {
			return nil, err
		}
		data, err := e.read(ctx, ch)
		if err != nil {
			return nil, err
		}
		if scratch, ok := byName["s"+name]; ok {
			if err := e.checkScratch(ctx, scratch, data); err != nil {
				return nil, err
			}
		}
		if len(data) > 0 {
			records = append(records, crash.Record{ID: id, Payload: data})
		}
	}
	slices.SortFunc(
		records,
		func(a, b crash.Record) int { return int(a.ID) - int(b.ID) },
	)
	return records, nil
}

// checkScratch notes, for Audit, a scratch channel that still has its record and lost
// the samples of its data channel, when they were durable before its delete began.
func (e *crashEngine) checkScratch(
	ctx context.Context,
	scratch channel.Channel,
	data []byte,
) error {
	durable, err := e.durable(scratch)
	if err != nil || !durable {
		return err
	}
	kept, err := e.read(ctx, scratch)
	if err != nil {
		return err
	}
	if !bytes.Equal(kept, data) && e.broken == nil {
		e.broken = errors.Newf("%s kept its record and lost its samples", scratch.Name)
	}
	return nil
}

func names(fs xfs.FS, dir string) []string {
	GinkgoHelper()
	infos := MustSucceed(fs.List(dir))
	out := make([]string, len(infos))
	for i, info := range infos {
		out[i] = info.Name()
	}
	return out
}

// written returns the key that marks the samples of ch as durable.
func written(ch channel.Channel) []byte { return []byte("crash/written/" + ch.Name) }

// durable reports if the samples of ch were durable before its delete began.
func (e *crashEngine) durable(ch channel.Channel) (bool, error) {
	_, closer, err := e.store.Get(written(ch))
	if errors.Is(err, query.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, closer.Close()
}

func (e *crashEngine) Audit(context.Context) error { return e.broken }

func (e *crashEngine) Close(context.Context) error {
	var err error
	for _, c := range slices.Backward(e.closers) {
		err = errors.Combine(err, c())
	}
	return err
}

// runOnCore runs the harness under Strict on the adapter, and checks each crash image.
func runOnCore(
	ctx context.Context,
	dirsDurable bool,
	wrap func(*crashEngine) crash.Engine,
) (crash.Result, error) {
	return crash.Run(ctx, crash.Config{
		Open: func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
			e, err := openEngine(ctx, fs, dirsDurable)
			if err != nil {
				return nil, err
			}
			return wrap(e), nil
		},
		Commits:    4,
		Stride:     1,
		Profile:    crash.Strict,
		Exhaustive: true,
	})
}

// nthKey returns the nth key, from 1, that a new Core of node 1 gives to a channel. It
// gives keys from the first one above the keys that v0.62 leased to the node.
func nthKey(nth int) cesium.ChannelKey {
	return cesium.ChannelKey(distchannel.NewKey(2, 0)) + cesium.ChannelKey(nth-1)
}

// orphans returns the violation of each Cesium channel that has the nth key and no
// record.
func orphans(nths ...int) []string {
	out := make([]string, len(nths))
	for i, nth := range nths {
		out[i] = fmt.Sprintf(
			"R5: the audit failed: cesium channel %d has no record",
			nthKey(nth),
		)
	}
	return out
}

// Under Strict, where no draw decides what a crash keeps, the harness finds no
// violation in the channel services. A create makes no Cesium call, and a channel gets
// Cesium data only from a write after its record commits, so no crash keeps Cesium data
// with no record. A delete saves a pending drop with its record delete, and each start
// drops the storage of each pending drop, so no crash keeps the Cesium data of a
// deleted record. Cesium syncs each of its directory changes, so the plain mode finds
// what the durable mode finds.
var _ = DescribeTable("Crash harness on the channel services",
	func(ctx SpecContext, dirsDurable bool, wrap func(*crashEngine) crash.Engine) {
		Expect(MustSucceed(runOnCore(ctx, dirsDurable, wrap)).Violations).
			To(BeEmpty())
	},
	Entry("plain", false, asEngine),
	Entry("plain, with a refused delete of the clock", false, withRefusedDelete),
	Entry("with durable Cesium directories", true, asEngine),
)

func asEngine(e *crashEngine) crash.Engine { return e }

func withRefusedDelete(e *crashEngine) crash.Engine { return refusedDelete{e} }

// refusedDelete is a crashEngine whose every commit then runs a transaction that
// creates the channel x<k> and tries to delete the clock, which another record holds.
// The delete is refused, and the transaction commits the create.
type refusedDelete struct{ *crashEngine }

func (e refusedDelete) Commit(
	ctx context.Context,
	r crash.Record,
	ack crash.Ack,
) (crash.Ack, error) {
	got, err := e.crashEngine.Commit(ctx, r, ack)
	if err != nil {
		return 0, err
	}
	other := e.samples("x" + strconv.FormatUint(r.ID, 10))
	return got, e.db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := e.holders.NewCreate().
			Entry(&restrictingHolder{Key: "h", Channel: e.clock.Key()}).
			Exec(ctx, tx); err != nil {
			return err
		}
		w := e.svc.NewWriter(tx)
		var restricted gorp.RestrictError
		if err := w.Delete(ctx, e.clock.Key(), false); !errors.As(err, &restricted) {
			return errors.Join(
				errors.New("the delete of the clock was not refused"),
				err,
			)
		}
		return w.Create(ctx, &other)
	})
}

var errCommit = errors.New("commit failed")

// createPair creates the channels d<id> and s<id>.
func createPair(
	ctx context.Context,
	e *crashEngine,
	id uint64,
) (channel.Channel, channel.Channel) {
	GinkgoHelper()
	name := strconv.FormatUint(id, 10)
	data, scratch := e.samples("d"+name), e.samples("s"+name)
	Expect(e.create(ctx, &data)).To(Succeed())
	Expect(e.create(ctx, &scratch)).To(Succeed())
	return data, scratch
}

// writePair writes payload to the clock, data, and scratch, from second id.
func writePair(
	ctx context.Context,
	e *crashEngine,
	id uint64,
	data, scratch channel.Channel,
	payload []byte,
) error {
	clock := cesium.ChannelKey(e.clock.Key())
	start := telem.TimeStamp(id) * telem.SecondTS
	return commitFrame(ctx, e.cesium, clock, start, telem.MultiFrame(
		[]cesium.ChannelKey{
			clock,
			cesium.ChannelKey(data.Key()),
			cesium.ChannelKey(scratch.Key()),
		},
		[]telem.Series{
			stamps(id, len(payload)),
			telem.NewSeries(payload),
			telem.NewSeries(payload),
		},
	))
}

var _ = Describe("Crash adapter on the channel services", func() {
	var (
		disk *fault.FS
		e    *crashEngine
	)
	BeforeEach(func() {
		disk = MustSucceed(fault.New(fault.Config{}))
		e = MustSucceed(openCrashEngine(GinkgoT().Context(), disk))
		DeferCleanup(func(ctx SpecContext) { Expect(e.Close(ctx)).To(Succeed()) })
	})
	restart := func(ctx context.Context) {
		GinkgoHelper()
		Expect(e.Close(ctx)).To(Succeed())
		e = MustSucceed(openCrashEngine(ctx, disk))
	}
	// write creates the channels d1 and s1, and writes payload to both at second 1.
	write := func(
		ctx context.Context,
		payload []byte,
	) (data, scratch channel.Channel) {
		GinkgoHelper()
		data, scratch = createPair(ctx, e, 1)
		Expect(writePair(ctx, e, 1, data, scratch, payload)).To(Succeed())
		return data, scratch
	}

	It("Should recover the samples of each data channel after a reopen",
		func(ctx SpecContext) {
			write(ctx, []byte("taco"))
			restart(ctx)
			Expect(e.Recovered(ctx)).To(Equal([]crash.Record{
				{ID: 1, Payload: []byte("taco")},
			}))
			Expect(e.Audit(ctx)).To(Succeed())
		},
	)

	It("Should make each Cesium directory change durable at once, in that mode",
		func(ctx SpecContext) {
			Expect(e.Close(ctx)).To(Succeed())
			e = MustSucceed(openEngine(ctx, disk, true))
			Expect(commitFrame(ctx, e.cesium, 99, telem.SecondTS, telem.MultiFrame(
				[]cesium.ChannelKey{99},
				[]telem.Series{stamps(1, 1)},
			))).To(Succeed())
			image := MustSucceed(disk.Crash(fault.CrashConfig{}))
			Expect(names(image, "cesium/99")).To(Equal(names(disk, "cesium/99")))
			Expect(e.cesium.Delete([]cesium.ChannelKey{99})).To(Succeed())
			Expect(e.removed(99)).To(Succeed())
			image = MustSucceed(disk.Crash(fault.CrashConfig{}))
			Expect(MustSucceed(image.List("cesium"))).ToNot(ContainElement(
				WithTransform(os.FileInfo.Name, HavePrefix("99")),
			))
		},
	)

	It("Should report a Cesium channel with no record", func(ctx SpecContext) {
		Expect(commitFrame(ctx, e.cesium, 99, telem.SecondTS, telem.MultiFrame(
			[]cesium.ChannelKey{99},
			[]telem.Series{stamps(1, 1)},
		))).To(Succeed())
		MustSucceed(e.Recovered(ctx))
		Expect(e.Audit(ctx)).To(MatchError("cesium channel 99 has no record"))
	})

	It("Should report a deleted channel that kept its record and lost its samples",
		func(ctx SpecContext) {
			_, scratch := write(ctx, []byte("taco"))
			Expect(e.store.Set(ctx, written(scratch), nil)).To(Succeed())
			Expect(e.cesium.Delete(
				[]cesium.ChannelKey{cesium.ChannelKey(scratch.Key())},
			)).To(Succeed())
			Expect(e.removed(cesium.ChannelKey(scratch.Key()))).To(Succeed())
			MustSucceed(e.Recovered(ctx))
			Expect(
				e.Audit(ctx),
			).To(MatchError("s1 kept its record and lost its samples"))
		},
	)

	Describe("Kept data", func() {
		// loseRecord deletes the record of ch and nothing else, as a lost Pebble tail
		// does.
		loseRecord := func(ctx context.Context, ch channel.Channel) {
			GinkgoHelper()
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return gorp.NewDelete[channel.Key, *channel.Channel]().
					Where(gorp.MatchKeys[channel.Key, *channel.Channel](ch.Key())).
					Exec(ctx, tx)
			})).To(Succeed())
		}
		// stored tells whether storage holds a directory of key.
		stored := func(key channel.Key) bool {
			GinkgoHelper()
			return MustSucceed(e.ts.Exists(strconv.FormatUint(uint64(key), 10)))
		}
		remove := func(ctx context.Context, key channel.Key) error {
			return e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.svc.NewWriter(tx).Delete(ctx, key, false)
			})
		}

		It("Should keep a channel whose delete failed to commit, with no pending drop",
			func(ctx SpecContext) {
				data, _ := write(ctx, []byte("taco"))
				Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
					if err := e.svc.NewWriter(tx).
						Delete(ctx, data.Key(), false); err != nil {
						return err
					}
					gorp.BeforeCommit(
						tx,
						func(context.Context) error { return errCommit },
					)
					return nil
				})).To(MatchError(errCommit))
				restart(ctx)
				Expect(e.read(ctx, data)).To(Equal([]byte("taco")))
				// The pending drop rolled back with the delete of the record.
				Expect(pendingDrops(ctx, e.db)).To(BeEmpty())
				clock := cesium.ChannelKey(e.clock.Key())
				Expect(
					commitFrame(
						ctx,
						e.cesium,
						clock,
						2*telem.SecondTS,
						telem.MultiFrame(
							[]cesium.ChannelKey{
								clock,
								cesium.ChannelKey(data.Key()),
							},
							[]telem.Series{stamps(2, 2), telem.NewSeries([]byte("ab"))},
						),
					),
				).To(Succeed())
				Expect(e.read(ctx, data)).To(Equal([]byte("tacoab")))
			},
		)

		It("Should keep the samples of a kept channel that a delete names",
			func(ctx SpecContext) {
				data, _ := write(ctx, []byte("taco"))
				loseRecord(ctx, data)
				restart(ctx)
				Expect(stored(data.Key())).To(BeTrue())
				Expect(remove(ctx, data.Key())).To(Succeed())
				Expect(stored(data.Key())).To(BeTrue())
				restart(ctx)
				Expect(stored(data.Key())).To(BeTrue())
			},
		)

		It("Should open a kept data channel whose index a delete removed",
			func(ctx SpecContext) {
				data, _ := write(ctx, []byte("taco"))
				loseRecord(ctx, data)
				Expect(remove(ctx, e.clock.Key())).To(Succeed())
				restart(ctx)
				Expect(stored(data.Key())).To(BeTrue())
			},
		)

		It(
			"Should give a new channel no key that storage keeps",
			func(ctx SpecContext) {
				data, scratch := write(ctx, []byte("taco"))
				kept := []channel.Key{e.clock.Key(), data.Key(), scratch.Key()}
				held := e.cesium.Identity().DB
				Expect(held).ToNot(BeZero())
				Expect(e.Close(ctx)).To(Succeed())
				// The metadata store comes back with only the identity of the Cesium
				// root, as
				// after an undo to before the first channel.
				Expect(disk.Remove("kv")).To(Succeed())
				e = MustSucceed(openEngineHeld(ctx, disk, false, held))
				fresh := e.samples("d2")
				Expect(e.create(ctx, &fresh)).To(Succeed())
				Expect(kept).ToNot(ContainElement(e.clock.Key()))
				Expect(kept).ToNot(ContainElement(fresh.Key()))
				Expect(e.read(ctx, fresh)).To(BeEmpty())
				for _, k := range kept {
					Expect(stored(k)).To(BeTrue())
				}
			},
		)
	})
})

// commitSamples writes two samples of key, 1s and 2s, on a clock that no channel has.
func commitSamples(
	ctx context.Context,
	db *cesium.DB,
	key channel.Key,
	samples telem.Series,
) error {
	clock := cesium.ChannelKey(distchannel.NewKey(key.Lease(), 60_000))
	return commitFrame(ctx, db, clock, telem.SecondTS, telem.MultiFrame(
		[]cesium.ChannelKey{clock, cesium.ChannelKey(key)},
		[]telem.Series{telem.NewSeriesSecondsTSV(1, 2), samples},
	))
}

// deleteCases counts the crash images that a recovery finds in each state of a delete
// of a channel. The Core removes the record and saves a pending drop in one commit.
// Cesium logs a delete intent, the Core clears the pending drop, and Cesium removes the
// directory in the background and then ends the intent.
type deleteCases struct {
	// recorded is a pending drop whose record survived. The Core saves the pending drop
	// with the delete of the record, so no image holds one.
	recorded int
	// committed is a pending drop whose channel Cesium still holds.
	committed int
	// cutRemoval is a pending drop whose channel Cesium dropped, and whose directory a
	// crash kept.
	cutRemoval int
	// cutClear is a pending drop whose channel and directory are gone. Only a removal
	// that ends before the clear of the pending drop reaches it, so no spec needs one.
	cutClear int
	// swept is a delete intent of Cesium whose pending drop the Core cleared: the
	// removal of the directory is left to the recovery of Cesium.
	swept int
}

// observe counts the state of each delete of image. It reads an exact copy of image,
// so the recovery under test opens the files as the crash left them.
func (c *deleteCases) observe(ctx context.Context, image *fault.FS) {
	GinkgoHelper()
	if !MustSucceed(image.Exists("kv")) || !MustSucceed(image.Exists("cesium")) {
		return
	}
	cp := MustSucceed(image.Crash(fault.CrashConfig{}))
	e := &crashEngine{fs: cp, removing: &atomic.Int32{}}
	defer func() { Expect(e.Close(ctx)).To(Succeed()) }()
	Expect(e.openKV(ctx, MustSucceed(cp.Sub("kv")))).To(Succeed())
	pending := pendingDrops(ctx, e.db)
	// The recovery under test reports an image that Cesium cannot open.
	ts, err := openCrashCesium(
		ctx,
		MustSucceed(cp.Sub("cesium")),
		cesium.WithIdentity(MustSucceed(e.identity())),
	)
	if err != nil {
		return
	}
	e.closers = append(e.closers, func() error { return ts.Close(ctx) })
	// Open loads the intents, and Run ends them, so the keys come before Run.
	live, deleting := set.New[cesium.ChannelKey](), set.New[cesium.ChannelKey]()
	for _, k := range MustSucceed(ts.Keys()) {
		if k.Deleted {
			deleting.Add(k.Key)
		} else {
			live.Add(k.Key)
		}
	}
	e.closers = append(e.closers, goRun(ctx, ts.Run))
	c.tally(ctx, image, e, pending, live, deleting)
}

// tally counts each key of pending and of deleting, the keys whose delete intent
// Cesium holds.
func (c *deleteCases) tally(
	ctx context.Context,
	image *fault.FS,
	e *crashEngine,
	pending []channel.PendingDrop,
	live, deleting set.Set[cesium.ChannelKey],
) {
	GinkgoHelper()
	recorded := func(key channel.Key) bool {
		GinkgoHelper()
		ch := new(channel.Channel)
		err := gorp.NewRetrieve[channel.Key, *channel.Channel]().
			Where(gorp.MatchKeys[channel.Key, *channel.Channel](key)).
			Entry(&ch).
			Exec(ctx, e.db)
		if err == nil {
			return true
		}
		Expect(err).To(MatchError(query.ErrNotFound))
		return false
	}
	for _, d := range pending {
		for _, key := range d.Keys {
			k := cesium.ChannelKey(key)
			deleting.Remove(k)
			switch {
			case recorded(key):
				c.recorded++
			case live.Contains(k):
				c.committed++
			case MustSucceed(image.Exists(fmt.Sprintf("cesium/%d", k))):
				c.cutRemoval++
			default:
				c.cutClear++
			}
		}
	}
	for k := range deleting {
		if !recorded(channel.Key(k)) {
			c.swept++
		}
	}
}

// run runs the crash table in one mode under profile, and counts the cases it reaches.
func (c *deleteCases) run(
	ctx context.Context,
	profile crash.Profile,
	dirsDurable bool,
) {
	GinkgoHelper()
	_, err := crash.Run(ctx, crash.Config{
		Open: func(ctx context.Context, fs xfs.FS) (crash.Engine, error) {
			if image, ok := fs.(*fault.FS); ok {
				c.observe(ctx, image)
			}
			return openEngine(ctx, fs, dirsDurable)
		},
		Commits:    4,
		Stride:     1,
		Profile:    profile,
		Exhaustive: true,
	})
	var v *crash.Violation
	Expect(err == nil || errors.As(err, &v)).To(BeTrue(), "run failed: %v", err)
}

var _ = Describe("Crash adapter, delete cases", func() {
	It("Should reach each crash case of a delete in the crash table",
		func(ctx SpecContext) {
			var cases deleteCases
			for _, profile := range []crash.Profile{crash.Strict, crash.Partial} {
				cases.run(ctx, profile, false)
				cases.run(ctx, profile, true)
			}
			Expect(cases.recorded).To(BeZero())
			Expect(cases.committed).To(BeNumerically(">", 0))
			Expect(cases.cutRemoval).To(BeNumerically(">", 0))
			Expect(cases.swept).To(BeNumerically(">", 0))
		},
	)
})
