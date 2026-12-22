// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift_test

import (
	"context"
	"encoding/json/v2"
	"net"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/sift"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/breaker"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

var (
	db         *gorp.DB
	statusSvc  *status.Service
	rackSvc    *rack.Service
	deviceSvc  *device.Service
	secretSvc  *secret.Service
	taskSvc    *task.Service
	channelSvc *channel.Service
	framerSvc  *framer.Service
	rangerSvc  *ranger.Service
	labelSvc   *label.Service
	siftSvc    *sift.Service
	siftConfig sift.ServiceConfig
	certSvc    *certificate.Service
	groupSvc   *group.Service
)

func TestSift(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Sift Suite", SuiteConfig())
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	// Storage picks a clock for the channels with no index, by a key of no channel.
	var clocks atomic.Uint32
	clocks.Store(1<<20 | 1<<19)
	layer := DeferClose(storagetestutil.OpenLayer(
		GinkgoT().Context(),
		storage.LayerConfig{
			ClockKeys: func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
				keys := make([]cesium.ChannelKey, n)
				for i := range keys {
					keys[i] = clocks.Add(1)
				}
				return keys, nil
			},
		},
	))
	node := testutil.NewNode(ctx, distribution.LayerConfig{Storage: layer.Layer})
	db = node.DB
	groupSvc = MustOpen(
		group.OpenService(
			ctx,
			group.ServiceConfig{DB: db, NameRules: channeltestutil.NameRules()},
		),
	)
	labelSvc = MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
	statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{DB: db}))
	rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:         db,
		HostKey:    1,
		Status:     statusSvc,
		DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		// No Driver reports for the rack, so a check would overwrite task statuses.
		HealthCheckInterval: telem.Hour,
	}))
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return rackSvc.NewWriter(tx).Apply(
			ctx,
			rackSvc.EmbeddedKey,
			rack.NewSetAction(rack.SetPayload{
				Path:  []string{"integrations"},
				Value: []string{environment.Integration},
			}),
		)
	})).To(Succeed())
	secretSvc = secrettestutil.OpenService(
		ctx,
		db,
		secret.ServiceConfig{Rack: rackSvc.EmbeddedKey},
	)
	deviceSvc = MustOpen(device.OpenService(ctx, device.ServiceConfig{
		DB:     db,
		Status: statusSvc,
	}))
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      db,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groupSvc,
	}))
	calcSvc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      db,
		Channel: channelSvc,
		Framer:  node.Framer,
	}))
	channelGraph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
		DB:          db,
		Calculation: calcSvc,
		Channel:     channelSvc,
		Status:      statusSvc,
		Group:       groupSvc,
	}))
	framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           db,
		Framer:       node.Framer,
		Channel:      channelSvc,
		Calculation:  calcSvc,
		ChannelGraph: channelGraph,
	}))
	rangerSvc = MustOpen(ranger.OpenService(ctx, ranger.ServiceConfig{
		DB:    db,
		Group: groupSvc,
	}))
	certSvc = MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
		DB:      db,
		Secret:  secretSvc,
		Status:  statusSvc,
		Rack:    rackSvc.EmbeddedKey,
		HostKey: 1,
	}))
	siftConfig = sift.ServiceConfig{
		DB:          db,
		Status:      statusSvc,
		Secret:      secretSvc,
		Certificate: certSvc,
		Rack:        rackSvc,
	}
	siftSvc = MustOpen(sift.OpenService(ctx, siftConfig))
	taskSvc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
		DB:      db,
		Rack:    rackSvc,
		Status:  statusSvc,
		Channel: channelSvc,
		ImEx:    imex.NewService(),
		Configs: MustSucceed(taskconfig.NewRegistry(siftSvc.Stores()...)),
	}))
})

// factoryConfig returns the configuration of a factory on the services of the suite.
func factoryConfig() sift.FactoryConfig {
	return sift.FactoryConfig{
		DB:                 db,
		Status:             statusSvc,
		Secret:             secretSvc,
		Environments:       siftSvc.Environments,
		Certificate:        certSvc,
		Ranger:             rangerSvc,
		Channel:            channelSvc,
		Framer:             framerSvc,
		Label:              labelSvc,
		Task:               taskSvc,
		Timeout:            2 * telem.Second,
		CheckpointInterval: 20 * telem.Millisecond,
		Retry:              breaker.Config{BaseInterval: 5 * time.Millisecond},
	}
}

// heldRetryConfig is factoryConfig with a retry that waits on clock, so a spec can see
// or act on a task while it waits to retry.
func heldRetryConfig(clock *timetestutil.Clock) sift.FactoryConfig {
	cfg := factoryConfig()
	cfg.Retry = breaker.Config{BaseInterval: time.Second, Clock: clock}
	return cfg
}

// openFactory opens a factory with cfg, and runs it until the spec ends.
func openFactory(cfg sift.FactoryConfig) *sift.Factory {
	GinkgoHelper()
	f := MustOpen(sift.OpenFactory(GinkgoT().Context(), cfg))
	StartRun(f.Run)
	return f
}

// advancing returns check after a move of clock by an hour, so each retry that waits
// on clock runs before check.
func advancing(clock *timetestutil.Clock, check func(g Gomega)) func(g Gomega) {
	return func(g Gomega) {
		clock.Advance(time.Hour)
		check(g)
	}
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// toJSON converts v into the map a stored device or command holds.
func toJSON(v any) msgpack.EncodedJSON {
	GinkgoHelper()
	b := MustSucceed(json.Marshal(v))
	var m msgpack.EncodedJSON
	Expect(json.Unmarshal(b, &m)).To(Succeed())
	return m
}

// createAPIKey creates a stored secret that holds value.
func createAPIKey(ctx context.Context, value string) secret.Key {
	GinkgoHelper()
	s := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: "sift-" + uuid.New().String()[:8]},
	}}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return secretSvc.NewWriter(tx).Create(ctx, &s, []byte(value))
	})).To(Succeed())
	return s.Base().Key
}

// createEnvironment creates a Sift environment at the address of props, with its API
// key or none, on the embedded rack, and deletes it after the spec. A loopback host
// connects without TLS. A scan task checks every environment of the rack before it
// writes a status, so an environment that outlives its spec delays the statuses of
// later specs.
func createEnvironment(
	ctx context.Context,
	props sift.Properties,
) environment.Environment {
	GinkgoHelper()
	var e environment.Environment
	e.SetDefaults()
	e.Rack = rackSvc.EmbeddedKey
	e.Name = "sift-" + uuid.New().String()[:8]
	if props.APIKey != uuid.Nil() {
		e.APIKey = new(props.APIKey)
	}
	host, port, err := net.SplitHostPort(props.URI)
	if err != nil {
		host = props.URI
	} else {
		p := uint16(MustSucceed(strconv.ParseUint(port, 10, 16)))
		e.Address.Port = &p
	}
	e.Address.Host = host
	if host == "localhost" || net.ParseIP(host).IsLoopback() {
		e.Transport = environment.Transport{Variant: environment.PlaintextTransport{}}
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return siftSvc.Environments.NewWriter(tx).Create(ctx, &e)
	})).To(Succeed())
	deleteAfterSpec(e)
	return e
}

func deleteAfterSpec(e environment.Environment) {
	GinkgoHelper()
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return siftSvc.Environments.NewWriter(tx).Delete(ctx, e.Key)
		})).To(Succeed())
	})
}

// newTask stores and returns a task of typ holding cfg. newTask skips task.Writer,
// which writes a status of its own, so a spec sees only the statuses the factory
// writes.
func newTask(ctx context.Context, typ string, cfg msgpack.EncodedJSON) task.Task {
	GinkgoHelper()
	t := task.Task{
		Key:    uuid.New(),
		Rack:   rackSvc.EmbeddedKey,
		Name:   "test-" + typ,
		Type:   typ,
		Config: cfg,
	}
	Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, db)).
		To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return taskSvc.NewWriter(tx).Delete(ctx, t.Key, true)
		})).To(Succeed())
	})
	return t
}

func taskStatus(ctx context.Context, t task.Task) (task.Status, error) {
	var stat task.Status
	err := statusSvc.NewRetrieve[task.StatusDetails]().
		Where(status.MatchOwners[task.StatusDetails](t.ResourceID())).
		Entry(&stat).
		Exec(ctx, db)
	return stat, err
}

func environmentStatus(
	ctx context.Context,
	e environment.Environment,
) environment.Status {
	GinkgoHelper()
	var stat environment.Status
	Expect(statusSvc.NewRetrieve[environment.StatusDetails]().
		Where(status.MatchOwners[environment.StatusDetails](e.ResourceID())).
		Entry(&stat).
		Exec(ctx, db)).To(Succeed())
	return stat
}

// createIndex creates an index channel with a unique name.
func createIndex(ctx context.Context) channel.Channel {
	GinkgoHelper()
	idx := channel.Channel{
		Name:     "time_" + uuid.New().String()[:8],
		DataType: telem.TimestampT,
		IsIndex:  true,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &idx)
	})).To(Succeed())
	return idx
}

// createData creates a float64 channel on idx with a unique name. It has no index when
// idx is the zero channel.
func createData(ctx context.Context, idx channel.Channel) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{
		Name:       "data_" + uuid.New().String()[:8],
		DataType:   telem.Float64T,
		LocalIndex: idx.LocalKey,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// write writes the samples of ch at stamps to storage, in the data type of values.
func write(
	ctx context.Context,
	idx, ch channel.Channel,
	stamps []telem.TimeStamp,
	values telem.Series,
) {
	GinkgoHelper()
	keys := channel.Keys{idx.Key(), ch.Key()}
	w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
		Keys:           keys,
		Start:          stamps[0],
		ControlSubject: testSubject,
		DataTypes:      map[channel.Key]telem.DataType{ch.Key(): values.DataType},
	}))
	Expect(MustSucceed(w.Write(frame.NewMulti(
		keys,
		[]telem.Series{telem.NewSeries(stamps), values},
	)))).To(BeTrue())
	Expect(w.Close()).To(Succeed())
}

// createRange creates a range over tr.
func createRange(ctx context.Context, tr telem.TimeRange) ranger.Range {
	GinkgoHelper()
	r := ranger.Range{Name: "test-" + uuid.New().String()[:8], TimeRange: tr}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return rangerSvc.NewWriter(tx).Create(ctx, &r)
	})).To(Succeed())
	return r
}

// execCommand runs a command on the task dt of t and returns the status that answers
// it.
func execCommand(
	ctx context.Context,
	dt driver.Task,
	t task.Task,
	typ string,
	args any,
) task.Status {
	GinkgoHelper()
	key := uuid.New().String()
	Expect(dt.Exec(ctx, task.Command{
		Task: t.Key,
		Type: typ,
		Key:  key,
		Args: toJSON(args),
	})).To(Succeed())
	var stat task.Status
	Eventually(func() (task.Status, error) {
		var err error
		stat, err = taskStatus(ctx, t)
		return stat, err
	}).WithTimeout(10 * time.Second).Should(HaveField("Details.Cmd", key))
	return stat
}

// uploadStatus retrieves the status of the upload with key, or returns
// query.ErrNotFound.
func uploadStatus(ctx context.Context, key status.Key) (sift.UploadStatus, error) {
	var s sift.UploadStatus
	err := statusSvc.NewRetrieve[sift.UploadDetails]().
		Where(status.MatchKeys[sift.UploadDetails](key)).
		Entry(&s).
		Exec(ctx, db)
	return s, err
}

var testSubject = control.Subject{Name: "test_writer"}
