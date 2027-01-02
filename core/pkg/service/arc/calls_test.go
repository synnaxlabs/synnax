// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package arc_test

import (
	"crypto/rand"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Import of a call that only the compiler can write", func() {
	It("Should store equal text with no warning", func(ctx SpecContext) {
		x, y := createIn(ctx, "", "calls_eq_x"), createIn(ctx, "", "calls_eq_y")
		name := "calls_" + rand.Text()
		key := importOlderArc(
			ctx, "arc-automation", name, x.Name+" -> write(channel="+y.Name+")\n",
		)
		Expect(storedText(ctx, key)).To(Equal(x.Name + " -> " + y.Name + "\n"))
		Expect(repeatWarnings(ctx, name)).To(BeEmpty())
	})

	DescribeTable("Should first upgrade the names in the call",
		func(ctx SpecContext, format, expected string) {
			tag := "calls" + rand.Text()
			x, y := createIn(ctx, "", tag+"-x"), createIn(ctx, "", tag+"-y")
			names := strings.NewReplacer("X", x.Name, "Y", y.Name)
			key := importOlderArc(
				ctx, "arc-automation", "calls_"+rand.Text(), names.Replace(format),
			)
			Expect(storedText(ctx, key)).To(Equal(names.Replace(expected)))
		},
		Entry("a write to a channel with a dash",
			"X -> write(channel=Y)\n", "'X' -> 'Y'\n"),
		Entry("a read of a channel with a dash",
			"on(channel=X) -> Y\n", "'X' -> 'Y'\n"),
		Entry("a variable with the name struct",
			"struct := 5.0\nX -> write(channel=Y)\n", "struct_1 := 5.0\n'X' -> 'Y'\n"),
	)

	It("Should store the closest text and warn when none is equal", func(
		ctx SpecContext,
	) {
		x, y := createIn(ctx, "", "calls_near_x"), createIn(ctx, "", "calls_near_y")
		name := "calls_" + rand.Text()
		key := importOlderArc(
			ctx, "arc-automation", name,
			y.Name+" -> on(channel="+x.Name+") -> "+y.Name+"\n",
		)
		Expect(storedText(ctx, key)).
			To(ContainSubstring("newest_f32(c=" + x.Name + ") -> " + y.Name))
		Expect(repeatWarnings(ctx, name)).To(HaveExactElements(SatisfyAll(
			HaveField("Message", "Check this Arc"),
			HaveField("Description", ContainSubstring(
				"only the newest value of `"+x.Name+"`",
			)),
		)))
	})

	DescribeTable("Should warn only about what an Arc does in another way",
		func(calls arc.Calls, message string, description types.GomegaMatcher) {
			gotMessage, gotDescription := calls.Warning()
			Expect(gotMessage).To(Equal(message))
			Expect(gotDescription).To(description)
		},
		Entry("nothing", arc.Calls{Changed: true, Compares: true}, "", BeEmpty()),
		Entry(
			"a call that stays",
			arc.Calls{Kept: []string{"gt", "on"}},
			"Change this Arc by hand",
			And(
				ContainSubstring("Its text calls `gt` and `on`"),
				ContainSubstring("one value for each batch, not one for each sample"),
			),
		),
		Entry(
			"a write where the flow cannot split",
			arc.Calls{Unsplit: []string{"y"}},
			"Change this Arc by hand",
			And(
				ContainSubstring("Its text calls `write` for `y`"),
				ContainSubstring("Write two flows"),
				Not(ContainSubstring("no type")),
			),
		),
		Entry("both kinds, with two channels",
			arc.Calls{Newest: []string{"a", "b"}, Counts: []string{"c"}},
			"Check this Arc",
			And(
				ContainSubstring("newest value of `a` and `b`"),
				ContainSubstring("The samples in `c` stay the same"),
			),
		),
	)
})

var _ = Describe("NewStoredSymbols", func() {
	It("Should let text call a function that only the compiler can call now", func() {
		var callable []string
		for _, s := range arc.NewStoredSymbols() {
			if !s.Internal {
				callable = append(callable, s.Name)
			}
		}
		Expect(callable).To(ContainElements("on", "write", "gt"))
	})
})

var _ = Describe("ConvertCalls", func() {
	var x, high channel.Channel
	BeforeEach(func(ctx SpecContext) {
		tag := rand.Text()
		chs := []channel.Channel{
			{Name: "convert_x_" + tag, Virtual: true, DataType: telem.Float32T},
			{Name: "convert_high_" + tag, Virtual: true, DataType: telem.BooleanT},
		}
		createChannels(ctx, chs)
		x, high = chs[0], chs[1]
	})
	stored := func(raw string) arc.Base {
		b := textArc(raw)
		b.Name = "convert_" + rand.Text()
		return b
	}

	It("Should not change a graph", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		a := newAutomation(pipeBase("convert_graph", x.Key(), x.Key()))
		Expect(svc.ConvertCalls(ctx, tx, &a)).To(Equal(arc.Calls{}))
		Expect(graphOf(a.Base()).Nodes).To(HaveLen(2))
	})

	It("Should not change text that does not parse", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		raw := x.Name + " -> gt(b=5 -> " + high.Name
		a := newAutomation(stored(raw))
		Expect(svc.ConvertCalls(ctx, tx, &a)).To(Equal(arc.Calls{}))
		Expect(textOf(a.Base()).Materialize().Raw).To(Equal(raw))
	})

	It("Should convert the text of a module", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		m := newModule(stored(
			"export stage s() {\n    " + x.Name + " -> gt(b=5) -> " + high.Name + "\n}\n",
		))
		calls := MustSucceed(svc.ConvertCalls(ctx, tx, &m))
		Expect(calls).To(Equal(arc.Calls{Changed: true, Compares: true}))
		Expect(textOf(m.Base()).Materialize().Raw).
			ToNot(ContainSubstring("-> gt("))
	})

	DescribeTable("Should compare in the units that the Arc reads its channels in",
		func(ctx SpecContext, ignore bool, declared string) {
			ch := []channel.Channel{{
				Name:     "convert_bar_" + rand.Text(),
				Virtual:  true,
				DataType: telem.Float32T,
				Units:    map[channel.UnitKey]string{0: "bar"},
			}}
			createChannels(ctx, ch)
			b := stored(ch[0].Name + " -> gt(b=5) -> " + high.Name + "\n")
			if ignore {
				b.Units = []channel.UnitUse{{
					Channel: ch[0].Key(), Unit: channel.UnitKey(telem.UnknownUnit),
				}}
			}
			a := newAutomation(b)
			// createDeleted opens a transaction, and the DB allows one at a time.
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				calls, err := svc.ConvertCalls(ctx, tx, &a)
				Expect(calls).To(Equal(arc.Calls{Changed: true, Compares: true}))
				return err
			})).To(Succeed())
			Expect(textOf(a.Base()).Materialize().Raw).
				To(ContainSubstring(declared))
			a = createDeleted(ctx, a)
			Expect(svc.CompileProgram(ctx, a.Base().Key)).
				To(HaveField("Program", Not(BeNil())))
		},
		Entry("a unit", false, "func gt_f32(b f32 bar) {a f32 bar} bool"),
		Entry("a unit that the Arc ignores", true, "func gt_f32(b f32) {a f32} bool"),
	)

	It("Should report a comparison in a module that the Arc imports", func(
		ctx SpecContext,
	) {
		b := stored(
			"export stage s() {\n    " + x.Name + " -> gt(b=5) -> " + high.Name + "\n}\n",
		)
		m := createDeleted(ctx, newModule(b))
		tx := DeferClose(db.OpenTx())
		name := m.Base().Name
		a := newAutomation(stored(
			"import " + name + "\n\n" + x.Name + " > 1 => " + name + ".s()\n",
		))
		Expect(svc.ConvertCalls(ctx, tx, &a)).To(Equal(arc.Calls{Compares: true}))
	})

	It("Should read a module that has no handle yet", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		b := stored(
			"export stage s() {\n    " + x.Name + " -> gt(b=5) -> " + high.Name + "\n}\n",
		)
		root := rootFolder(ctx, tx).Key
		b.Key, b.Name, b.Folder = uuid.New(), "calls_no_handle", &root
		m := newModule(b)
		Expect(gorp.WrapWriter[arc.Key, *arc.Arc](tx).Set(ctx, &m)).To(Succeed())
		a := newAutomation(stored(
			"import calls_no_handle\n\n" + x.Name + " > 1 => calls_no_handle.s()\n",
		))
		Expect(svc.ConvertCalls(ctx, tx, &a)).To(Equal(arc.Calls{Compares: true}))
	})
})

var _ = Describe("DisableAutoStart", func() {
	// create stores an Arc whose task is on the rack with key.
	create := func(ctx SpecContext, key rack.Key, starts bool) arc.Key {
		GinkgoHelper()
		b := textArc("")
		b.Name = "held_" + rand.Text()
		a := createDeleted(ctx, newAutomation(b))
		Expect(write(ctx, func(w arc.Writer) error {
			_, err := w.UpdateTask(ctx, a.Base().Key, arc.TaskUpdate{
				Rack: new(key), AutoStart: new(starts),
			})
			return err
		})).To(Succeed())
		return a.Base().Key
	}

	DescribeTable("Should turn off the automatic start of a task on a Driver, and "+
		"report only a task that it changed",
		func(ctx SpecContext, starts bool) {
			key := create(ctx, testRack.Key, starts)
			tx := DeferClose(db.OpenTx())
			Expect(svc.DisableAutoStart(ctx, tx, key, rackSvc)).To(Equal(starts))
			Expect(svc.AutoStarts(ctx, tx, key)).To(BeEmpty())
		},
		Entry("that starts by itself", true),
		Entry("that a person starts", false),
	)

	It("Should keep the automatic start of a task on a Core", func(ctx SpecContext) {
		core := MustSucceed(rackSvc.RetrieveOrCreateEmbedded(
			ctx, rack.CoreName(testRack.Key.Node()),
		))
		key := create(ctx, core.Key, true)
		tx := DeferClose(db.OpenTx())
		Expect(svc.DisableAutoStart(ctx, tx, key, rackSvc)).To(BeFalse())
		Expect(svc.AutoStarts(ctx, tx, key)).To(HaveLen(1))
	})

	It("Should report no change for an Arc that has no task", func(ctx SpecContext) {
		tx := DeferClose(db.OpenTx())
		Expect(svc.DisableAutoStart(ctx, tx, uuid.New(), rackSvc)).To(BeFalse())
	})
})
