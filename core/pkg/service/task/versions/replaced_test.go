// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions_test

import (
	"slices"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	. "github.com/synnaxlabs/alamos/testutil"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/task/versions"
	v4 "github.com/synnaxlabs/synnax/pkg/service/task/versions/v4"
	"github.com/synnaxlabs/x/encoding/msgpack"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/testutil/memkv"
	"go.uber.org/zap/zapcore"
)

// writeConfig is a config with outputs.
type writeConfig struct {
	Key     uuid.UUID
	Outputs []versions.Output
}

func (c writeConfig) GorpKey() uuid.UUID { return c.Key }

var _ = Describe("DisableReplaced", func() {
	var db *gorp.DB
	BeforeEach(func() {
		db = DeferClose(gorp.Wrap(memkv.New(), gorp.WithCodec(msgpack.Codec)))
	})

	off := func(o versions.Output) versions.Output {
		o.Disabled = true
		return o
	}
	a := versions.Output{Name: "DAC0", Command: 1}
	b := versions.Output{Name: "DAC1", Command: 1}
	c := versions.Output{Name: "FIO0", Command: 1}
	other := versions.Output{Name: "FIO1", Command: 2}
	free := versions.Output{Name: "ao0"}

	DescribeTable("The stored outputs", func(
		ctx SpecContext, stored, want []versions.Output, logged []any,
	) {
		key := uuid.New()
		Expect(gorp.WrapWriter[uuid.UUID, *writeConfig](db).
			Set(ctx, &writeConfig{Key: key, Outputs: stored})).To(Succeed())
		Expect(gorp.WrapWriter[v4.Key, *v4.Task](db).
			Set(ctx, &v4.Task{Key: key, Name: "Valves"})).To(Succeed())
		ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return versions.DisableReplaced(
				ctx, tx, ins,
				func(c *writeConfig) []versions.Output { return c.Outputs },
				func(c *writeConfig, i int) { c.Outputs[i].Disabled = true },
			)
		})).To(Succeed())
		var got writeConfig
		Expect(gorp.BindValue(
			gorp.NewRetrieve[uuid.UUID, *writeConfig]().
				Where(gorp.MatchKeys[uuid.UUID, *writeConfig](key)),
			&got,
		).Exec(ctx, db)).To(Succeed())
		Expect(got.Outputs).To(Equal(want))
		if logged == nil {
			Expect(logs.All()).To(BeEmpty())
			return
		}
		Expect(logs.All()).To(HaveLen(1))
		Expect(logs.All()[0].ContextMap()).To(SatisfyAll(
			HaveKeyWithValue("task", "Valves"),
			HaveKeyWithValue("outputs", logged),
		))
	},
		Entry("keep the last of a command",
			[]versions.Output{a, b, other, c},
			[]versions.Output{off(a), off(b), other, c},
			[]any{"DAC0", "DAC1"},
		),
		Entry("do not count a disabled one",
			[]versions.Output{a, off(b)},
			[]versions.Output{a, off(b)},
			nil,
		),
		Entry("log only what was on",
			[]versions.Output{off(a), b, c},
			[]versions.Output{off(a), off(b), c},
			[]any{"DAC1"},
		),
		Entry("stay when none share a command",
			[]versions.Output{a, other},
			[]versions.Output{a, other},
			nil,
		),
		Entry("stay when they have no command",
			[]versions.Output{free, free},
			[]versions.Output{free, free},
			nil,
		),
	)

	It("Should log the key of a config whose task is gone", func(ctx SpecContext) {
		key := uuid.New()
		Expect(gorp.WrapWriter[uuid.UUID, *writeConfig](db).
			Set(ctx, &writeConfig{Key: key, Outputs: []versions.Output{a, b}})).
			To(Succeed())
		ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return versions.DisableReplaced(
				ctx, tx, ins,
				func(c *writeConfig) []versions.Output { return c.Outputs },
				func(c *writeConfig, i int) { c.Outputs[i].Disabled = true },
			)
		})).To(Succeed())
		Expect(logs.All()).To(HaveLen(1))
		Expect(logs.All()[0].ContextMap()).
			To(HaveKeyWithValue("task", key.String()))
	})
})

var _ = Describe("ImportReplaced", func() {
	on := []versions.Output{
		{
			Name:    "DAC0",
			Command: 1,
		},
		{Name: "FIO1", Command: 2},
		{Name: "DAC1", Command: 1},
	}
	DescribeTable(
		"The outputs of a file",
		func(
			ctx SpecContext, older bool, outputs []versions.Output, disabled []int, told string,
		) {
			ins, logs := ObservedInstrumentation(zapcore.WarnLevel)
			c := &writeConfig{Outputs: slices.Clone(outputs)}
			importEntry := versions.ImportReplaced(
				nil, ins,
				func(c *writeConfig) []versions.Output { return c.Outputs },
				func(c *writeConfig, i int) { c.Outputs[i].Disabled = true },
			)
			Expect(importEntry(
				ctx, nil, "Valves", imex.ImportOptions{}, older, c,
			)).To(Succeed())
			want := slices.Clone(outputs)
			for _, i := range disabled {
				want[i].Disabled = true
			}
			Expect(c.Outputs).To(Equal(want))
			if told == "" {
				Expect(logs.All()).To(BeEmpty())
				return
			}
			Expect(logs.All()).To(HaveLen(1))
			Expect(logs.All()[0].Message).
				To(Equal("Imported a task with some outputs disabled"))
			Expect(logs.All()[0].ContextMap()).To(SatisfyAll(
				HaveKeyWithValue("name", "Valves"),
				HaveKeyWithValue(
					"description",
					ContainSubstring("disabled: "+told+". "),
				),
			))
		},
		Entry(
			"keep the last of a command in an older file",
			true,
			on,
			[]int{0},
			"DAC0",
		),
		Entry("stay in an older file with no shared command", true, on[:2], nil, ""),
		Entry("stay in a file of the latest version", false, on, nil, ""),
	)
})
