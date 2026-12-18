// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation_test

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/errors"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// pickReadFS fails each ReadAt of its files with the error that readErr holds, or reads
// through when readErr holds nil.
type pickReadFS struct {
	xfs.FS
	readErr *atomic.Pointer[error]
}

func (fs pickReadFS) Open(name string, flag int) (xfs.File, error) {
	f, err := fs.FS.Open(name, flag)
	if err != nil {
		return nil, err
	}
	return pickReadFile{File: f, readErr: fs.readErr}, nil
}

func (fs pickReadFS) Sub(name string) (xfs.FS, error) {
	sub, err := fs.FS.Sub(name)
	if err != nil {
		return nil, err
	}
	return pickReadFS{FS: sub, readErr: fs.readErr}, nil
}

type pickReadFile struct {
	xfs.File
	readErr *atomic.Pointer[error]
}

func (f pickReadFile) ReadAt(p []byte, off int64) (int, error) {
	if err := f.readErr.Load(); err != nil {
		return 0, *err
	}
	return f.File.ReadAt(p, off)
}

var _ = Describe("Pick read failure checks", func() {
	var (
		node         disttestutil.Node
		faulty       *fstestutil.FaultyFS
		readErr      *atomic.Pointer[error]
		channels     *channel.Service
		svc          *calculation.Service
		logs         *observer.ObservedLogs
		errorHandler func(error)
	)
	BeforeEach(func(ctx SpecContext) {
		faulty = fstestutil.WrapFaultyFS(xfs.NewMem())
		readErr = new(atomic.Pointer[error])
		store := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname: "data",
			Version: "0.0.0",
			KVFS:    vfs.NewMem(),
			TSFS:    pickReadFS{FS: faulty, readErr: readErr},
		}))
		StartRun(store.Run)
		node = disttestutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
		groups := channeltestutil.OpenGroups(ctx, node.DB)
		channels = channeltestutil.OpenService(ctx, node, statuses, groups)
	})
	JustBeforeEach(func(ctx SpecContext) {
		core, observed := observer.New(zapcore.WarnLevel)
		logs = observed
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		svc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:              node.DB,
			Channel:         channels,
			Framer:          node.Framer,
			ErrorHandler:    errorHandler,
			Instrumentation: alamos.New("calculation", alamos.WithLogger(logger)),
		}))
	})

	start := 10 * telem.SecondTS
	createIn := func(ctx SpecContext, tx gorp.Tx, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		Expect(channels.NewWriter(tx).Create(ctx, &ch)).To(Succeed())
		return ch
	}
	createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			ch = createIn(ctx, tx, ch)
			return nil
		})).To(Succeed())
		return ch
	}
	// stored creates a channel whose index holds 17 stamps, span apart.
	stored := func(ctx SpecContext, name string, span telem.TimeSpan) channel.Channel {
		GinkgoHelper()
		index := createChannel(ctx, channel.Channel{
			Name:     name + "_time",
			DataType: telem.TimestampT,
			IsIndex:  true,
		})
		stamps := make([]telem.TimeStamp, 17)
		for i := range stamps {
			stamps[i] = start.Add(span * telem.TimeSpan(i))
		}
		w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{index.Key()},
			Start:          start,
			Sync:           new(true),
			ControlSubject: control.Subject{Name: "pick_read_check"},
		}))
		Expect(w.Write(frame.NewUnary(index.Key(), telem.NewSeriesV(stamps...)))).
			To(BeTrue())
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		return createChannel(ctx, channel.Channel{
			Name:       name,
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		})
	}
	output := func(ctx SpecContext, name string) channel.Channel {
		GinkgoHelper()
		return createChannel(ctx, channel.Channel{
			Name:     name,
			DataType: telem.Float32T,
			Virtual:  true,
		})
	}
	create := func(ctx SpecContext, c *calculation.Calculation) error {
		return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, c)
		})
	}
	primaryOf := func(ctx SpecContext, key calculation.Key) *channel.Key {
		GinkgoHelper()
		var c calculation.Calculation
		Expect(svc.NewRetrieve().
			Where(calculation.MatchKeys(key)).
			Entry(&c).
			Exec(ctx, node.DB)).To(Succeed())
		return c.Primary
	}
	// withFailedReads runs f while each read of stored samples fails with an error that
	// is not a not-found error.
	withFailedReads := func(f func() error) error {
		faulty.SetOptions(fstestutil.WithFailReadAt())
		defer faulty.SetOptions()
		return f()
	}
	// withReadError runs f while each read of stored samples fails with err.
	withReadError := func(err error, f func() error) error {
		readErr.Store(&err)
		defer readErr.Store(nil)
		return f()
	}
	// upgrade clears the primary of c and runs the primary upgrade under failed reads.
	upgrade := func(ctx SpecContext, c calculation.Calculation) error {
		GinkgoHelper()
		Expect(gorp.NewUpdate[calculation.Key, *calculation.Calculation]().
			Where(gorp.MatchKeys[calculation.Key, *calculation.Calculation](c.Key)).
			Change(func(
				_ gorp.Context,
				c *calculation.Calculation,
			) *calculation.Calculation {
				c.Primary = nil
				return c
			}).
			Exec(ctx, node.DB)).To(Succeed())
		return withFailedReads(func() error {
			return gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         node.DB,
				Namespace:  "pick_read_check",
				Migrations: []gorp.Migration{svc.PrimaryMigration()},
			})
		})
	}
	// failedRead matches the error of a failed read of the stored samples of name.
	failedRead := func(name string) types.GomegaMatcher {
		return SatisfyAll(
			MatchError(fstestutil.ErrFault),
			MatchError(ContainSubstring(fmt.Sprintf("channel %s ", name))),
		)
	}
	failedReadWarning := func(name string) types.GomegaMatcher {
		return SatisfyAll(
			HaveField("Entry.Level", zapcore.WarnLevel),
			WithTransform(
				func(e observer.LoggedEntry) string {
					return fmt.Sprint(e.ContextMap()["error"])
				},
				SatisfyAll(
					ContainSubstring(fstestutil.ErrFault.Error()),
					ContainSubstring(fmt.Sprintf("channel %s ", name)),
				),
			),
		)
	}

	Context("With an error handler", func() {
		var (
			mu      sync.Mutex
			handled []error
		)
		BeforeEach(func() {
			handled = nil
			errorHandler = func(err error) {
				mu.Lock()
				defer mu.Unlock()
				handled = append(handled, err)
			}
		})
		handledErrors := func() []error {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(handled)
		}

		It("Should save with the pick for no stored data and hand each failed read to "+
			"the handler", func(ctx SpecContext) {
			slow := stored(ctx, "slow", telem.Second)
			fast := stored(ctx, "fast", 100*telem.Millisecond)
			read := calculation.Calculation{
				Output:     output(ctx, "read").Key(),
				Expression: "return slow + fast",
			}
			Expect(create(ctx, &read)).To(Succeed())
			Expect(primaryOf(ctx, read.Key)).To(Equal(new(fast.Key())))
			Expect(handledErrors()).To(BeEmpty())
			failed := calculation.Calculation{
				Output:     output(ctx, "failed").Key(),
				Expression: "return slow + fast",
			}
			Expect(withFailedReads(func() error { return create(ctx, &failed) })).
				To(Succeed())
			Expect(primaryOf(ctx, failed.Key)).To(Equal(new(slow.Key())))
			Expect(handledErrors()).
				To(ConsistOf(failedRead("slow"), failedRead("fast")))
			Expect(logs.All()).ToNot(ContainElement(failedReadWarning("fast")))
		})

		It("Should pick the first stored input on a save whose reads fail", func(
			ctx SpecContext,
		) {
			slow := stored(ctx, "slow", telem.Second)
			fast := stored(ctx, "fast", 100*telem.Millisecond)
			c := calculation.Calculation{
				Output:     output(ctx, "out").Key(),
				Expression: "return slow + fast",
			}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(primaryOf(ctx, c.Key)).To(Equal(new(fast.Key())))
			Expect(withFailedReads(func() error {
				return node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					_, err := svc.NewWriter(tx).Apply(
						ctx,
						c.Key,
						calculation.NewSetExpressionAction(
							calculation.SetExpressionPayload{
								Expression: "return slow + fast",
							},
						),
					)
					return err
				})
			})).To(Succeed())
			Expect(primaryOf(ctx, c.Key)).To(Equal(new(slow.Key())))
			Expect(handledErrors()).
				To(ConsistOf(failedRead("slow"), failedRead("fast")))
		})

		It("Should upgrade with the pick for no stored data and hand each failed read "+
			"to the handler", func(ctx SpecContext) {
			slow := stored(ctx, "slow", telem.Second)
			fast := stored(ctx, "fast", 100*telem.Millisecond)
			c := calculation.Calculation{
				Output:     output(ctx, "out").Key(),
				Expression: "return slow + fast",
			}
			Expect(create(ctx, &c)).To(Succeed())
			Expect(primaryOf(ctx, c.Key)).To(Equal(new(fast.Key())))
			Expect(upgrade(ctx, c)).To(Succeed())
			Expect(primaryOf(ctx, c.Key)).To(Equal(new(slow.Key())))
			Expect(handledErrors()).
				To(ConsistOf(failedRead("slow"), failedRead("fast")))
		})

		It("Should hand the handler nothing for an input that the same save creates",
			func(ctx SpecContext) {
				out := output(ctx, "out")
				c := calculation.Calculation{
					Output:     out.Key(),
					Expression: "return fresh",
				}
				var fresh channel.Channel
				// The time-series store holds a new channel only once its save commits,
				// so the pick reads fresh as not found.
				Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
					index := createIn(ctx, tx, channel.Channel{
						Name:     "fresh_time",
						DataType: telem.TimestampT,
						IsIndex:  true,
					})
					fresh = createIn(ctx, tx, channel.Channel{
						Name:       "fresh",
						DataType:   telem.Float32T,
						LocalIndex: index.LocalKey,
					})
					return svc.NewWriter(tx).Create(ctx, &c)
				})).To(Succeed())
				Expect(primaryOf(ctx, c.Key)).To(Equal(new(fresh.Key())))
				Expect(handledErrors()).To(BeEmpty())
			},
		)

		DescribeTable("Should hand the handler a read error that wraps a context "+
			"error of a live save", func(ctx SpecContext, cause error) {
			slow := stored(ctx, "slow", telem.Second)
			stored(ctx, "fast", 100*telem.Millisecond)
			c := calculation.Calculation{
				Output:     output(ctx, "out").Key(),
				Expression: "return slow + fast",
			}
			inner := errors.Wrap(cause, "storage read timed out")
			Expect(withReadError(inner, func() error { return create(ctx, &c) })).
				To(Succeed())
			Expect(ctx.Err()).To(Succeed())
			Expect(primaryOf(ctx, c.Key)).To(Equal(new(slow.Key())))
			readOf := func(name string) types.GomegaMatcher {
				return SatisfyAll(
					MatchError(cause),
					MatchError(ContainSubstring(fmt.Sprintf("channel %s ", name))),
				)
			}
			Expect(handledErrors()).To(ConsistOf(readOf("slow"), readOf("fast")))
		},
			Entry("a deadline", context.DeadlineExceeded),
			Entry("a cancel", context.Canceled),
		)
	})

	Context("With no error handler", func() {
		BeforeEach(func() { errorHandler = nil })

		It("Should save with the pick for no stored data and log each failed read as "+
			"a warning", func(ctx SpecContext) {
			slow := stored(ctx, "slow", telem.Second)
			stored(ctx, "fast", 100*telem.Millisecond)
			c := calculation.Calculation{
				Output:     output(ctx, "out").Key(),
				Expression: "return slow + fast",
			}
			Expect(withFailedReads(func() error { return create(ctx, &c) })).
				To(Succeed())
			Expect(primaryOf(ctx, c.Key)).To(Equal(new(slow.Key())))
			Expect(logs.All()).To(ContainElements(
				failedReadWarning("slow"),
				failedReadWarning("fast"),
			))
		})
	})
})
