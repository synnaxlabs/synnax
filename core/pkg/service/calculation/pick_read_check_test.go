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
	"github.com/synnaxlabs/cesium"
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
		statuses     *status.Service
		upgrade      pickUpgrade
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
		statuses = MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
		groups := channeltestutil.OpenGroups(ctx, node.DB)
		channels = channeltestutil.OpenService(ctx, node, statuses, groups)
	})
	JustBeforeEach(func(ctx SpecContext) {
		core, observed := observer.New(zapcore.WarnLevel)
		logs = observed
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		svc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:              node.DB,
			Channel:         channels,
			Framer:          node.Framer,
			ErrorHandler:    errorHandler,
			Instrumentation: alamos.New("calculation", alamos.WithLogger(logger)),
		}))
		upgrade = openPickUpgrade(ctx, node.DB, channels, statuses, svc)
	})

	start := 10 * telem.SecondTS
	createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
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
		data := createChannel(ctx, channel.Channel{
			Name:       name,
			DataType:   telem.Float32T,
			LocalIndex: index.LocalKey,
		})
		stamps := make([]telem.TimeStamp, 17)
		for i := range stamps {
			stamps[i] = start.Add(span * telem.TimeSpan(i))
		}
		w := MustSucceed(node.Framer.OpenWriter(ctx, writer.Config{
			Keys:           channel.Keys{index.Key(), data.Key()},
			Start:          start,
			Sync:           new(true),
			ControlSubject: control.Subject{Name: "pick_read_check"},
		}))
		Expect(w.Write(frame.NewMulti(
			channel.Keys{index.Key(), data.Key()},
			[]telem.Series{
				telem.NewSeriesV(stamps...),
				telem.MakeSeries(telem.Float32T, len(stamps)),
			},
		))).To(BeTrue())
		_, authorized := MustSucceed2(w.Commit())
		Expect(authorized).To(BeTrue())
		Expect(w.Close()).To(Succeed())
		return data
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

		It("Should save with no primary and read no stored sample", func(
			ctx SpecContext,
		) {
			stored(ctx, "slow", telem.Second)
			stored(ctx, "fast", 100*telem.Millisecond)
			var c calculation.Calculation
			Expect(withFailedReads(func() error {
				_, c = upgrade.create(ctx, "return slow + fast")
				return nil
			})).To(Succeed())
			Expect(upgrade.primary(ctx, c.Key)).To(BeNil())
			Expect(handledErrors()).To(BeEmpty())
			Expect(logs.All()).To(BeEmpty())
		})

		It("Should pick the faster input and hand the handler nothing when each read "+
			"succeeds", func(ctx SpecContext) {
			stored(ctx, "slow", telem.Second)
			fast := stored(ctx, "fast", 100*telem.Millisecond)
			out, _ := upgrade.create(ctx, "return slow + fast")
			holder := upgrade.hold(ctx, out)
			Expect(upgrade.run(ctx)).To(Succeed())
			Expect(upgrade.held(ctx, holder)).To(Equal(fast.Index()))
			Expect(handledErrors()).To(BeEmpty())
		})

		It("Should upgrade with the pick for no stored data and hand each failed read "+
			"to the handler", func(ctx SpecContext) {
			slow := stored(ctx, "slow", telem.Second)
			stored(ctx, "fast", 100*telem.Millisecond)
			out, _ := upgrade.create(ctx, "return slow + fast")
			holder := upgrade.hold(ctx, out)
			Expect(withFailedReads(func() error { return upgrade.run(ctx) })).
				To(Succeed())
			Expect(upgrade.held(ctx, holder)).To(Equal(slow.Index()))
			Expect(handledErrors()).
				To(ConsistOf(failedRead("slow"), failedRead("fast")))
			Expect(logs.All()).ToNot(ContainElement(failedReadWarning("fast")))
		})

		It("Should hand the handler nothing for an input that the time-series store "+
			"does not hold", func(ctx SpecContext) {
			slow := stored(ctx, "slow", telem.Second)
			fast := stored(ctx, "fast", 100*telem.Millisecond)
			out, _ := upgrade.create(ctx, "return fast + slow")
			holder := upgrade.hold(ctx, out)
			Expect(node.Storage.TS.Delete([]cesium.ChannelKey{
				cesium.ChannelKey(fast.Key()),
				cesium.ChannelKey(fast.Index()),
			})).To(Succeed())
			Expect(upgrade.run(ctx)).To(Succeed())
			Expect(upgrade.held(ctx, holder)).To(Equal(slow.Index()))
			Expect(handledErrors()).To(BeEmpty())
		})

		DescribeTable("Should hand the handler a read error that wraps a context "+
			"error of a live upgrade", func(ctx SpecContext, cause error) {
			slow := stored(ctx, "slow", telem.Second)
			stored(ctx, "fast", 100*telem.Millisecond)
			out, _ := upgrade.create(ctx, "return slow + fast")
			holder := upgrade.hold(ctx, out)
			inner := errors.Wrap(cause, "storage read timed out")
			Expect(withReadError(inner, func() error { return upgrade.run(ctx) })).
				To(Succeed())
			Expect(ctx.Err()).To(Succeed())
			Expect(upgrade.held(ctx, holder)).To(Equal(slow.Index()))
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

		It("Should upgrade with the pick for no stored data and log each failed read "+
			"as a warning", func(ctx SpecContext) {
			slow := stored(ctx, "slow", telem.Second)
			stored(ctx, "fast", 100*telem.Millisecond)
			out, _ := upgrade.create(ctx, "return slow + fast")
			holder := upgrade.hold(ctx, out)
			Expect(withFailedReads(func() error { return upgrade.run(ctx) })).
				To(Succeed())
			Expect(upgrade.held(ctx, holder)).To(Equal(slow.Index()))
			Expect(logs.All()).To(ContainElements(
				failedReadWarning("slow"),
				failedReadWarning("fast"),
			))
		})
	})
})
