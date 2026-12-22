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
	"sync/atomic"
	"testing"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution"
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
	"github.com/synnaxlabs/synnax/pkg/storage"
	storagetestutil "github.com/synnaxlabs/synnax/pkg/storage/testutil"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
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
	layer := DeferClose(storagetestutil.OpenLayer(
		GinkgoT().Context(),
		storage.LayerConfig{ClockKeys: newClockKeys()},
	))
	node = testutil.NewNode(ctx, distribution.LayerConfig{Storage: layer.Layer})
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

// newClockKeys returns a source of keys for the clocks that storage picks for the
// channels with no index. No channel has one of the keys.
func newClockKeys() func(context.Context, int) ([]cesium.ChannelKey, error) {
	var last atomic.Uint32
	last.Store(1<<20 | 1<<19)
	return func(_ context.Context, n int) ([]cesium.ChannelKey, error) {
		keys := make([]cesium.ChannelKey, n)
		for i := range keys {
			keys[i] = last.Add(1)
		}
		return keys, nil
	}
}

// createIndex creates an index channel with a unique name.
func createIndex(ctx context.Context) channel.Channel {
	GinkgoHelper()
	idx := channel.Channel{
		Name:     "time_" + uuid.New().String()[:8],
		DataType: telem.TimestampT,
		IsIndex:  true,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &idx)
	})).To(Succeed())
	return idx
}

// createData creates a data channel of dt on idx with a unique name. It has no index
// when idx is the zero channel.
func createData(
	ctx context.Context,
	idx channel.Channel,
	dt telem.DataType,
) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{
		Name:       "data_" + uuid.New().String()[:8],
		DataType:   dt,
		LocalIndex: idx.LocalKey,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// write writes one frame of the index and data series to storage.
func write(
	ctx context.Context,
	idx channel.Channel,
	stamps []telem.TimeStamp,
	data map[channel.Key]telem.Series,
) {
	GinkgoHelper()
	keys := append(make(channel.Keys, 0, 1+len(data)), idx.Key())
	series := append(make([]telem.Series, 0, 1+len(data)), telem.NewSeries(stamps))
	for key, s := range data {
		keys = append(keys, key)
		series = append(series, s)
	}
	w := MustSucceed(framerSvc.OpenWriter(ctx, framer.WriterConfig{
		Keys:           keys,
		Start:          stamps[0],
		ControlSubject: testSubject,
	}))
	Expect(MustSucceed(w.Write(frame.NewMulti(keys, series)))).To(BeTrue())
	Expect(w.Close()).To(Succeed())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

var testSubject = control.Subject{Name: "test_writer"}
