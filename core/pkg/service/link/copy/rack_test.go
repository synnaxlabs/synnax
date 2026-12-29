// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package copy_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	linkcopy "github.com/synnaxlabs/synnax/pkg/service/link/copy"
	"github.com/synnaxlabs/synnax/pkg/service/link/copy/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/telem"
)

var _ = Describe("The rack", func() {
	var (
		here testutil.Core
		// line is the key of a link, as a stored config holds it.
		line string
		// coreRack is the rack of the Core itself, not that of its Driver.
		coreRack rack.Key
	)

	BeforeEach(func(ctx SpecContext) {
		here = testutil.Serve(ctx, "Core A")
		line = here.LinkTo(ctx, here, "Core B").String()
		var own rack.Rack
		Expect(here.Rack.NewRetrieve().
			Where(rack.MatchNames(
				fmt.Sprintf("Node %d", here.Rack.EmbeddedKey.Node()),
			)).
			Entry(&own).
			Exec(ctx, here.DB)).To(Succeed())
		coreRack = own.Key
		Expect(coreRack).ToNot(Equal(here.Rack.EmbeddedKey))
	})

	create := func(
		ctx SpecContext,
		typ string,
		on *rack.Key,
		config msgpack.EncodedJSON,
	) task.Key {
		GinkgoHelper()
		t := task.Task{
			Name: "Copy", Type: typ, Rack: on, Config: config,
		}
		Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return here.Task.NewWriter(tx).Create(ctx, &t)
		})).To(Succeed())
		return t.Key
	}

	storedRack := func(ctx SpecContext, key task.Key) *rack.Key {
		GinkgoHelper()
		var t task.Task
		Expect(here.Task.NewRetrieve().
			Where(task.MatchKeys(key)).
			Entry(&t).
			Exec(ctx, here.DB)).To(Succeed())
		return t.Rack
	}

	DescribeTable("Should be that of the Core",
		func(ctx SpecContext, typ string, given func() *rack.Key) {
			key := create(ctx, typ, given(), msgpack.EncodedJSON{"link": line})
			Expect(storedRack(ctx, key)).To(HaveValue(Equal(coreRack)))
		},
		Entry("when a client names the rack of the Driver for a copy", "link_copy",
			func() *rack.Key { return new(here.Rack.EmbeddedKey) }),
		Entry("when a client names no rack for a copy", "link_copy",
			func() *rack.Key { return nil }),
		Entry("when a client names the rack of the Driver for a backup", "link_backup",
			func() *rack.Key { return new(here.Rack.EmbeddedKey) }),
		Entry("when a client names no rack for a backup", "link_backup",
			func() *rack.Key { return nil }),
	)

	It("Should stay through an edit of a task that names a deleted channel", func(
		ctx SpecContext,
	) {
		ch := channel.Channel{Name: "p_01", DataType: telem.Int64T}
		Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return here.Channel.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		key := create(ctx, linkcopy.TaskType, nil, msgpack.EncodedJSON{
			"link": line,
			"sources": []any{map[string]any{
				"item": map[string]any{"type": "channel", "channel": ch.Key()},
			}},
		})
		Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return here.Channel.NewWriter(tx).Delete(ctx, ch.Key(), false)
		})).To(Succeed())
		Expect(here.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := here.Task.NewWriter(tx).Apply(
				ctx,
				key,
				task.NewSetAction(task.SetPayload{
					Path: []string{"config", "keeps_deleted"}, Value: true,
				}),
			)
			return err
		})).To(Succeed())
		Expect(storedRack(ctx, key)).To(HaveValue(Equal(coreRack)))
	})
})
