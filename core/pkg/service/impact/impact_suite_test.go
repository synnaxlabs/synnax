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
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/impact"
	modbustestutil "github.com/synnaxlabs/synnax/pkg/service/modbus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	svclayer "github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = ShouldNotLeakGoroutinesPerSpec()

func TestImpact(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Service Impact Suite", SuiteConfig())
}

// picksOf returns picks keyed by the records that their text keys name.
func picksOf(picks map[string]impact.Effect) map[resource.ID]impact.Effect {
	GinkgoHelper()
	parsed := make(map[resource.ID]impact.Effect, len(picks))
	for text, pick := range picks {
		parsed[MustSucceed(resource.ParseID(text))] = pick
	}
	return parsed
}

// noNames returns an empty name for each of ids.
func noNames(_ context.Context, _ gorp.Snapshot, ids []resource.ID) ([]string, error) {
	return make([]string, len(ids)), nil
}

// openLayer opens a service layer on a new node, and returns it with the DB of the
// node.
func openLayer(ctx SpecContext) (*service.Layer, *gorp.DB) {
	GinkgoHelper()
	node := testutil.NewNode(ctx)
	return MustOpenContext(svclayer.Open(ctx, node)), node.DB
}

// createChannel creates a virtual float32 channel with a unique name.
func createChannel(ctx SpecContext, db *gorp.DB, layer *service.Layer) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{
		Name:     channeltestutil.UniqueChannelName(),
		DataType: telem.Float32T,
		Virtual:  true,
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return layer.Channel.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// channelsExist returns whether each channel of keys exists.
func channelsExist(
	ctx SpecContext,
	db *gorp.DB,
	layer *service.Layer,
	keys ...channel.Key,
) bool {
	GinkgoHelper()
	n := MustSucceed(layer.Channel.NewRetrieve().
		Where(channel.MatchKeys(keys...)).
		Count(ctx, db))
	return n == len(keys)
}

// createReadTask creates a Modbus server and a read task of ch on it.
func createReadTask(
	ctx SpecContext,
	db *gorp.DB,
	layer *service.Layer,
	ch channel.Key,
) task.Task {
	GinkgoHelper()
	dev := modbustestutil.NewServer(layer.Rack.EmbeddedKey)
	tsk := modbustestutil.NewReadTask(dev.Key, ch)
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := layer.Modbus.Servers.NewWriter(tx).Create(ctx, &dev); err != nil {
			return err
		}
		return layer.Task.NewWriter(tx).Create(ctx, &tsk)
	})).To(Succeed())
	return tsk
}

// planAll plans the delete of each id with no effects.
func planAll(
	_ context.Context,
	_ gorp.Snapshot,
	ids []resource.ID,
) ([]resource.ID, gorp.DeleteEffects, error) {
	return ids, gorp.DeleteEffects{}, nil
}

// deleteNone is the Delete of a deleter that stores nothing.
func deleteNone(context.Context, gorp.Tx, []resource.ID, gorp.DeleteEffects) error {
	return nil
}
