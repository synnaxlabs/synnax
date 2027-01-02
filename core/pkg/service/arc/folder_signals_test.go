// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"context"
	"encoding/json"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/x/confluence"
	"github.com/synnaxlabs/x/patch"
	telemtestutil "github.com/synnaxlabs/x/telem/testutil"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Folder signals", Ordered, func() {
	type batch = actions.Scoped[folder.Key, folder.Action]
	var (
		env       *svctestutil.Signals
		svc       *arc.Service
		projects  *project.Service
		root      folder.Key
		responses confluence.Outlet[framer.StreamerResponse]
	)
	BeforeAll(func(ctx SpecContext) {
		ShouldNotLeakGoroutines()
		env = svctestutil.OpenSignals(ctx)
		projects = MustOpen(project.OpenService(ctx, project.ServiceConfig{
			DB: env.Node.DB,
		}))
		imexSvc := imex.NewService()
		table := MustOpen(arc.OpenTable(ctx, arc.TableConfig{
			DB:     env.Node.DB,
			Status: env.Status,
		}))
		arcTasks := MustOpen(arctask.OpenService(ctx, arctask.ServiceConfig{
			DB: env.Node.DB,
		}))
		tasks := MustOpen(task.OpenService(ctx, task.ServiceConfig{
			DB:           env.Node.DB,
			Rack:         env.Rack,
			Status:       env.Status,
			ImEx:         imexSvc,
			Configs:      MustSucceed(taskconfig.NewRegistry(arcTasks.Stores()...)),
			ImExExcluded: []string{arctask.Type},
		}))
		svc = MustOpen(arc.OpenService(ctx, arc.ServiceConfig{
			DB:          env.Node.DB,
			Table:       table,
			Channel:     env.Channel,
			Group:       env.Group,
			Task:        tasks,
			MatchTasks:  arcTasks.MatchArcs,
			Status:      env.Status,
			Calculation: env.Calculation,
			ImEx:        imexSvc,
			Signals:     env.Provider,
		}))
		var r folder.Folder
		Expect(svc.NewFolderRetrieve().
			Where(folder.MatchNested(false)).
			Entry(&r).
			Exec(ctx, env.Node.DB)).To(Succeed())
		root = r.Key
		env.Run()
	})
	// stream streams the folder actions until the spec ends. A streamer stops with the
	// context that opens it, so each spec opens its own.
	stream := func(ctx context.Context) {
		GinkgoHelper()
		responses = env.OpenStreamer(ctx, folder.ActionChannelName)
	}
	write := func(ctx context.Context, fn func(arc.Writer) error) {
		GinkgoHelper()
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return fn(svc.NewWriter(tx).WithDispatchKey("dk"))
		})).To(Succeed())
	}
	// receive returns the batches of the next commit.
	receive := func() []batch {
		GinkgoHelper()
		var res framer.StreamerResponse
		Eventually(responses.Outlet(), 5*time.Second).Should(Receive(&res))
		var batches []batch
		for sample := range telemtestutil.SeriesAt(res.Frame, 0).Samples() {
			var b batch
			Expect(json.Unmarshal(sample, &b)).To(Succeed())
			batches = append(batches, b)
		}
		return batches
	}
	create := func(
		ctx context.Context,
		name string,
		parent folder.Key,
	) (folder.Folder, []batch) {
		GinkgoHelper()
		d := folder.Folder{Name: name}
		write(ctx, func(w arc.Writer) error { return w.CreateFolder(ctx, &d, parent) })
		return d, receive()
	}
	set := func(path string, value any) folder.Action {
		return folder.NewSetAction(
			folder.SetPayload{Path: []string{path}, Value: value},
		)
	}
	// received returns the set of path to value as JSON decodes it.
	received := func(path string, value any) folder.Action {
		a := set(path, value)
		a.Set.Guards = []patch.Guard{}
		return a
	}

	It("Should send a create with its dispatch key", func(ctx SpecContext) {
		stream(ctx)
		d, batches := create(ctx, "created", root)
		Expect(batches).To(HaveLen(1))
		Expect(batches[0].Key).To(Equal(d.Key))
		Expect(batches[0].DispatchKey).To(Equal("dk"))
		Expect(batches[0].Actions).To(Equal([]folder.Action{
			folder.NewCreateAction(folder.CreatePayload{Folder: d}),
		}))
	})

	It("Should send the set that a rename or a move applies", func(ctx SpecContext) {
		stream(ctx)
		to, _ := create(ctx, "destination", root)
		d, _ := create(ctx, "lib", root)
		write(ctx, func(w arc.Writer) error {
			return renameFolder(ctx, w, d.Key, "core")
		})
		batches := receive()
		Expect(batches).To(HaveLen(2))
		Expect(batches[0].Key).To(Equal(d.Key))
		Expect(batches[0].DispatchKey).To(Equal("dk"))
		Expect(batches[0].Actions).To(Equal([]folder.Action{received("name", "core")}))
		Expect(batches[1].Key).To(Equal(d.Key))
		Expect(batches[1].DispatchKey).To(BeEmpty())
		Expect(batches[1].Actions).
			To(Equal([]folder.Action{received("handle", "core")}))
		write(ctx, func(w arc.Writer) error {
			return w.Move(ctx, root, to.Key, d.ResourceID())
		})
		batches = receive()
		Expect(batches).To(HaveLen(1))
		Expect(batches[0].Key).To(Equal(d.Key))
		Expect(batches[0].Actions).
			To(Equal([]folder.Action{received("parent", to.Key.String())}))
	})

	It("Should send the new project of a folder and of each folder in it", func(
		ctx SpecContext,
	) {
		stream(ctx)
		p := project.Project{Name: "stand_3"}
		Expect(env.Node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return projects.NewWriter(tx).Create(ctx, &p)
		})).To(Succeed())
		parent, _ := create(ctx, "interlocks", root)
		child, _ := create(ctx, "valves", parent.Key)
		write(ctx, func(w arc.Writer) error {
			return w.ApplyFolder(ctx, parent.Key, set("project", p.Key))
		})
		batches := receive()
		Expect(batches).To(HaveLen(2))
		Expect(batches[0].Key).To(Equal(parent.Key))
		Expect(batches[0].DispatchKey).To(Equal("dk"))
		Expect(batches[1].Key).To(Equal(child.Key))
		Expect(batches[1].DispatchKey).To(BeEmpty())
		Expect(batches[1].Actions).
			To(Equal([]folder.Action{received("project", p.Key.String())}))
	})
})
