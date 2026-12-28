// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package configuration_test

import (
	"context"
	"net/http"
	"time"
	"uuid"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/commit"
	"github.com/synnaxlabs/synnax/pkg/service/git"
	"github.com/synnaxlabs/synnax/pkg/service/git/remote/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex/session"
	"github.com/synnaxlabs/synnax/pkg/service/log"
	"github.com/synnaxlabs/synnax/pkg/service/pagerduty"
	"github.com/synnaxlabs/synnax/pkg/service/project"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/ranger/configuration"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/defaults"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	timetestutil "github.com/synnaxlabs/x/time/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// steppingClock moves by a second before each read.
type steppingClock struct{ *timetestutil.Clock }

func (c steppingClock) Now() time.Time {
	c.Advance(time.Second)
	return c.Clock.Now()
}

func changedSinceDeploy(p *project.Key, tasks ...task.Key) ranger.AttachWarning {
	return ranger.AttachWarning{
		Variant: ranger.ChangedSinceDeployAttachWarning{Project: p, Tasks: tasks},
	}
}

func write(ctx context.Context, f func(gorp.Tx) error) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, f)).To(Succeed())
}

var _ = Describe("The compare of an attach", func() {
	var (
		repository testutil.Repository
		stand3     *project.Key
		key        ranger.Key
	)
	BeforeEach(func(ctx SpecContext) {
		repository = testutil.NewRepository()
		stand3 = createProject(ctx, "Stand 3")
		key = createRange(ctx)
	})
	// push commits the records of the Core on the host, and returns the commit.
	push := func(ctx context.Context) git.Hash {
		GinkgoHelper()
		files := make(map[string]string)
		Expect(db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
			written, _, err := l.Applier.Export(ctx, snap, session.Units{}, nil)
			if err != nil {
				return err
			}
			for _, f := range written {
				if files[f.Path], err = f.Content(); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
		return repository.Commit(files)
	}
	// applyBoth stores hash as the last commit of the Global tier and of Stand 3.
	applyBoth := func(ctx context.Context, hash git.Hash) {
		GinkgoHelper()
		setCommit(ctx, commit.Commit{Hash: hash})
		setCommit(ctx, commit.Commit{
			Project: stand3, Hash: hash, Path: "projects/stand_3",
		})
	}
	// addLog gives Stand 3 a record that its commit does not have.
	addLog := func(ctx context.Context) {
		GinkgoHelper()
		record := defaults.Fill(log.Log{Name: "Events", Project: stand3})
		write(ctx, func(tx gorp.Tx) error {
			return l.Log.NewWriter(tx).Create(ctx, &record)
		})
	}
	// stored returns whether the range says that each unit differs from its commit.
	stored := func(ctx context.Context) []*bool {
		GinkgoHelper()
		return lo.Map(
			configurationOf(ctx, key).Commits,
			func(c ranger.UnitCommit, _ int) *bool { return c.Modified },
		)
	}

	It("Should store that the records are the ones of the commit", func(
		ctx SpecContext,
	) {
		follow(ctx, repository.ServeHTTPS(nil), "")
		applyBoth(ctx, push(ctx))
		Expect(attach(ctx, key)).To(BeEmpty())
		Expect(stored(ctx)).To(Equal([]*bool{new(false), new(false)}))
	})

	It("Should store which unit differs from its commit, and warn of it", func(
		ctx SpecContext,
	) {
		follow(ctx, repository.ServeHTTPS(nil), "")
		applyBoth(ctx, push(ctx))
		addLog(ctx)
		Expect(attach(ctx, key)).To(Equal([]ranger.AttachWarning{modified(stand3)}))
		Expect(stored(ctx)).To(Equal([]*bool{new(false), new(true)}))
	})

	It("Should store nothing on a Core that follows no repository", func(
		ctx SpecContext,
	) {
		applyBoth(ctx, hashA)
		Expect(attach(ctx, key)).To(BeEmpty())
		Expect(stored(ctx)).To(Equal([]*bool{nil, nil}))
	})

	It("Should store nothing for a unit that applied a commit meanwhile", func(
		ctx SpecContext,
	) {
		follow(ctx, repository.ServeHTTPS(nil), "")
		hash := push(ctx)
		applyBoth(ctx, hash)
		p := MustSucceed(svc.Prepare(ctx))
		setCommit(ctx, commit.Commit{
			Project: stand3, Hash: hash, Path: "projects/stand_3",
		})
		Expect(attachPrepared(ctx, key, p)).To(Equal([]ranger.AttachWarning{
			notCompared(stand3, meanwhile),
		}))
		Expect(stored(ctx)).To(Equal([]*bool{new(false), nil}))
	})

	It("Should start no compare after its limit", func(ctx SpecContext) {
		follow(ctx, repository.ServeHTTPS(nil), "")
		applyBoth(ctx, push(ctx))
		svc = open(configuration.ServiceConfig{
			// The first read of the clock starts the limit, and each unit reads it
			// once.
			MaxPrepare: 1500 * time.Millisecond,
			Clock:      steppingClock{clock},
		})
		Expect(attach(ctx, key)).To(Equal([]ranger.AttachWarning{
			notCompared(stand3, outOfTime),
		}))
		Expect(stored(ctx)).To(Equal([]*bool{new(false), nil}))
	})

	It("Should count the wait for the Git host in its limit", func(ctx SpecContext) {
		follow(ctx, repository.ServeHTTPS(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				clock.Advance(time.Hour)
				next.ServeHTTP(w, r)
			})
		}), "")
		applyBoth(ctx, push(ctx))
		Expect(attach(ctx, key)).To(Equal([]ranger.AttachWarning{
			notCompared(nil, outOfTime), notCompared(stand3, outOfTime),
		}))
		Expect(stored(ctx)).To(Equal([]*bool{nil, nil}))
	})

	It("Should warn when the compare fails, and log why", func(ctx SpecContext) {
		core, logs := observer.New(zapcore.ErrorLevel)
		svc = open(configuration.ServiceConfig{
			Instrumentation: alamos.New("test", alamos.WithLogger(MustSucceed(
				alamos.NewLogger(alamos.LoggerConfig{ZapLogger: zap.New(core)}),
			))),
		})
		follow(ctx, repository.ServeHTTPS(nil), "")
		applyBoth(ctx, push(ctx))
		// This commit names a tree that the Core does not hold.
		broken := object.Commit{
			Message:  "Change the stand",
			TreeHash: plumbing.NewHash("2175161a62710248f09740f07840553b47c89acf"),
		}
		var o plumbing.MemoryObject
		Expect(broken.Encode(&o)).To(Succeed())
		write(ctx, func(tx gorp.Tx) error {
			return l.Git.NewWriter(tx).Store(ctx, &o)
		})
		hash := o.Hash().String()
		setCommit(ctx, commit.Commit{
			Project: stand3, Hash: hash, Path: "projects/stand_3",
		})
		Expect(attach(ctx, key)).To(Equal([]ranger.AttachWarning{
			notCompared(stand3, failed),
		}))
		Expect(stored(ctx)).To(Equal([]*bool{new(false), nil}))
		Expect(logs.FilterField(zap.String("commit", hash)).Len()).To(Equal(1))
	})

	Describe("The running tasks", func() {
		var r rack.Rack
		BeforeEach(func(ctx SpecContext) {
			r = rack.Rack{Name: "Stand rack"}
			write(ctx, func(tx gorp.Tx) error {
				return l.Rack.NewWriter(tx).Create(ctx, &r)
			})
		})
		// setDeployed says that the live instance of t has the config hash deployed.
		setDeployed := func(
			ctx context.Context,
			t task.Task,
			deployed string,
			running bool,
		) {
			GinkgoHelper()
			write(ctx, func(tx gorp.Tx) error {
				return l.Status.NewWriter(tx).Set(ctx, &task.Status{
					Owner:   new(t.ResourceID()),
					Name:    t.Name,
					Time:    telem.Now(),
					Variant: status.VariantSuccess,
					Message: "Task running",
					Details: task.StatusDetails{
						Running: running, ConfigHash: deployed, Rack: &r.Key,
					},
				})
			})
		}
		// createTask stores a task whose live instance has the config hash deployed.
		createTask := func(
			ctx context.Context,
			p *project.Key,
			deployed string,
			running bool,
		) task.Task {
			GinkgoHelper()
			t := task.Task{
				Name:    uuid.New().String(),
				Type:    pagerduty.AlertTaskType,
				Config:  msgpack.EncodedJSON{},
				Rack:    &r.Key,
				Project: p,
			}
			write(ctx, func(tx gorp.Tx) error {
				return l.Task.NewWriter(tx).Create(ctx, &t)
			})
			setDeployed(ctx, t, deployed, running)
			return t
		}

		It("Should warn of each unit with tasks that run an older config", func(
			ctx SpecContext,
		) {
			applyBoth(ctx, hashA)
			global := createTask(ctx, nil, "old", true)
			first := createTask(ctx, stand3, "old", true)
			second := createTask(ctx, stand3, "old", true)
			createTask(ctx, stand3, "old", false)
			current := createTask(ctx, stand3, "old", true)
			setDeployed(ctx, current, current.ConfigHash, true)
			internal := task.Task{
				Name:     "Scan",
				Type:     pagerduty.AlertTaskType,
				Config:   msgpack.EncodedJSON{},
				Rack:     &r.Key,
				Project:  stand3,
				Internal: true,
			}
			write(ctx, func(tx gorp.Tx) error {
				return l.Task.NewWriter(tx).Create(ctx, &internal)
			})
			setDeployed(ctx, internal, "old", true)
			Expect(attach(ctx, key)).To(ConsistOf(
				changedSinceDeploy(nil, global.Key),
				SatisfyAny(
					Equal(changedSinceDeploy(stand3, first.Key, second.Key)),
					Equal(changedSinceDeploy(stand3, second.Key, first.Key)),
				),
			))
		})

		It("Should not warn of a unit that has applied no commit", func(
			ctx SpecContext,
		) {
			setCommit(ctx, commit.Commit{Hash: hashA})
			createTask(ctx, stand3, "old", true)
			Expect(attach(ctx, key)).To(ConsistOf(noCommit(stand3)))
		})
	})
})
