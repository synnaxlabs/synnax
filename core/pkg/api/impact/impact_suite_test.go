// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package impact_test

import (
	"context"
	"encoding/json/v2"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/gorp"
	apiauth "github.com/synnaxlabs/synnax/pkg/api/auth"
	"github.com/synnaxlabs/synnax/pkg/api/bind"
	apiimpact "github.com/synnaxlabs/synnax/pkg/api/impact"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// openLayer opens a service layer on a new node, and returns it with the DB of the
// node.
func openLayer(ctx SpecContext) (*service.Layer, *gorp.DB) {
	GinkgoHelper()
	node := testutil.NewNode(ctx)
	return MustOpenContext(svclayer.Open(ctx, node)), node.DB
}

// createProject creates a project named name.
func createProject(
	ctx SpecContext,
	db *gorp.DB,
	layer *service.Layer,
	name string,
) project.Project {
	GinkgoHelper()
	proj := project.Project{Name: name}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.Project.NewWriter(tx).Create(ctx, &proj)
	})).To(Succeed())
	return proj
}

// openRoutes opens the impact API on layer, and a binder that checks access through
// the RBAC and task holders of layer.
func openRoutes(db *gorp.DB, layer *service.Layer) (*apiimpact.Service, *bind.Service) {
	GinkgoHelper()
	svc := MustSucceed(apiimpact.NewService(apiimpact.ServiceConfig{
		RBAC:     layer.RBAC,
		Impact:   layer.Impact,
		Tree:     layer.Tree,
		Channel:  layer.Channel,
		Resource: layer.Resource,
		ImEx:     layer.ImEx,
		Applier:  layer.Applier,
		GitUnit:  layer.GitUnit,
	}))
	binder := MustSucceed(bind.NewService(bind.ServiceConfig{
		IdempotencySecret: []byte("secret"),
		Holders:           layer.TaskHolders,
		DB:                db,
		RBAC:              layer.RBAC,
		Held:              apiauth.HeldTables(),
		Mirrors:           channel.MirrorTables(),
	}))
	return svc, binder
}

// planOf returns a handler that answers as h does, with the plan of the delete that
// the response of h carries.
func planOf[RQ freighter.Payload](
	h freighter.UnaryHandler[RQ, apiimpact.Response],
) freighter.UnaryHandler[RQ, impact.Plan] {
	return func(ctx context.Context, req RQ) (impact.Plan, error) {
		GinkgoHelper()
		res, err := h(ctx, req)
		if err != nil {
			return impact.Plan{}, err
		}
		deleted, ok := res.Variant.(apiimpact.DeleteResponse)
		Expect(ok).To(BeTrue())
		return deleted.Plan, nil
	}
}

// folderPlanOf returns a handler that answers as h does, with the plan of the folder
// delete or ungroup that the response of h carries.
func folderPlanOf[RQ freighter.Payload](
	h freighter.UnaryHandler[RQ, apiimpact.Response],
) freighter.UnaryHandler[RQ, impact.Plan] {
	return func(ctx context.Context, req RQ) (impact.Plan, error) {
		GinkgoHelper()
		res, err := h(ctx, req)
		if err != nil {
			return impact.Plan{}, err
		}
		if ungrouped, ok := res.Variant.(apiimpact.UngroupGroupsResponse); ok {
			return ungrouped.Plan, nil
		}
		deleted, ok := res.Variant.(apiimpact.DeleteGroupsResponse)
		Expect(ok).To(BeTrue())
		return deleted.Plan, nil
	}
}

// movePlanOf returns a handler that answers as h does, with the plan of the channel
// move that the response of h carries.
func movePlanOf[RQ freighter.Payload](
	h freighter.UnaryHandler[RQ, apiimpact.Response],
) freighter.UnaryHandler[RQ, impact.Plan] {
	return func(ctx context.Context, req RQ) (impact.Plan, error) {
		GinkgoHelper()
		res, err := h(ctx, req)
		if err != nil {
			return impact.Plan{}, err
		}
		moved, ok := res.Variant.(apiimpact.MoveChannelsResponse)
		Expect(ok).To(BeTrue())
		return moved.Plan, nil
	}
}

// deleteOf returns a change that deletes ch.
func deleteOf(ch channel.Channel) apiimpact.Change {
	return apiimpact.Change{Variant: apiimpact.DeleteChange{
		Records: []resource.ID{channel.ResourceID(ch.Key())},
	}}
}

// moveTo returns a change that moves live into the folder g.
func moveTo(g group.Group, live channel.Channel) apiimpact.Change {
	return apiimpact.Change{Variant: apiimpact.MoveChannelsChange{
		Channels: []channel.Key{live.Key()},
		Group:    &g.Key,
	}}
}

// refused matches the denial of a record that the subject cannot retrieve, which holds
// none of hidden.
func refused(hidden ...string) types.GomegaMatcher {
	matchers := make([]types.GomegaMatcher, 0, 2+len(hidden))
	matchers = append(
		matchers,
		MatchError(access.ErrDenied),
		MatchError(ContainSubstring("a record that it cannot retrieve")),
	)
	for _, h := range hidden {
		matchers = append(matchers, Not(MatchError(ContainSubstring(h))))
	}
	return SatisfyAll(matchers...)
}

// createRunningTask creates a Modbus read task that reads ch and reports that it runs,
// on a new rack, because the rack monitor marks the tasks of a silent rack as not
// running.
func createRunningTask(
	ctx context.Context,
	db *gorp.DB,
	layer *service.Layer,
	ch channel.Key,
) task.Task {
	GinkgoHelper()
	r := rack.Rack{Name: "Driver"}
	dev := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := layer.Rack.NewWriter(tx).Create(ctx, &r); err != nil {
			return err
		}
		return layer.Modbus.Servers.NewWriter(tx).Create(ctx, &dev)
	})).To(Succeed())
	t := modbustestutil.NewReadTask(dev.Key, ch)
	t.Rack = new(r.Key)
	t.Status = &task.Status{
		Variant: status.VariantSuccess,
		Message: "Task is running",
		Time:    telem.Now(),
		Details: task.StatusDetails{Running: true},
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.Task.NewWriter(tx).Create(ctx, &t)
	})).To(Succeed())
	return t
}

// reportStopped writes the status that t writes when it stops.
func reportStopped(
	ctx context.Context,
	db *gorp.DB,
	layer *service.Layer,
	t task.Task,
) {
	GinkgoHelper()
	stat := task.Status{
		Owner:   new(t.ResourceID()),
		Variant: status.VariantSuccess,
		Message: "Stopped task",
		Time:    telem.Now(),
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.Status.NewWriter(tx).Set(ctx, &stat)
	})).To(Succeed())
}

func taskExists(
	ctx context.Context,
	db *gorp.DB,
	layer *service.Layer,
	key task.Key,
) bool {
	GinkgoHelper()
	return MustSucceed(layer.Task.NewRetrieve().
		Where(task.MatchKeys(key)).
		Exists(ctx, db))
}

// expectStop expects a stop command for t while t still exists, then runs then. The
// returned channel closes once it has.
func expectStop(
	ctx context.Context,
	db *gorp.DB,
	layer *service.Layer,
	t task.Task,
	then func(),
) <-chan struct{} {
	GinkgoHelper()
	commands := streamCommands(ctx, layer)
	driver := make(chan struct{})
	go func() {
		defer GinkgoRecover()
		defer close(driver)
		var cmd task.Command
		Eventually(commands).Should(Receive(&cmd))
		Expect(cmd.Task).To(Equal(t.Key))
		Expect(cmd.Type).To(Equal("stop"))
		Expect(taskExists(ctx, db, layer, t.Key)).To(BeTrue())
		then()
	}()
	return driver
}

// streamCommands sends each command written to the task command channel of layer on
// the returned channel. It returns once the stream is live.
func streamCommands(ctx context.Context, layer *service.Layer) <-chan task.Command {
	GinkgoHelper()
	streamer := MustSucceed(layer.Framer.NewStreamer(ctx, framer.StreamerConfig{
		Keys:        channel.Keys{layer.Task.CommandChannelKey()},
		SendOpenAck: true,
	}))
	requests, responses := confluencetestutil.Attach(streamer, 2)
	sCtx, cancel := signal.Isolated()
	shutdown := signal.NewHardShutdown(sCtx, cancel)
	streamer.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	Eventually(responses.Outlet()).Should(Receive())
	commands := make(chan task.Command, 16)
	done := make(chan struct{})
	go func() {
		defer GinkgoRecover()
		defer close(done)
		for res := range responses.Outlet() {
			for series := range res.Frame.Series() {
				for sample := range series.Samples() {
					var cmd task.Command
					Expect(json.Unmarshal(sample, &cmd)).To(Succeed())
					commands <- cmd
				}
			}
		}
	}()
	DeferCleanup(func() {
		requests.Close()
		Eventually(done).Should(BeClosed())
		Expect(shutdown.Close()).To(Succeed())
	})
	return commands
}

var _ = ShouldNotLeakGoroutinesPerSpec()

func TestImpact(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "API Impact Suite", SuiteConfig())
}
