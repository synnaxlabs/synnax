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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

// writeTaredTask stores a task in tx whose only link to ch is a tare. A delete of ch
// removes the tare from the task.
func writeTaredTask(
	ctx context.Context,
	layer *service.Layer,
	tx gorp.Tx,
	ch channel.Key,
) (task.Task, error) {
	t := task.Task{
		Name:   "Tared inputs " + uuid.New().String(),
		Type:   "modbus_read",
		Config: msgpack.EncodedJSON{"channels": []any{}},
	}
	w := layer.Task.NewWriter(tx)
	if err := w.Create(ctx, &t); err != nil {
		return t, err
	}
	return t, w.Tare(ctx, t.Key, []task.Tare{{Channel: ch, Offset: 1}}, nil)
}

func createTaredTask(
	ctx context.Context,
	layer *service.Layer,
	db *gorp.DB,
	ch channel.Key,
) task.Task {
	GinkgoHelper()
	var t task.Task
	Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
		t, err = writeTaredTask(ctx, layer, tx, ch)
		return err
	})).To(Succeed())
	return t
}

// taredChannelsOf returns the channels that the task with key k has a tare for.
func taredChannelsOf(
	ctx context.Context,
	layer *service.Layer,
	db *gorp.DB,
	k task.Key,
) []channel.Key {
	GinkgoHelper()
	var t task.Task
	Expect(layer.Task.NewRetrieve().
		Where(task.MatchKeys(k)).
		Entry(&t).
		Exec(ctx, db)).To(Succeed())
	return lo.Map(t.Tares, func(r task.Tare, _ int) channel.Key { return r.Channel })
}
