// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ingest_test

import (
	"context"
	"maps"
	"slices"
	"testing"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	calcgraph "github.com/synnaxlabs/synnax/pkg/service/calculation/graph"
	calctestutil "github.com/synnaxlabs/synnax/pkg/service/calculation/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	xtimetest "github.com/synnaxlabs/x/time/testutil"
)

var (
	node       testutil.Node
	db         *gorp.DB
	channelSvc *channel.Service
	creator    calctestutil.Creator
	framerSvc  *framer.Service
)

func TestIngest(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Sift Ingest Suite", SuiteConfig())
}

var _ = BeforeSuite(func(ctx SpecContext) {
	ShouldNotLeakGoroutines()
	node = testutil.NewNode(ctx)
	db = node.DB
	MustOpen(label.OpenService(ctx, label.ServiceConfig{DB: db}))
	statusSvc := MustOpen(status.OpenService(ctx, status.ServiceConfig{DB: db}))
	groups := channeltestutil.OpenGroups(ctx, node.DB)
	channelSvc = MustOpen(channel.OpenService(ctx, channel.ServiceConfig{
		Channel: node.Channel,
		TS:      node.Storage.TS,
		Framer:  node.Framer,
		DB:      db,
		HostKey: node.Identity.HostKey,
		Status:  statusSvc,
		Group:   groups,
	}))
	calcSvc := MustOpen(calculation.OpenService(ctx, calculation.ServiceConfig{
		DB:      db,
		Channel: channelSvc,
		Framer:  node.Framer,
	}))
	creator = calctestutil.Creator{DB: db, Channel: channelSvc, Calculation: calcSvc}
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
	StartRun(framerSvc.Run)
})

// createData creates a data channel of dt with a unique name.
func createData(ctx context.Context, dt telem.DataType) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{Name: "data_" + uuid.New().String()[:8], DataType: dt}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// createIndex stores an index channel, as a v0.62 Core left it, that timed channels.
func createIndex(ctx context.Context, channels ...*channel.Channel) channel.Channel {
	GinkgoHelper()
	idx := createData(ctx, telem.TimestampT)
	idx.Name = "time_" + uuid.New().String()[:8]
	idx.IsIndex, idx.LocalIndex = true, idx.LocalKey
	for _, ch := range channels {
		ch.LocalIndex = idx.LocalKey
	}
	store(ctx, append(channels, &idx)...)
	return idx
}

// store stores the records of channels as they are.
func store(ctx context.Context, channels ...*channel.Channel) {
	GinkgoHelper()
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return gorp.WrapWriter[channel.Key, *channel.Channel](tx).Set(ctx, channels...)
	})).To(Succeed())
}

// timed returns a frame of data at stamps for w, in which the channels of data share
// one clock.
func timed(
	w *framer.Writer,
	stamps []telem.TimeStamp,
	data map[channel.Key]telem.Series,
) framer.Frame {
	var (
		keys   = make(channel.Keys, 1, 1+len(data))
		series = append(make([]telem.Series, 0, 1+len(data)), telem.NewSeries(stamps))
	)
	for key, s := range data {
		keys[0] = w.Clocks()[key]
		keys, series = append(keys, key), append(series, s)
	}
	return frame.NewMulti(keys, series)
}

// write writes one frame of data at stamps to storage.
func write(
	ctx context.Context,
	stamps []telem.TimeStamp,
	data map[channel.Key]telem.Series,
) {
	GinkgoHelper()
	w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
		Keys:           slices.Collect(maps.Keys(data)),
		Start:          stamps[0],
		ControlSubject: testSubject,
	}))
	Expect(MustSucceed(w.Write(timed(w, stamps, data)))).To(BeTrue())
	Expect(w.Close()).To(Succeed())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var testSubject = control.Subject{Name: "test_writer"}

// stepClock moves by step at each read, so a window of reads ends after the same
// number of reads on any machine.
type stepClock struct {
	*xtimetest.Clock
	step time.Duration
}

func newStepClock(step time.Duration) stepClock {
	return stepClock{Clock: xtimetest.NewClock(time.Unix(0, 0)), step: step}
}

func (c stepClock) Now() time.Time {
	c.Advance(c.step)
	return c.Clock.Now()
}
