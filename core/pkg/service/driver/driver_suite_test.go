// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package driver_test

import (
	"context"
	"sync"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	distchannel "github.com/synnaxlabs/synnax/pkg/distribution/channel"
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
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kafkaversions "github.com/synnaxlabs/synnax/pkg/service/kafka/versions"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/content"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/hookkv"
)

var (
	node testutil.Node
	// hookedKV stores the node, so a spec can intercept the commits of db.
	hookedKV    *hookkv.DB
	db          *gorp.DB
	rackService *rack.Service
	// coreRack is the key of the rack that each Driver of the suite runs on.
	coreRack    rack.Key
	brokers     *broker.Service
	taskService *task.Service
	channelSvc  *channel.Service
	framerSvc   *framer.Service
	statusSvc   *status.Service
)

func TestDriver(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Driver Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	clocks := MustSucceed(distchannel.NewClockLease(distchannel.ClockLeaseConfig{
		ErrorHandler: func(err error) { panic(err) },
	}))
	clockKeys := func(ctx context.Context, n int) ([]cesium.ChannelKey, error) {
		keys, err := clocks.Take(ctx, n)
		return keys.Uint32(), err
	}
	st := DeferClose(storagetestutil.OpenLayer(
		GinkgoT().Context(), storage.LayerConfig{ClockKeys: clockKeys},
	))
	hookedKV = DeferClose(hookkv.New())
	hookedDB := gorp.Wrap(hookedKV)
	StartRun(hookedDB.Run)
	node = testutil.NewNode(ctx, distribution.LayerConfig{
		Storage: &storage.Layer{
			KV:                hookedKV,
			TS:                st.TS,
			Gorp:              hookedDB,
			PointerLogEnabled: true,
		},
	})
	clocks.Bind(node.Channel)
	db = node.DB
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: node.DB,
	}))
	statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: node.DB,
	}))
	roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{
		DB: node.DB,
	}))
	rackService = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:         node.DB,
		HostKey:    1,
		Status:     statusSvc,
		DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roleSvc)),
		// No Driver reports for the rack, so a check would overwrite task statuses.
		HealthCheckInterval: telem.Hour,
	}))
	coreRack = MustSucceed(rackService.RetrieveOrCreateEmbedded(ctx, "Node 1")).Key
	groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
		DB:        node.DB,
		NameRules: channeltestutil.NameRules(),
	}))
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      node.DB,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groups,
	}))
	calcSvc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      node.DB,
		Channel: channelSvc,
		Framer:  node.Framer,
	}))
	channelGraph := MustOpen(calcgraph.Open(ctx, calcgraph.Config{
		DB:          node.DB,
		Calculation: calcSvc,
		Channel:     channelSvc,
		Status:      statusSvc,
		Group:       groups,
	}))
	framerSvc = MustOpen(framer.OpenService(ctx, framer.ServiceConfig{
		DB:           node.DB,
		Framer:       node.Framer,
		Channel:      channelSvc,
		Calculation:  calcSvc,
		ChannelGraph: channelGraph,
	}))
	secrets := secrettestutil.OpenService(ctx, node.DB)
	certs := MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
		DB:      node.DB,
		Secret:  secrets,
		Status:  statusSvc,
		Rack:    coreRack,
		HostKey: 1,
	}))
	brokers = MustOpen(broker.OpenService(ctx, broker.ServiceConfig{
		DB:          node.DB,
		Status:      statusSvc,
		Secret:      secrets,
		Certificate: certs,
		Rack:        rackService,
	}))
	for _, key := range []string{routingKey1, routingKey2} {
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Key: uuid.MustParse(key), Name: key},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return secrets.NewWriter(tx).Create(ctx, &s, []byte(key))
		})).To(Succeed())
	}
	pd := MustOpen(pagerduty.OpenService(ctx, pagerduty.ServiceConfig{
		DB:     node.DB,
		Secret: secrets,
		Rack:   secrettestutil.CoreRack,
	}))
	watched := MustOpen(taskconfig.OpenService(
		ctx,
		taskconfig.ServiceConfig[kafka.WriteConfig, *kafka.WriteConfig]{
			DB:          node.DB,
			Type:        watchedType,
			Ladder:      kafkaversions.WriteConfigLadder,
			SetEntryKey: (*kafka.WriteConfig).SetKey,
			PatchEntry:  (*kafka.WriteConfig).Patch,
			HashEntry:   (*kafka.WriteConfig).HashContent,
			References: []gorp.Reference[uuid.UUID, *kafka.WriteConfig]{
				gorp.NewKeyReference(
					gorp.KeyReferenceConfig[uuid.UUID, *kafka.WriteConfig, string]{
						Name:     "device",
						Table:    "status",
						OnDelete: gorp.Restrict,
						Kind:     gorp.Use,
						Targets: func(c *kafka.WriteConfig) []string {
							return []string{c.Device.String()}
						},
					},
				),
			},
			HashedTables: []string{"status"},
			HashReferences: func(
				ctx context.Context,
				snap gorp.Snapshot,
				c *kafka.WriteConfig,
				h *content.Hash,
			) error {
				var st status.Status[any]
				if err := statusSvc.NewRetrieve[any]().
					Where(status.MatchKeys[any](c.Device.String())).
					Entry(&st).
					Exec(ctx, snap); err != nil {
					return err
				}
				h.String(st.Message)
				return nil
			},
		},
	))
	configs := MustSucceed(taskconfig.NewRegistry(
		append(pd.Stores(), taskconfig.Store(watched))...,
	))
	taskService = MustOpen(task.OpenService(ctx, task.ServiceConfig{
		DB:      node.DB,
		Rack:    rackService,
		Status:  statusSvc,
		Channel: channelSvc,
		ImEx:    imex.NewService(),
		Configs: configs,
	}))
})

// createTask stores t so that it can own a status. It skips task.Writer, which writes
// a status of its own, so a spec sees only the statuses the code under test writes.
func createTask(ctx context.Context, t task.Task) {
	GinkgoHelper()
	Expect(gorp.NewCreate[task.Key, *task.Task]().Entry(&t).Exec(ctx, db)).
		To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return taskService.NewWriter(tx).Delete(ctx, t.Key, true)
		})).To(Succeed())
	})
}

// retrieveStatus returns the status that owner holds, or the zero status when it holds
// none.
func retrieveStatus[D any](ctx context.Context, owner resource.ID) status.Status[D] {
	GinkgoHelper()
	var stat status.Status[D]
	Expect(errors.Skip(
		statusSvc.NewRetrieve[D]().
			Where(status.MatchOwners[D](owner)).
			Entry(&stat).
			Exec(ctx, db),
		query.ErrNotFound,
	)).To(Succeed())
	return stat
}

// mockFactory is a test implementation of driver.Factory.
type mockFactory struct {
	configureFunc func(context.Context, task.Task) (driver.Task, error)
	name          string
	// initialTasks are the tasks returned by InitialTasks.
	initialTasks []task.Task
	// cmdKey records the cmdKey passed to ConfigureTask per task.
	cmdKey sync.Map
}

func (f *mockFactory) ConfigureTask(
	ctx context.Context,
	t task.Task,
	cmdKey string,
) (driver.Task, error) {
	GinkgoHelper()
	f.cmdKey.Store(t.Key, cmdKey)
	if f.configureFunc == nil {
		return nil, driver.ErrTaskNotHandled
	}
	tsk, err := f.configureFunc(ctx, t)
	// Real factories answer their own failures. Mirror that so specs exercise the
	// acknowledgment contract in driver.Factory.
	if err != nil {
		if !errors.Is(err, driver.ErrTaskNotHandled) {
			writeConfigFailure(ctx, t, cmdKey, err)
		}
		return nil, err
	}
	return tsk, nil
}

// writeConfigFailure writes the status a factory owes for a failed configure.
func writeConfigFailure(ctx context.Context, t task.Task, cmdKey string, err error) {
	// A configure that ran out of time can't write anything, and nothing is left
	// waiting on it.
	if ctx.Err() != nil {
		return
	}
	driver.ConfigReporter{DB: db, Status: statusSvc}.Report(ctx, t, cmdKey, err)
}

func (f *mockFactory) InitialTasks() []task.Task { return f.initialTasks }

func (f *mockFactory) Name() string { return f.name }

// mockTask is a test implementation of driver.Task.
type mockTask struct {
	execFunc func(context.Context, task.Command) error
	runFunc  func(context.Context) error
	stopFunc func(context.Context) error
	key      task.Key
}

func (t *mockTask) Exec(ctx context.Context, cmd task.Command) error {
	if t.execFunc != nil {
		return t.execFunc(ctx, cmd)
	}
	return nil
}

func (t *mockTask) Run(ctx context.Context) error {
	if t.runFunc != nil {
		return t.runFunc(ctx)
	}
	return nil
}

func (t *mockTask) Stop(ctx context.Context) error {
	if t.stopFunc != nil {
		return t.stopFunc(ctx)
	}
	return nil
}

var testSubject = control.Subject{Name: "test_writer"}
