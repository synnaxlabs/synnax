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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/framer"
	disttestutil "github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/arc/drift"
	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// pickUpgrade upgrades calculations whose outputs have the index that a v0.62 Core gave
// them, and tells the clock that a record on such an index moves to.
type pickUpgrade struct {
	alamos.Instrumentation
	db       *gorp.DB
	framer   *framer.Service
	channels *channel.Service
	statuses *status.Service
	svc      *calculation.Service
	// errorHandler is the error handler of the upgrade, or nil for its default.
	errorHandler func(error)
	// holders is a table of records that each hold a channel. It has the record type of
	// another table, since the store encodes only types with a generated codec.
	holders *gorp.Table[drift.Key, *drift.Record]
}

// pickHolderReference is the reference of pickUpgrade.holders to a channel.
var pickHolderReference = gorp.ReferenceID{Table: "pick_holder", Name: "reads"}

func openPickUpgrade(
	ctx context.Context,
	node disttestutil.Node,
	channels *channel.Service,
	statuses *status.Service,
	svc *calculation.Service,
) pickUpgrade {
	GinkgoHelper()
	type config = gorp.KeyReferenceConfig[drift.Key, *drift.Record, channel.Key]
	holders := MustOpen(gorp.OpenTable(
		ctx,
		gorp.TableConfig[drift.Key, *drift.Record]{
			DB:   node.DB,
			Name: pickHolderReference.Table,
			References: []gorp.Reference[drift.Key, *drift.Record]{
				gorp.NewKeyReference(config{
					Name:     pickHolderReference.Name,
					Table:    "channel",
					OnDelete: gorp.Weak,
					Kind:     gorp.Use,
					Targets:  func(r *drift.Record) []channel.Key { return r.Reads },
					Retarget: func(
						_ context.Context,
						_ gorp.Tx,
						r *drift.Record,
						to map[channel.Key]channel.Key,
					) error {
						for i, k := range r.Reads {
							if t, ok := to[k]; ok {
								r.Reads[i] = t
							}
						}
						return nil
					},
				}),
			},
		},
	))
	return pickUpgrade{
		db:       node.DB,
		framer:   node.Framer,
		channels: channels,
		statuses: statuses,
		svc:      svc,
		holders:  holders,
	}
}

// create creates a calculation of expression with no primary input, whose output has
// the name out and no index.
func (u pickUpgrade) create(
	ctx context.Context,
	expression string,
) (out channel.Channel, c calculation.Calculation) {
	GinkgoHelper()
	c.Expression = expression
	Expect(u.db.WithTx(ctx, func(tx gorp.Tx) error {
		outs, err := u.svc.NewWriter(tx).CreateOutput(
			ctx,
			&c,
			channel.Channel{Handle: "out"},
		)
		if err != nil {
			return err
		}
		out = outs[0]
		return nil
	})).To(Succeed())
	return out, c
}

// hold gives out an index as a v0.62 Core did, a free virtual channel, and returns the
// key of a new record that holds the index.
func (u pickUpgrade) hold(ctx context.Context, out channel.Channel) drift.Key {
	GinkgoHelper()
	idx := channel.Channel{
		Handle:     out.Handle + "_time",
		DataType: telem.Float32T,
		Virtual:  true,
		RawKey:   channel.FreeKey,
	}
	holder := drift.Record{Task: uuid.New()}
	Expect(u.db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := u.channels.NewWriter(tx).Create(ctx, &idx); err != nil {
			return err
		}
		idx.DataType = telem.TimestampT
		channeltestutil.StageIndexFacts(ctx, tx, idx.Key(), out.Key())
		if err := gorp.WrapWriter[channel.Key, *channel.Channel](tx).
			Set(ctx, &idx); err != nil {
			return err
		}
		holder.Reads = []channel.Key{idx.Key()}
		return u.holders.NewCreate().Entry(&holder).Exec(ctx, tx)
	})).To(Succeed())
	return holder.Task
}

// run upgrades the store.
func (u pickUpgrade) run(ctx context.Context) error {
	return gorp.Migrate(ctx, gorp.MigrateConfig{
		DB:              u.db,
		Namespace:       "pick_check",
		Migrations:      []gorp.Migration{u.migration()},
		Instrumentation: u.Instrumentation,
	})
}

// migration returns the upgrade, for which each record of holders is a view.
func (u pickUpgrade) migration() gorp.Migration {
	return u.svc.ClockMigration(calculation.ClockMigrationConfig{
		Status:       u.statuses,
		Framer:       u.framer,
		ErrorHandler: u.errorHandler,
		Views:        set.New(pickHolderReference),
	})
}

// index returns the index that ch had in v0.62.
func (u pickUpgrade) index(ctx context.Context, ch channel.Channel) channel.Key {
	GinkgoHelper()
	return MustSucceed(
		channel.IndexFactsOf(ctx, u.db, channel.Keys{ch.Key()}),
	)[ch.Key()].Index
}

// held returns the channel that the record with key holds.
func (u pickUpgrade) held(ctx context.Context, key drift.Key) channel.Key {
	GinkgoHelper()
	var r drift.Record
	Expect(gorp.BindValue(u.holders.NewRetrieve().
		Where(gorp.MatchKeys[drift.Key, *drift.Record](key)), &r).
		Exec(ctx, u.db)).To(Succeed())
	Expect(r.Reads).To(HaveLen(1))
	return r.Reads[0]
}

// primary returns the primary input that the store holds for the calculation with key.
func (u pickUpgrade) primary(
	ctx context.Context,
	key calculation.Key,
) *channel.Key {
	GinkgoHelper()
	var c calculation.Calculation
	Expect(u.svc.NewRetrieve().
		Where(calculation.MatchKeys(key)).
		Entry(&c).
		Exec(ctx, u.db)).To(Succeed())
	return c.Primary
}

// storeV062 stores one float32 sample of data at each of stamps as a v0.62 Core did, on
// the clock of its index.
func storeV062(
	ctx context.Context,
	db *cesium.DB,
	index channel.Key,
	data channel.Key,
	stamps []telem.TimeStamp,
) {
	GinkgoHelper()
	clock, key := uint32(index), uint32(data)
	keys := []cesium.ChannelKey{clock, key}
	w := MustSucceed(db.OpenWriter(ctx, cesium.WriterConfig{
		Channels: keys,
		Types: map[cesium.ChannelKey]telem.DataType{
			clock: telem.TimestampT,
			key:   telem.Float32T,
		},
		Clock: clock,
		Start: stamps[0],
	}))
	MustSucceed2(w.Write(ctx, telem.MultiFrame(keys, []telem.Series{
		telem.NewSeries(stamps),
		telem.MakeSeries(telem.Float32T, len(stamps)),
	}), nil))
	MustSucceed2(w.Commit(ctx, nil))
	Expect(w.Close(ctx)).To(Succeed())
}
