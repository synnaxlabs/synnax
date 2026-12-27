// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package config_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/kafka"
	kafkaversions "github.com/synnaxlabs/synnax/pkg/service/kafka/versions"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
)

var _ = Describe("InlineReads", func() {
	var (
		db *gorp.DB
		// The fields of the entry that the service moves.
		moved, left, dropped, empty channel.Key
		decoded                     config.Decoded
	)
	BeforeEach(func(ctx SpecContext) {
		db = DeferClose(gorp.Wrap(memkv.New()))
		StartRun(db.Run)
		moved, left, dropped, empty = 1, 2, 3, 0
		svc := MustOpen(config.OpenService(
			ctx,
			config.ServiceConfig[kafka.ScanConfig, *kafka.ScanConfig]{
				DB:          db,
				Type:        kafka.ScanTaskType,
				Ladder:      kafkaversions.ScanConfigLadder,
				SetEntryKey: (*kafka.ScanConfig).SetKey,
				PatchEntry:  (*kafka.ScanConfig).Patch,
				HashEntry:   (*kafka.ScanConfig).HashContent,
				InlineReads: func(*kafka.ScanConfig) []*channel.Key {
					return []*channel.Key{&moved, &left, &dropped, &empty}
				},
			},
		))
		decoded = MustSucceed(svc.Decode(
			ctx, svc.Format().Version, msgpack.EncodedJSON{"rate": 1.0},
		))
	})
	importWith := func(ctx context.Context, move gorp.MoveFunc) error {
		return db.WithTx(ctx, func(tx gorp.Tx) error {
			_, _, err := decoded.Import(ctx, tx, "Scan", imex.ImportOptions{Move: move})
			return err
		})
	}
	target := func(k channel.Key) gorp.Target { return gorp.NewTarget("channel", k) }

	It("Should move, keep, and drop the channels as the move says", func(
		ctx SpecContext,
	) {
		Expect(importWith(ctx, func(
			_ context.Context, _ gorp.Tx, tag uint8, held []gorp.Target,
		) (map[gorp.Target]gorp.Target, error) {
			Expect(tag).To(Equal(channel.DirectionRead.Tag()))
			Expect(held).To(ConsistOf(target(1), target(2), target(3)))
			return map[gorp.Target]gorp.Target{
				target(1): target(10),
				target(3): {},
			}, nil
		})).To(Succeed())
		Expect([]channel.Key{moved, left, dropped, empty}).
			To(Equal([]channel.Key{10, 2, 0, 0}))
	})

	It("Should change no channel with no move", func(ctx SpecContext) {
		Expect(importWith(ctx, nil)).To(Succeed())
		Expect([]channel.Key{moved, left, dropped, empty}).
			To(Equal([]channel.Key{1, 2, 3, 0}))
	})

	It("Should fail with the error of the move", func(ctx SpecContext) {
		errMove := errors.New("no move")
		Expect(importWith(ctx, func(
			context.Context, gorp.Tx, uint8, []gorp.Target,
		) (map[gorp.Target]gorp.Target, error) {
			return nil, errMove
		})).To(MatchError(errMove))
	})
})
