// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package read_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Fill", func() {
	var (
		filler                     config.Filler
		number, whole, text, stamp channel.Key
	)
	BeforeEach(func(ctx SpecContext) {
		node := testutil.NewNode(ctx)
		env := racktestutil.OpenServicesOn(ctx, node.DB, node.Identity.HostKey)
		channels := channeltestutil.OpenService(ctx, node, env.Status, env.Group)
		create := func(dt telem.DataType) channel.Key {
			GinkgoHelper()
			ch := channel.Channel{
				Handle:     channeltestutil.UniqueChannelName(),
				DataType: dt,
				Virtual:  true,
			}
			Expect(node.DB.WithTx(ctx, func(tx gorp.Tx) error {
				return channels.NewWriter(tx).Create(ctx, &ch)
			})).To(Succeed())
			return ch.Key()
		}
		number, text = create(telem.Float64T), create(telem.StringT)
		stamp, whole = create(telem.TimestampT), create(telem.Int64T)
		filler = MustSucceed(config.NewFiller(
			ctx, node.DB, channels, set.New(number, whole, text, stamp),
		))
	})
	// fill fills rm, an enabled read of msg, from the channel of each JSON pointer.
	fill := func(
		rm *icd.ReadMessage, msg icd.Message, held map[string]channel.Key,
	) bool {
		return read.Fill(
			rm,
			msg,
			func(pointer string) channel.Key { return held[pointer] },
			filler,
			false,
			make(set.Set[channel.Key]),
		)
	}

	It("Should fill a bound field, and switch off one that no binding names", func() {
		rm := readOf(status, bind(temp, 0))
		Expect(fill(&rm, status, map[string]channel.Key{
			"/temp": number, "/state": text,
		})).To(BeTrue())
		Expect(rm.Bindings).To(Equal([]icd.ReadBinding{bind(temp, number)}))
		Expect(rm.DisabledBindings).To(Equal([]icd.ReadBinding{bind(state, text)}))
	})

	It("Should keep a field that is already switched off", func() {
		rm := readOf(status, bind(temp, number))
		rm.DisabledBindings = []icd.ReadBinding{bind(state, 0)}
		Expect(fill(&rm, status, map[string]channel.Key{"/state": text})).To(BeFalse())
		Expect(rm.DisabledBindings).To(Equal([]icd.ReadBinding{bind(state, 0)}))
	})

	It("Should leave out the time field", func() {
		rm := timed(ts, readOf(status, bind(temp, number)))
		Expect(fill(&rm, status, map[string]channel.Key{"/ts": stamp})).To(BeFalse())
		Expect(rm.DisabledBindings).To(BeEmpty())
	})

	It("Should give a scaled field a channel of any number type, but not text", func() {
		scaled := bind(temp, 0)
		scaled.Scale = new(uuid.New())
		rm := readOf(status, scaled)
		Expect(fill(&rm, status, map[string]channel.Key{"/temp": text})).To(BeFalse())
		Expect(fill(&rm, status, map[string]channel.Key{"/temp": whole})).To(BeTrue())
		Expect(rm.Bindings[0].Channel).To(Equal(whole))
	})

	It("Should leave out a message that is not JSON", func() {
		msg := icd.Message{Key: uuid.New(), Name: "Reading", Payload: icd.Payload{
			Variant: icd.TextPayload{Fields: []icd.TextField{volts}},
		}}
		rm := readOf(msg)
		Expect(fill(&rm, msg, map[string]channel.Key{"": number})).To(BeFalse())
	})
})
