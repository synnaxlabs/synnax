// Copyright 2026 Synnax Labs, Inc.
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
	"testing"
	"time"
	"unicode/utf8"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	arclang "github.com/synnaxlabs/arc"
	"github.com/synnaxlabs/arc/graph"
	"github.com/synnaxlabs/arc/ir"
	"github.com/synnaxlabs/arc/symbol"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/folder"
	arctask "github.com/synnaxlabs/synnax/pkg/service/arc/task"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	taskconfig "github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/crdt"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
)

func TestArc(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Service Arc Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var (
	db         *gorp.DB
	svc        *arc.Service
	groupSvc   *group.Service
	channelSvc *channel.Service
	taskSvc    *task.Service
	arcTaskSvc *arctask.Service
	statusSvc  *status.Service
	framerSvc  *framer.Service
	rackSvc    *rack.Service
	testRack   *rack.Rack
	imexSvc    *imex.Service
	arcTable   *arc.Table
	clock      *timetestutil.Clock
	// moves and importRetired are the ImportOptions.Move and the ImportRetired of the
	// suite. Nil means none.
	moves         gorp.MoveFunc
	importRetired func(arc.Arc) (arc.RetiredIndexes, error)
	// calculationSvc stores the calculations of the suite.
	calculationSvc *calculation.Service
	projectSvc     *project.Service
)

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node := testutil.NewNode(ctx)
	clock = timetestutil.NewClock(time.Now())
	db = node.DB
	framerSvc = node.Framer
	groupSvc = MustOpen(
		group.OpenService(
			ctx,
			group.ServiceConfig{DB: db, NameRules: channeltestutil.NameRules()},
		),
	)
	MustOpen(label.OpenService(ctx, label.ServiceConfig{
		DB: db,
	}))
	projectSvc = MustOpen(project.OpenService(ctx, project.ServiceConfig{DB: db}))
	statusSvc = MustOpen(status.OpenService(ctx, status.ServiceConfig{
		DB: db,
	}))
	channelSvc = channeltestutil.OpenService(ctx, node, statusSvc, groupSvc)
	calculationSvc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      db,
		Channel: channelSvc,
	}))
	roleSvc := MustOpen(role.OpenService(ctx, role.ServiceConfig{
		DB: db,
	}))
	rackSvc = MustOpen(rack.OpenService(ctx, rack.ServiceConfig{
		DB:                  db,
		HostKey:             1,
		Status:              statusSvc,
		HealthCheckInterval: 10 * telem.Millisecond,
		DriverRole: MustSucceed(
			racktestutil.CreateDriverRole(ctx, db, roleSvc),
		),
	}))
	imexSvc = imex.NewService(imex.ServiceConfig{
		Moves: func(imex.Envelope, imex.ImportOptions) gorp.MoveFunc { return moves },
	})
	arcTable = MustOpen(arc.OpenTable(ctx, arc.TableConfig{DB: db, Status: statusSvc}))
	arcTaskSvc = MustOpen(arctask.OpenService(ctx, arctask.ServiceConfig{
		DB: db,
	}))
	configs := MustSucceed(taskconfig.NewRegistry(arcTaskSvc.Stores()...))
	taskSvc = MustOpen(task.OpenService(ctx, task.ServiceConfig{
		DB:           db,
		Rack:         rackSvc,
		Status:       statusSvc,
		ImEx:         imexSvc,
		Configs:      configs,
		ImExExcluded: []string{arctask.Type},
	}))
	testRack = &rack.Rack{Name: "Test Rack"}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return rackSvc.NewWriter(tx).Create(ctx, testRack)
	})).To(Succeed())
	svc = MustOpen(arc.OpenService(ctx, arc.ServiceConfig{
		DB:          db,
		Table:       arcTable,
		Channel:     channelSvc,
		Group:       groupSvc,
		Task:        taskSvc,
		MatchTasks:  arcTaskSvc.MatchArcs,
		Status:      statusSvc,
		Calculation: calculationSvc,
		ImEx:        imexSvc,
		ImportRetired: func(
			_ context.Context,
			_ gorp.Tx,
			a arc.Arc,
			_ imex.ImportOptions,
		) (arc.RetiredIndexes, error) {
			if importRetired == nil {
				return arc.RetiredIndexes{}, nil
			}
			return importRetired(a)
		},
		TextSweepQuiescence: 5 * telem.Second,
		TextSweepThreshold:  1,
		TaskSyncDebounce:    5 * telem.Millisecond,
		Now: func() telem.TimeStamp {
			return telem.NewTimeStamp(clock.Now())
		},
	}))
	StartRun(svc.Run)
})

// renameFolder gives the folder with key the given name.
func renameFolder(
	ctx context.Context,
	w arc.Writer,
	key folder.Key,
	name string,
) error {
	return w.ApplyFolder(ctx, key, folder.NewSetAction(
		folder.SetPayload{Path: []string{"name"}, Value: name},
	))
}

// rootFolder returns the folder that holds every Arc.
func rootFolder(ctx SpecContext, tx gorp.Tx) folder.Folder {
	GinkgoHelper()
	var root folder.Folder
	Expect(svc.NewFolderRetrieve().
		Where(folder.MatchNested(false)).
		Entry(&root).
		Exec(ctx, tx)).To(Succeed())
	return root
}

// newAutomation returns an automation that holds b.
func newAutomation(b arc.Base) arc.Arc {
	return arc.Arc{Variant: arc.AutomationArc{Base: b}}
}

// newModule returns a module that holds b.
func newModule(b arc.Base) arc.Arc { return arc.Arc{Variant: arc.ModuleArc{Base: b}} }

// readAll is an LSP access read that lets the subject retrieve every record.
func readAll(context.Context) (func(resource.ID) bool, error) {
	return func(resource.ID) bool { return true }, nil
}

// noRename is an LSP rename for specs that never rename. It returns an error.
func noRename(context.Context, channel.Key, string) error {
	return errors.New("unexpected rename")
}

// lspConfig lets the LSP subject retrieve every record and rejects every rename.
var lspConfig = arc.LSPConfig{Allowed: readAll, Rename: noRename}

// newArc returns an Arc of type t that holds b.
func newArc(t arc.Type, b arc.Base) arc.Arc {
	if t == arc.TypeModule {
		return newModule(b)
	}
	return newAutomation(b)
}

// textOf returns the text of the text-mode Arc b, failing the spec otherwise.
func textOf(b arc.Base) text.Text {
	GinkgoHelper()
	src, ok := b.Source.Variant.(arc.TextSource)
	Expect(ok).To(BeTrue(), "expected a text source, got %T", b.Source.Variant)
	return src.Text
}

// graphOf returns the graph of the graph-mode Arc b, failing the spec otherwise.
func graphOf(b arc.Base) graph.Graph {
	GinkgoHelper()
	src, ok := b.Source.Variant.(arc.GraphSource)
	Expect(ok).To(BeTrue(), "expected a graph source, got %T", b.Source.Variant)
	return src.Graph
}

// dispatch runs Writer.Apply in a transaction of its own.
func dispatch(
	ctx context.Context,
	key arc.Key,
	dispatchKey string,
	acts []arc.Action,
) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).WithDispatchKey(dispatchKey).Apply(ctx, key, acts...)
	})
}

// replaceText replaces the text of the Arc b by raw, as the CRDT replica editor, and
// dispatches the edit under dispatchKey in a transaction of its own.
func replaceText(
	ctx context.Context,
	b arc.Base,
	editor uint32,
	dispatchKey string,
	raw string,
) {
	GinkgoHelper()
	doc := textOf(b).Doc
	client := crdt.New(editor)
	client.Load(doc.Inserts, doc.Deletes)
	deletes := client.Delete(0, utf8.RuneCountInString(client.String()))
	inserts := client.Insert(0, raw)
	acts := make([]arc.Action, 0, len(deletes)+len(inserts))
	for _, op := range deletes {
		acts = append(acts, arc.NewDeleteCharAction(arc.DeleteCharPayload{ID: op.ID}))
	}
	for _, op := range inserts {
		acts = append(acts, arc.NewInsertCharAction(arc.InsertCharPayload{
			ID: op.ID, Origin: op.Origin, Side: op.Side, Char: op.Char,
		}))
	}
	Expect(dispatch(ctx, b.Key, dispatchKey, acts)).To(Succeed())
}

// createScoped creates a in a transaction of its own and returns its key. The Arc is
// deleted when the spec ends.
func createScoped(ctx context.Context, a *arc.Arc) arc.Key {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return svc.NewWriter(tx).Create(ctx, a)
	})).To(Succeed())
	key := a.Base().Key
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	})
	return key
}

// createChannels creates chs in a transaction of their own. The channels are deleted
// when the spec ends.
func createChannels(ctx context.Context, chs []channel.Channel) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		w := channelSvc.NewWriter(tx)
		for i := range chs {
			if err := w.Create(ctx, &chs[i]); err != nil {
				return err
			}
		}
		return nil
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := channelSvc.NewWriter(tx)
			for _, k := range channel.KeysFromChannels(chs) {
				if err := w.Delete(ctx, k, false); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
	})
}

// pipeBase returns a graph-mode Arc named name whose flow writes each sample of source
// to sink.
func pipeBase(name string, source, sink channel.Key) arc.Base {
	return arc.Base{
		Name: name,
		Source: arc.Source{Variant: arc.GraphSource{Graph: graph.Graph{
			Nodes: graph.Nodes{{Key: "source"}, {Key: "sink"}},
			Edges: graph.Edges{{
				Key:    "edge",
				Source: ir.Handle{Node: "source", Param: ir.DefaultOutputParam},
				Target: ir.Handle{Node: "sink", Param: ir.DefaultInputParam},
			}},
			Inputs: map[string]msgpack.EncodedJSON{
				"source": {"type": "on", "channel": float64(source)},
				"sink":   {"type": "write", "channel": float64(sink)},
			},
		}}},
	}
}

// write runs fn with a writer of the Arc service in a transaction of db.
func write(ctx context.Context, fn func(arc.Writer) error) error {
	return db.WithTx(ctx, func(tx gorp.Tx) error { return fn(svc.NewWriter(tx)) })
}

// deploy binds the Arc with key to a task on the test rack and takes its program as the
// embedded Driver's configure does.
func deploy(ctx SpecContext, key arc.Key) task.Key {
	GinkgoHelper()
	var tsk *task.Task
	Expect(write(ctx, func(w arc.Writer) (err error) {
		tsk, err = w.UpdateTask(ctx, key, arc.TaskUpdate{Rack: new(testRack.Key)})
		return err
	})).To(Succeed())
	MustSucceed(svc.DeployProgram(ctx, key, testRack.Key))
	return tsk.Key
}

// retrieveTask retrieves the task with key from snap.
func retrieveTask(ctx SpecContext, snap gorp.Snapshot, key task.Key) task.Task {
	GinkgoHelper()
	var tsk task.Task
	Expect(taskSvc.NewRetrieve().
		Where(task.MatchKeys(key)).
		Entry(&tsk).
		Exec(ctx, snap)).To(Succeed())
	return tsk
}

// retrieveArc returns the stored Arc with key.
func retrieveArc(ctx context.Context, key arc.Key) arc.Arc {
	GinkgoHelper()
	var a arc.Arc
	Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
		To(Succeed())
	return a
}

// taskConfigHash returns a poll of the config hash of the task with key, or an empty
// string when no task has key. The task sync runs on a debouncer, so a hash assertion
// after a dispatch must poll.
func taskConfigHash(ctx SpecContext, key task.Key) func() string {
	return func() string {
		var tsk task.Task
		if err := taskSvc.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&tsk).
			Exec(ctx, db); err != nil {
			return ""
		}
		return tsk.ConfigHash
	}
}

// newChannel creates a virtual float64 channel named name.
func newChannel(ctx SpecContext, name string) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Name: name, Virtual: true, DataType: telem.Float64T}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// want returns the reads and writes lists of an Arc that reads r and writes w.
func want(r, w channel.Channel) [2][]channel.Key {
	return [2][]channel.Key{{r.Key()}, {w.Key()}}
}

// uses returns the holders of each use of ch.
func uses(ctx SpecContext, ch channel.Channel) []gorp.Target {
	GinkgoHelper()
	held := MustSucceed(channelSvc.Uses(ctx, db, []channel.Key{ch.Key()}))
	targets := make([]gorp.Target, len(held[0]))
	for i, u := range held[0] {
		targets[i] = u.Holder
	}
	return targets
}

// arcTarget returns the target of the Arc with key.
func arcTarget(key arc.Key) gorp.Target {
	return gorp.NewTarget(string(resource.TypeArc), key)
}

// deployed returns a function that reads the reads and writes of the program that the
// Arc with key last deployed.
func deployed(ctx SpecContext, key arc.Key) func() [2][]channel.Key {
	return func() [2][]channel.Key {
		rec := MustSucceed(svc.RetrieveDrift(ctx, db, key))[key]
		return [2][]channel.Key{rec.Reads, rec.Writes}
	}
}

// running returns a status that reports the task with key, read from snap, as running
// the config it holds, as the Driver does.
func running(ctx SpecContext, snap gorp.Snapshot, key task.Key) *task.Status {
	GinkgoHelper()
	return &task.Status{
		Owner:   new(task.ResourceID(key)),
		Name:    "running",
		Variant: status.VariantSuccess,
		Time:    telem.Now(),
		Details: task.StatusDetails{
			Running:    true,
			ConfigHash: retrieveTask(ctx, snap, key).ConfigHash,
		},
	}
}

// run reports the task with key as running the config it holds.
func run(ctx SpecContext, key task.Key) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return statusSvc.NewWriter(tx).Set(ctx, running(ctx, tx, key))
	})).To(Succeed())
}

// createDeleted creates a and deletes it when the spec ends.
func createDeleted(ctx SpecContext, a arc.Arc) arc.Arc {
	GinkgoHelper()
	Expect(write(ctx, func(w arc.Writer) error { return w.Create(ctx, &a) })).
		To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(write(ctx, func(w arc.Writer) error {
			return w.Delete(ctx, a.Base().Key)
		})).To(Succeed())
	})
	return a
}

// compileFunc compiles the source of an automation, as arc.ServiceConfig.Compile does.
type compileFunc = func(
	context.Context,
	arc.AutomationArc,
	*symbol.Symbol,
) (arclang.Program, error)

// openService opens a second Service over the suite's DB that compiles with compile.
func openService(ctx context.Context, compile compileFunc) *arc.Service {
	GinkgoHelper()
	s := MustOpen(arc.OpenService(ctx, arc.ServiceConfig{
		DB:               db,
		Table:            arcTable,
		Channel:          channelSvc,
		Group:            groupSvc,
		Task:             taskSvc,
		MatchTasks:       arcTaskSvc.MatchArcs,
		Status:           statusSvc,
		Calculation:      calculationSvc,
		ImEx:             imex.NewService(),
		TaskSyncDebounce: 5 * telem.Millisecond,
		Compile:          compile,
	}))
	StartRun(s.Run)
	return s
}

// compileThen compiles the text or graph of an automation, as the Service does by
// default, and then calls after.
func compileThen(after func(ctx context.Context, a arc.AutomationArc)) compileFunc {
	return func(
		ctx context.Context,
		a arc.AutomationArc,
		root *symbol.Symbol,
	) (arclang.Program, error) {
		var (
			prog arclang.Program
			err  error
		)
		switch src := a.Source.Variant.(type) {
		case arc.TextSource:
			prog, err = arclang.CompileText(ctx, src.Text.Materialize(), root)
		case arc.GraphSource:
			prog, err = arclang.CompileGraph(ctx, src.Graph, root)
		}
		after(ctx, a)
		return prog, err
	}
}
