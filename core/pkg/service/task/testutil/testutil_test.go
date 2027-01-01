// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kafkaversions "github.com/synnaxlabs/synnax/pkg/service/kafka/versions"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

// openTargets opens the device and status services on a fresh DB and returns them,
// with the embedded rack and the Targets that create through them.
func openTargets(ctx SpecContext) (
	*gorp.DB,
	*device.Service,
	*status.Service,
	rack.Key,
	*tasktestutil.Targets,
) {
	GinkgoHelper()
	db := DeferClose(gorp.Wrap(memkv.New()))
	StartRun(db.Run)
	statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	roles := MustOpen(role.OpenService(ctx, role.ServiceConfig{
		DB: db,
	}))
	racks := MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:         db,
		HostKey:    1,
		Status:     statuses,
		DriverRole: MustSucceed(racktestutil.CreateDriverRole(ctx, db, roles)),
	}))
	devices := MustOpen(device.OpenService(ctx, device.ServiceConfig{
		DB:     db,
		Status: statuses,
	}))
	return db, devices, statuses, racks.EmbeddedKey, tasktestutil.NewTargets(
		tasktestutil.TargetsConfig{
			DB:     db,
			Device: devices,
			Status: statuses,
			Rack:   racks.EmbeddedKey,
		},
	)
}

var _ = Describe("Tasks", func() {
	var (
		db     *gorp.DB
		svc    *arctask.Service
		tasks  *tasktestutil.Tasks
		arcKey arc.Key
	)
	createArc := func(ctx SpecContext) arc.Key {
		GinkgoHelper()
		a := arc.Arc{
			Variant: arc.AutomationArc{Base: arc.Base{
				Key:    uuid.New(),
				Name:   "arc",
				Source: arc.Source{Variant: arc.TextSource{}},
			}},
		}
		Expect(gorp.NewCreate[arc.Key, *arc.Arc]().Entry(&a).Exec(ctx, db)).
			To(Succeed())
		return a.Base().Key
	}
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
		MustOpen(arc.OpenTable(ctx, arc.TableConfig{DB: db, Status: statuses}))
		arcKey = createArc(ctx)
		svc = MustOpen(arctask.OpenService(ctx, arctask.ServiceConfig{DB: db}))
		tasks = MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:        db,
			Status:    statuses,
			Stores:    svc.Stores(),
			MatchArcs: svc.MatchArcs,
		}))
	})

	It("Should create a task whose config lives in the store", func(ctx SpecContext) {
		key := MustSucceed(tasks.Create(ctx, svc.Config, msgpack.EncodedJSON{
			"arc_key": arcKey.String(),
		}))
		data := MustSucceed(svc.Config.Read(ctx, db, key))
		Expect(data["arc_key"]).To(Equal(arcKey.String()))
		Expect(data["performance"]).To(Equal("auto"))
	})

	It("Should give each task a name of its own", func(ctx SpecContext) {
		names := make(set.Set[string])
		for range 2 {
			key := MustSucceed(tasks.Create(ctx, svc.Config, msgpack.EncodedJSON{
				"arc_key": arcKey.String(),
			}))
			names.Add(MustSucceed(tasks.Name(ctx, key)))
		}
		Expect(names).To(HaveLen(2))
		Expect(names).ToNot(ContainElement(""))
	})

	It("Should return no name for a task that does not exist", func(ctx SpecContext) {
		Expect(tasks.Name(ctx, uuid.New())).Error().To(MatchError(query.ErrNotFound))
	})

	It("Should return the error of a config the store rejects", func(ctx SpecContext) {
		Expect(tasks.Create(ctx, svc.Config, msgpack.EncodedJSON{
			"arc_key":     uuid.New().String(),
			"performance": "BOGUS",
		})).Error().To(MatchError(ContainSubstring("invalid performance: BOGUS")))
	})

	It("Should filter the tasks by Arc", func(ctx SpecContext) {
		create := func(a arc.Key) task.Key {
			GinkgoHelper()
			return MustSucceed(tasks.Create(ctx, svc.Config, msgpack.EncodedJSON{
				"arc_key": a.String(),
			}))
		}
		first, second := create(arcKey), create(arcKey)
		create(createArc(ctx))
		var matched []task.Task
		Expect(tasks.NewRetrieve().
			Where(task.MatchArcs(arcKey)).
			Entries(&matched).
			Exec(ctx, db)).To(Succeed())
		Expect(lo.Map(matched, func(t task.Task, _ int) task.Key { return t.Key })).
			To(ConsistOf(first, second))
	})
})

var _ = Describe("CreateDevice", func() {
	It("Should create a device on the configured rack", func(ctx SpecContext) {
		db, devices, _, rackKey, targets := openTargets(ctx)
		Expect(targets.CreateDevice(ctx, "dev-1")).To(Succeed())
		var d device.Device
		Expect(gorp.BindValue(
			devices.NewRetrieve().
				Where(gorp.MatchKeys[device.Key, *device.Device]("dev-1")),
			&d,
		).Exec(ctx, db)).To(Succeed())
		Expect(d.Rack).To(Equal(rackKey))
		Expect(d.Name).To(Equal("dev-1"))
	})
})

var _ = Describe("CreateStatus", func() {
	It("Should create an info status named after its key", func(ctx SpecContext) {
		db, _, statuses, _, targets := openTargets(ctx)
		Expect(targets.CreateStatus(ctx, "status-1")).To(Succeed())
		var s status.Status[any]
		Expect(statuses.NewRetrieve[any]().
			Where(status.MatchKeys[any]("status-1")).
			Entry(&s).
			Exec(ctx, db)).To(Succeed())
		Expect(s.Name).To(Equal("status-1"))
		Expect(s.Variant).To(Equal(status.VariantInfo))
	})
})

var _ = Describe("ExpectRateBounded", func() {
	var db *gorp.DB
	BeforeEach(func() {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
	})
	openScan := func(
		ctx SpecContext,
		rates func(*kafka.ScanConfig) []*telem.Rate,
	) *config.Service[kafka.ScanConfig, *kafka.ScanConfig] {
		GinkgoHelper()
		return MustOpen(config.OpenService(
			ctx,
			config.ServiceConfig[kafka.ScanConfig, *kafka.ScanConfig]{
				DB:            db,
				Type:          kafka.ScanTaskType,
				Ladder:        kafkaversions.ScanConfigLadder,
				SetEntryKey:   (*kafka.ScanConfig).SetKey,
				PatchEntry:    (*kafka.ScanConfig).Patch,
				HashEntry:     (*kafka.ScanConfig).HashContent,
				ValidateEntry: (*kafka.ScanConfig).Validate,
				Rates:         rates,
			},
		))
	}

	It("Should pass for a store that bounds its rate", func(ctx SpecContext) {
		tasktestutil.ExpectRateBounded(ctx, db, openScan(
			ctx,
			func(c *kafka.ScanConfig) []*telem.Rate { return []*telem.Rate{&c.Rate} },
		))
	})

	It("Should fail for a store that does not lower an older rate", func(
		ctx SpecContext,
	) {
		store := openScan(ctx, nil)
		Expect(InterceptGomegaFailures(func() {
			tasktestutil.ExpectRateBounded(ctx, db, store)
		})).To(ConsistOf(ContainSubstring("to be ==\n    <float64>: 1e+09")))
	})
})
