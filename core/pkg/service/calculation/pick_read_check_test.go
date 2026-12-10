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
	"fmt"

	"github.com/cockroachdb/pebble/v2/vfs"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/writer"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/storage"
	"github.com/synnaxlabs/x/control"
	xfs "github.com/synnaxlabs/x/io/fs"
	fstestutil "github.com/synnaxlabs/x/io/fs/testutil"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

var _ = Describe("Pick read failure checks", func() {
	var (
		node     disttestutil.Node
		faulty   *fstestutil.FaultyFS
		channels *channel.Service
		svc      *calculation.Service
		logs     *observer.ObservedLogs
	)
	BeforeEach(func(ctx SpecContext) {
		faulty = fstestutil.WrapFaultyFS(xfs.NewMem())
		store := MustOpenContext(storage.OpenLayer(ctx, storage.LayerConfig{
			Dirname: "data",
			Version: "0.0.0",
			KVFS:    vfs.NewMem(),
			TSFS:    faulty,
		}))
		StartRun(store.Run)
		node = disttestutil.NewNode(ctx, distribution.LayerConfig{Storage: store})
		statuses := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: node.DB}))
		groups := MustOpen(group.OpenService(ctx, group.ServiceConfig{
			DB:        node.DB,
			NameRules: channeltestutil.NameRules(),
		}))
		channels = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
			Channel: node.Channel,
			TS:      node.Storage.TS,
			Framer:  node.Framer,
			DB:      node.DB,
			HostKey: node.Identity.HostKey,
			Status:  statuses,
			Group:   groups,
		}))
		core, observed := observer.New(zapcore.WarnLevel)
		logs = observed
		logger := MustSucceed(alamos.NewLogger(alamos.LoggerConfig{
			ZapLogger: zap.New(core),
		}))
		svc = MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
			DB:              node.DB,
			Channel:         channels,
			Framer:          node.Framer,
			Instrumentation: alamos.New("calculation", alamos.WithLogger(logger)),
		}))
	})

	start := 10 * telem.SecondTS
	createChannel := func(ctx SpecContext, ch channel.Channel) channel.Channel {
		GinkgoHelper()
		Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return channels.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// stored creates a channel whose index holds n stamps, span apart.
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
	failedReadWarning := SatisfyAll(
		HaveField("Entry.Level", zapcore.WarnLevel),
		WithTransform(
			func(e observer.LoggedEntry) string {
				return fmt.Sprint(e.ContextMap()["error"])
			},
			ContainSubstring(fstestutil.ErrFault.Error()),
		),
	)

	It("Should save a calculation with the pick for no stored data and a warning "+
		"when the read of an input fails", func(ctx SpecContext) {
		slow := stored(ctx, "slow", telem.Second)
		fast := stored(ctx, "fast", 100*telem.Millisecond)
		read := calculation.Calculation{
			Output:     output(ctx, "read").Key(),
			Expression: "return slow + fast",
		}
		Expect(create(ctx, &read)).To(Succeed())
		Expect(primaryOf(ctx, read.Key)).To(Equal(new(fast.Key())))
		failed := calculation.Calculation{
			Output:     output(ctx, "failed").Key(),
			Expression: "return slow + fast",
		}
		Expect(withFailedReads(func() error { return create(ctx, &failed) })).
			To(Succeed())
		Expect(primaryOf(ctx, failed.Key)).To(Equal(new(slow.Key())))
		Expect(logs.FilterField(zap.String("channel", "fast")).All()).
			To(ContainElement(failedReadWarning))
	})

	It("Should upgrade a calculation with the pick for no stored data and a warning "+
		"when the read of an input fails", func(ctx SpecContext) {
		slow := stored(ctx, "slow", telem.Second)
		fast := stored(ctx, "fast", 100*telem.Millisecond)
		c := calculation.Calculation{
			Output:     output(ctx, "out").Key(),
			Expression: "return slow + fast",
		}
		Expect(create(ctx, &c)).To(Succeed())
		Expect(primaryOf(ctx, c.Key)).To(Equal(new(fast.Key())))
		Expect(gorp.NewUpdate[calculation.Key, calculation.Calculation]().
			Where(gorp.MatchKeys[calculation.Key, calculation.Calculation](c.Key)).
			Change(func(
				_ gorp.Context,
				c calculation.Calculation,
			) calculation.Calculation {
				c.Primary = nil
				return c
			}).
			Exec(ctx, node.DB)).To(Succeed())
		Expect(withFailedReads(func() error {
			return gorp.Migrate(ctx, gorp.MigrateConfig{
				DB:         node.DB,
				Namespace:  "pick_read_check",
				Migrations: []gorp.Migration{svc.PrimaryMigration()},
			})
		})).To(Succeed())
		Expect(primaryOf(ctx, c.Key)).To(Equal(new(slow.Key())))
		Expect(logs.FilterField(zap.String("channel", "fast")).All()).
			To(ContainElement(failedReadWarning))
	})
})
