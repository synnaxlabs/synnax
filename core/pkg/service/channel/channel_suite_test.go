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
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"uuid"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	gomegaTypes "github.com/onsi/gomega/types"
	"github.com/samber/lo"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel/versions"
	v1 "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	. "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/validate"
)

var (
	db  *gorp.DB
	svc *channel.Service
)

// errRollback is the error that a spec rolls back a transaction with.
var errRollback = errors.New("rollback")

// bodyFails rolls back a transaction from its body.
func bodyFails(gorp.Tx) error { return errRollback }

// laterHookFails fails the commit of tx in a hook that runs after the hooks that the
// transaction registered before it.
func laterHookFails(tx gorp.Tx) error {
	gorp.BeforeCommit(tx, func(context.Context) error { return errRollback })
	return nil
}

func TestChannel(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Channel Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// serviceConfig builds a channel ServiceConfig for the node on db, opening the group,
// label, and status services the channel service depends on. It also returns the group
// service.
func serviceConfig(
	ctx context.Context,
	node testutil.Node,
	db *gorp.DB,
) (channel.ServiceConfig, *group.Service) {
	GinkgoHelper()
	groupSvc := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB: db,
	}))
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: db,
	}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	return channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      db,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
	}, groupSvc
}

// openService opens a channel service for the node and creates the node's built-in
// control channel, mirroring what the service layer's OpenLayer does in production.
// Tests rely on the control channel for their local-key and channel-count expectations.
// Extra configs override the derived distribution-layer fields.
func openService(
	ctx context.Context,
	node testutil.Node,
	cfgs ...channel.ServiceConfig,
) *channel.Service {
	GinkgoHelper()
	cfg, _ := serviceConfig(ctx, node, node.DB)
	svc := MustOpen(channel.OpenService(
		ctx,
		append([]channel.ServiceConfig{cfg}, cfgs...)...,
	))
	StartRun(svc.Run)
	return svc
}

// failingStorage returns a node whose time-series engine runs on a file system that can
// fail, and that file system.
func failingStorage(ctx context.Context) (testutil.Node, *FaultyFS) {
	GinkgoHelper()
	tsFS := WrapFaultyFS(xfs.NewMem())
	store := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
		Dirname:   "data",
		Version:   "0.0.0",
		KVFS:      vfs.NewMem(),
		TSFS:      tsFS,
		ClockKeys: clockKeys(specClock),
	}))
	StartRun(store.Run)
	return testutil.NewNode(ctx, distribution.LayerConfig{Storage: store}), tsFS
}

// async runs f in the background. The returned channel receives its result, so a spec
// fails, and does not hang, when f never returns.
func async[T any](f func() T) <-chan T {
	res := make(chan T, 1)
	go func() {
		defer GinkgoRecover()
		res <- f()
	}()
	return res
}

// fixture is a channel service with the group service and the DB that it writes to.
type fixture struct {
	db     *gorp.DB
	groups *group.Service
	status *status.Service
	svc    *channel.Service
}

// openFixture opens a fixture on a node of its own, with cfgs over the default config
// of the channel service. It closes when the spec or the container ends.
func openFixture(ctx context.Context, cfgs ...channel.ServiceConfig) fixture {
	GinkgoHelper()
	node := testutil.NewNode(ctx)
	cfg, groups := serviceConfig(ctx, node, node.DB)
	return fixture{
		db:     node.DB,
		groups: groups,
		status: cfg.Status,
		svc: MustOpen(channel.OpenService(
			ctx,
			append([]channel.ServiceConfig{cfg}, cfgs...)...,
		)),
	}
}

// write calls f with a channel writer in a transaction of its own.
func (x fixture) write(ctx context.Context, f func(channel.Writer) error) error {
	return x.db.WithTx(ctx, func(tx gorp.Tx) error { return f(x.svc.NewWriter(tx)) })
}

func (x fixture) create(
	ctx context.Context,
	ch *channel.Channel,
	opts ...channel.CreateOption,
) error {
	return x.write(ctx, func(w channel.Writer) error {
		return w.Create(ctx, ch, opts...)
	})
}

func (x fixture) createMany(ctx context.Context, channels ...channel.Channel) error {
	return x.write(ctx, func(w channel.Writer) error {
		return w.CreateMany(ctx, &channels)
	})
}

// createIn creates a virtual channel with the handle name in the folder g, or at the
// top level when g is nil.
func (x fixture) createIn(
	ctx context.Context,
	name string,
	g *group.Key,
) channel.Channel {
	GinkgoHelper()
	ch := virtualIn(name, g)
	Expect(x.create(ctx, &ch)).To(Succeed())
	return ch
}

func (x fixture) rename(ctx context.Context, k channel.Key, name string) error {
	return x.write(ctx, func(w channel.Writer) error {
		return w.ChangeHandle(ctx, k, name, false)
	})
}

func (x fixture) move(ctx context.Context, to *group.Key, keys ...channel.Key) error {
	return x.write(ctx, func(w channel.Writer) error {
		return w.SetGroup(ctx, to, keys...)
	})
}

func (x fixture) apply(
	ctx context.Context,
	k channel.Key,
	actions ...channel.Action,
) error {
	return x.write(ctx, func(w channel.Writer) error {
		_, err := w.Apply(ctx, k, actions...)
		return err
	})
}

// writeGroups calls f with a group writer in a transaction of its own.
func (x fixture) writeGroups(ctx context.Context, f func(group.Writer) error) error {
	return x.db.WithTx(ctx, func(tx gorp.Tx) error { return f(x.groups.NewWriter(tx)) })
}

// tryFolder creates a channel folder named name under parent, or at the top level when
// parent is nil, and returns the stored folder.
func (x fixture) tryFolder(
	ctx context.Context,
	name string,
	parent *group.Key,
) (group.Group, error) {
	return x.createFolder(ctx, group.Group{Name: name}, parent)
}

// tryHandle creates a channel folder as tryFolder does, with the handle given, so that
// a taken handle fails.
func (x fixture) tryHandle(
	ctx context.Context,
	handle string,
	parent *group.Key,
) (group.Group, error) {
	return x.createFolder(ctx, group.Group{Name: handle, Handle: handle}, parent)
}

func (x fixture) createFolder(
	ctx context.Context,
	g group.Group,
	parent *group.Key,
) (group.Group, error) {
	g.Scope = resource.TypeChannel
	if parent != nil {
		g.Parent = new(group.ResourceID(*parent))
	}
	if err := x.writeGroups(ctx, func(w group.Writer) error {
		return w.Create(ctx, &g)
	}); err != nil {
		return group.Group{}, err
	}
	return g, nil
}

// folder creates a folder as tryFolder does, and returns its key.
func (x fixture) folder(
	ctx context.Context,
	name string,
	parent *group.Key,
) *group.Key {
	GinkgoHelper()
	g := MustSucceed(x.tryFolder(ctx, name, parent))
	return &g.Key
}

// retrieveChannel returns the channel that svc stores under k in snap.
func retrieveChannel(
	ctx context.Context,
	svc *channel.Service,
	snap gorp.Snapshot,
	k channel.Key,
) channel.Channel {
	GinkgoHelper()
	var ch channel.Channel
	Expect(svc.NewRetrieve().
		Where(channel.MatchKeys(k)).
		Entry(&ch).
		Exec(ctx, snap)).To(Succeed())
	return ch
}

// stored returns the stored channel with key k.
func (x fixture) stored(ctx context.Context, k channel.Key) channel.Channel {
	GinkgoHelper()
	return retrieveChannel(ctx, x.svc, x.db, k)
}

// keysAt returns the keys of the channels that f matches in snap.
func (x fixture) keysAt(
	ctx context.Context,
	snap gorp.Snapshot,
	f channel.Filter,
) []channel.Key {
	GinkgoHelper()
	var chs []channel.Channel
	Expect(x.svc.NewRetrieve().Where(f).Entries(&chs).Exec(ctx, snap)).To(Succeed())
	return channel.KeysFromChannels(chs)
}

// virtualIn returns a virtual channel with the handle name in the folder g.
func virtualIn(name string, g *group.Key) channel.Channel {
	return channel.Channel{
		Handle:   name,
		DataType: telem.Float32T,
		Virtual:  true,
		Group:    g,
	}
}

// takenText returns the text of the error for a handle that holder, "channel" or
// "group", has in the folder g.
func takenText(holder, name string, g *group.Key) string {
	text := "a " + holder + " with the handle " + name + " already exists"
	if g != nil {
		text += " in the same group"
	}
	return text
}

// refusedAt matches a validation error on the handle at position i of a request.
func refusedAt(i int) OmegaMatcher {
	return SatisfyAll(
		MatchError(validate.ErrValidation),
		WithTransform(func(err error) []string {
			pathErr, _ := errors.AsType[validate.PathError](err)
			return pathErr.Path
		}, Equal([]string{strconv.Itoa(i), "handle"})),
	)
}

// openNodeWithClock opens a Node on the pointer log whose storage holds samples of a
// recorded channel on clock, a clock with no channel. It also returns the config that
// opened the node's channel service, whose group, label, and status services stay open.
func openNodeWithClock(
	ctx context.Context,
	clock channel.Key,
) (testutil.Node, channel.ServiceConfig) {
	GinkgoHelper()
	store := DeferClose(storagetestutil.OpenLayer(
		GinkgoT().Context(),
		storage.LayerConfig{
			ClockKeys: clockKeys(clock),
		},
	))
	node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: store.Layer})
	cfg, _ := serviceConfig(ctx, node, node.DB)
	svc := MustSucceed(channel.OpenService(ctx, cfg))
	data := createTyped(ctx, node.DB, svc, telem.Float64T)
	Expect(svc.Close()).To(Succeed())
	Expect(writeSamples(ctx, store.TS, data.Key())).To(Equal(clock))
	return node, cfg
}

// createTyped creates a channel of dt with a unique name through svc.
func createTyped(
	ctx context.Context,
	db *gorp.DB,
	svc *channel.Service,
	dt telem.DataType,
) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Handle: channeltestutil.UniqueChannelName(), DataType: dt}
	channeltestutil.Create(ctx, db, svc, &ch)
	return ch
}

// createStored writes channels in their current shape straight to the channel table of
// db, after the stored channel migrations, so a service that opens later reads them.
func createStored(ctx context.Context, db *gorp.DB, channels ...channel.Channel) {
	GinkgoHelper()
	Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
		DB:         db,
		Namespace:  types.Name[channel.Channel](),
		Migrations: versions.NewMigrations(1),
	})).To(Succeed())
	Expect(
		gorp.WrapWriter[channel.Key, *channel.Channel](
			db,
		).Set(ctx, lo.ToSlicePtr(channels)...),
	).
		To(Succeed())
}

// createV062 stores channels as a v0.62 Core left them: in the v1 shape, after each
// migration before the first one of v0.63, which run when a service opens db.
func createV062(ctx context.Context, db *gorp.DB, channels ...v1.Channel) {
	GinkgoHelper()
	chain := versions.NewMigrations(1)
	upgrade := slices.IndexFunc(chain, func(m gorp.Migration) bool {
		return strings.HasPrefix(m.Key(), "v63_")
	})
	Expect(upgrade).To(BeNumerically(">", 0))
	Expect(gorp.Migrate(ctx, gorp.MigrateConfig{
		DB:         db,
		Namespace:  types.Name[channel.Channel](),
		Migrations: chain[:upgrade],
	})).To(Succeed())
	Expect(
		gorp.WrapWriter[v1.Key, *v1.Channel](db).Set(ctx, lo.ToSlicePtr(channels)...),
	).
		To(Succeed())
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	db = node.DB
	MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
	svc = openService(ctx, node)
})

var testSubject = control.Subject{Name: "test_writer"}

// storeHandle gives the channel with key k the handle name past the writer, as an older
// Core could store it.
func storeHandle(
	ctx context.Context,
	db *gorp.DB,
	svc *channel.Service,
	k channel.Key,
	name string,
) {
	GinkgoHelper()
	ch := retrieveChannel(ctx, svc, db, k)
	ch.Handle = name
	Expect(gorp.WrapWriter[channel.Key, *channel.Channel](db).Set(ctx, &ch)).
		To(Succeed())
}

// createFolder creates a channel folder named name in tx and returns its key. The
// folder sits under parent, or at the top when parent is nil.
func createFolder(
	ctx context.Context,
	tx gorp.Tx,
	groups *group.Service,
	name string,
	parent *group.Key,
) group.Key {
	GinkgoHelper()
	g := group.Group{Name: name, Scope: resource.TypeChannel}
	if parent != nil {
		g.Parent = new(group.ResourceID(*parent))
	}
	Expect(groups.NewWriter(tx).Create(ctx, &g)).To(Succeed())
	return g.Key
}

// corrupt overwrites the stored T with key, so that each decode of it fails.
func corrupt[T any, E interface {
	*T
	gorp.Entry[channel.Key]
}](ctx context.Context, db *gorp.DB, key channel.Key) {
	GinkgoHelper()
	iter := MustSucceed(gorp.WrapReader[channel.Key, E](db).
		OpenIterator(gorp.IterOptions{}))
	var raw []byte
	for iter.First(); iter.Valid(); iter.Next() {
		if v := iter.Value(); v != nil && v.GorpKey() == key {
			raw = slices.Clone(iter.Key())
			break
		}
	}
	Expect(iter.Close()).To(Succeed())
	Expect(raw).ToNot(BeNil())
	Expect(db.Set(ctx, raw, []byte("corrupt"))).To(Succeed())
}

// commitFrame writes fr from start with one writer on clock, commits it, and closes the
// writer. Each key of fr gets the data type of its series.
func commitFrame(
	ctx context.Context,
	db *cesium.DB,
	clock cesium.ChannelKey,
	start telem.TimeStamp,
	fr cesium.Frame,
) error {
	types := map[cesium.ChannelKey]telem.DataType{clock: telem.TimestampT}
	for key, s := range fr.Entries() {
		types[key] = s.DataType
	}
	w, err := db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: fr.KeysSlice(),
		Clock:    clock,
		Start:    start,
		Types:    types,
	})
	if err != nil {
		return err
	}
	if _, _, err = w.Write(ctx, fr, nil); err == nil {
		_, _, err = w.Commit(ctx, nil)
	}
	return errors.Join(err, w.Close(ctx))
}

// writeIndex writes the samples of an index channel key to ts alone, as a v0.62 Core
// did, which gives key storage.
func writeIndex(ctx context.Context, ts *cesium.DB, key channel.Key) {
	GinkgoHelper()
	Expect(commitFrame(ctx, ts, uint32(key), telem.SecondTS, telem.UnaryFrame(
		uint32(key),
		telem.NewSeriesSecondsTSV(1, 2, 3),
	))).To(Succeed())
}

// specClock is the clock that clockKeys gives in most specs. It names no channel.
const specClock channel.Key = 7<<20 | 9

// clockKeys returns a source of clock keys that gives clock alone.
func clockKeys(
	clock channel.Key,
) func(context.Context, int) ([]cesium.ChannelKey, error) {
	return func(context.Context, int) ([]cesium.ChannelKey, error) {
		return []cesium.ChannelKey{uint32(clock)}, nil
	}
}

// writeSamples writes the values 1 to 3 of the Float64 channel key to ts, from 1 s and
// 1 s apart, on a clock that ts picks. It returns that clock.
func writeSamples(ctx context.Context, ts *cesium.DB, key channel.Key) channel.Key {
	GinkgoHelper()
	w := MustSucceed(ts.OpenWriter(ctx, cesium.WriterConfig{
		Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(key)}}},
		Types:  map[cesium.ChannelKey]telem.DataType{uint32(key): telem.Float64T},
		Start:  telem.SecondTS,
	}))
	clock := w.Clocks()[0]
	MustSucceed2(w.Write(ctx, telem.MultiFrame(
		[]cesium.ChannelKey{clock, uint32(key)},
		[]telem.Series{
			telem.NewSeriesSecondsTSV(1, 2, 3),
			telem.NewSeriesV(1.0, 2.0, 3.0),
		},
	), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
	return channel.Key(clock)
}

// liveKey matches a stored key of storage that is key and has no delete in progress.
func liveKey(key channel.Key) gomegaTypes.GomegaMatcher {
	return SatisfyAll(HaveField("Key", uint32(key)), HaveField("Deleted", BeFalse()))
}

// writeTimed writes the values 1 to 3 of the Float64 channel data to ts, from start and
// 1 s apart, on the clock index.
func writeTimed(
	ctx context.Context,
	ts *cesium.DB,
	index, data channel.Key,
	start telem.TimeStamp,
) {
	GinkgoHelper()
	Expect(commitFrame(ctx, ts, uint32(index), start, telem.MultiFrame(
		[]cesium.ChannelKey{uint32(index), uint32(data)},
		[]telem.Series{
			telem.NewSeriesV(start, start.Add(telem.Second), start.Add(2*telem.Second)),
			telem.NewSeriesV(1.0, 2.0, 3.0),
		},
	))).To(Succeed())
}

// clockOf opens a writer of the Float64 channel data in a group with no index and
// returns the clock that ts picks for it.
func clockOf(ctx context.Context, ts *cesium.DB, data channel.Key) channel.Key {
	GinkgoHelper()
	w := MustSucceed(ts.OpenWriter(ctx, cesium.WriterConfig{
		Groups: []cesium.Group{{Keys: []cesium.ChannelKey{uint32(data)}}},
		Types:  map[cesium.ChannelKey]telem.DataType{uint32(data): telem.Float64T},
		Start:  10 * telem.SecondTS,
	}))
	clocks := w.Clocks()
	Expect(w.Close(ctx)).To(Succeed())
	Expect(clocks).To(HaveLen(1))
	return channel.Key(clocks[0])
}

// pendingDrops returns the channel deletes whose storage drop has not finished.
func pendingDrops(ctx context.Context, r gorp.Snapshot) []channel.PendingDrop {
	GinkgoHelper()
	var drops []channel.PendingDrop
	Expect(
		gorp.BindValues(gorp.NewRetrieve[uuid.UUID, *channel.PendingDrop](), &drops).
			Exec(ctx, r),
	).To(Succeed())
	return drops
}

// storedStatus returns the status with key.
func storedStatus(
	ctx context.Context,
	r gorp.Snapshot,
	key status.Key,
) (status.Status[any], error) {
	var st status.Status[any]
	err := gorp.BindValue(gorp.NewRetrieve[status.Key, *status.Status[any]]().
		Where(gorp.MatchKeys[status.Key, *status.Status[any]](key)), &st).
		Exec(ctx, r)
	return st, err
}

// failedDrops returns the statuses of storage drops that failed.
func failedDrops(ctx context.Context, r gorp.Snapshot) []status.Status[any] {
	GinkgoHelper()
	var raised []status.Status[any]
	Expect(
		gorp.BindValues(gorp.NewRetrieve[status.Key, *status.Status[any]](), &raised).
			Exec(ctx, r),
	).To(Succeed())
	return lo.Filter(raised, func(st status.Status[any], _ int) bool {
		return strings.HasPrefix(st.Key, "channel_drop_failed/")
	})
}
