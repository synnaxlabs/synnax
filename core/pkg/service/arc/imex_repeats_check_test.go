// Copyright 2026 Synnax Labs, Inc.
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
	"encoding/json/v2"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Places of the channels that hold one name, in key order: the top level, a folder that
// Arc can read, and a folder that Arc cannot read.
const (
	placeTop        = "top"
	placeReadable   = "readable"
	placeUnreadable = "unreadable"
)

// repeatHolder is a channel that holds a name, with the path that names it.
type repeatHolder struct {
	channel.Channel
	path string
}

// createRepeatHolders creates a channel named name at each of places, in key order.
func createRepeatHolders(
	ctx SpecContext,
	name string,
	places ...string,
) []repeatHolder {
	GinkgoHelper()
	holders := make([]repeatHolder, len(places))
	for i, place := range places {
		holders[i] = repeatHolder{
			Name:        name,
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
			path:        name,
		}
		if place == placeTop {
			continue
		}
		folder := "rf_" + rand.Text()
		if place == placeUnreadable {
			folder = "Stand " + rand.Text()
		}
		g := MustSucceed(groupSvc.CreateOrRetrieve(ctx, folder, resource.TypeChannel))
		holders[i].Group = &g.Key
		holders[i].path = g.Name + "." + name
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		w := channelSvc.NewWriter(tx)
		for i := range holders {
			if err := w.Create(ctx, &holders[i].Channel); err != nil {
				return err
			}
		}
		return nil
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := channelSvc.NewWriter(tx)
			for _, h := range holders {
				if err := w.Delete(ctx, h.Key(), false); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
	})
	for i := 1; i < len(holders); i++ {
		Expect(holders[i].Key()).To(BeNumerically(">", holders[i-1].Key()))
	}
	return holders
}

// importOlderArc imports a v0.62 Arc file of fileType named name that holds raw.
func importOlderArc(ctx SpecContext, fileType, name, raw string) arc.Key {
	GinkgoHelper()
	file := MustSucceed(json.Marshal(map[string]any{
		"version": 4,
		"type":    fileType,
		"name":    name,
		"source": map[string]any{
			"mode": "text",
			"text": map[string]any{"raw": raw},
		},
	}))
	var env imex.Envelope
	Expect(json.Unmarshal(file, &env)).To(Succeed())
	var id resource.ID
	Expect(db.WithTx(ctx, func(tx gorp.Tx) (err error) {
		id, err = imexSvc.Import(ctx, tx, env, imex.ImportOptions{Parent: testParent})
		return err
	})).To(Succeed())
	key := MustSucceed(uuid.Parse(id.Key))
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Delete(ctx, key)
		})).To(Succeed())
	})
	return key
}

// storedText returns the text that the Arc with key holds.
func storedText(ctx SpecContext, key arc.Key) string {
	GinkgoHelper()
	var a arc.Arc
	Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
		To(Succeed())
	return textOf(a.Base()).Materialize().Raw
}

// programReadKeys returns the channels that the functions and nodes of the program of
// automation read.
func programReadKeys(automation arc.AutomationArc) []channel.Key {
	var keys []channel.Key
	for _, f := range automation.Program.Functions {
		for k := range f.Channels.Read {
			keys = append(keys, channel.Key(k))
		}
	}
	for _, n := range automation.Program.Nodes {
		for k := range n.Channels.Read {
			keys = append(keys, channel.Key(k))
		}
	}
	return keys
}

// repeatWarnings returns the warning statuses about the Arc named name, and deletes
// them when the spec ends.
func repeatWarnings(ctx SpecContext, name string) []status.Status[any] {
	GinkgoHelper()
	var all, named []status.Status[any]
	Expect(statusSvc.NewRetrieve[any]().Entries(&all).Exec(ctx, db)).To(Succeed())
	for _, s := range all {
		if s.Name == name && s.Variant == status.VariantWarning {
			named = append(named, s)
		}
	}
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			keys := make([]status.Key, len(named))
			for i, s := range named {
				keys[i] = s.Key
			}
			return statusSvc.NewWriter(tx).Delete(ctx, keys...)
		})).To(Succeed())
	})
	return named
}

// quotedPaths returns a matcher for text that quotes the path of each of holders.
func quotedPaths(holders []repeatHolder) OmegaMatcher {
	matchers := make([]OmegaMatcher, len(holders))
	for i, h := range holders {
		matchers[i] = ContainSubstring(`"` + h.path + `"`)
	}
	return SatisfyAll(matchers...)
}

// noRootError returns a matcher for a compile error that names the path of each of
// holders. With rename, it also offers a folder rename when Arc cannot read a folder of
// one of them.
func noRootError(holders []repeatHolder, rename bool) OmegaMatcher {
	var matchers []OmegaMatcher
	for _, h := range holders {
		matchers = append(matchers, ContainSubstring(h.path))
		if rename && strings.HasPrefix(h.path, "Stand ") {
			matchers = append(matchers, ContainSubstring("rename the folder"))
		}
	}
	return MatchError(SatisfyAll(matchers...))
}

var _ = Describe("Check: a bare name of an older Arc file that several channels hold",
	func() {
		DescribeTable(
			"Should keep the bare name, read the top-level channel, and write one "+
				"warning that names each path",
			func(ctx SpecContext, places ...string) {
				name := channeltestutil.UniqueChannelName()
				holders := createRepeatHolders(ctx, name, places...)
				arcName := "rep_" + rand.Text()
				raw := "func f() f32 { return " + name + " }"
				key := importOlderArc(ctx, "arc", arcName, raw)
				Expect(storedText(ctx, key)).To(Equal(raw))
				reads := programReadKeys(MustSucceed(svc.CompileProgram(ctx, key)))
				Expect(reads).To(ContainElement(holders[0].Key()))
				for _, h := range holders[1:] {
					Expect(reads).ToNot(ContainElement(h.Key()))
				}
				warnings := repeatWarnings(ctx, arcName)
				Expect(warnings).To(HaveLen(1))
				Expect(warnings[0].Description).To(quotedPaths(holders))
			},
			Entry(
				"a folder that Arc cannot read",
				placeTop,
				placeUnreadable,
			),
			Entry("a folder that Arc can read", placeTop, placeReadable),
			Entry("two folders", placeTop, placeReadable, placeUnreadable),
		)

		It("Should write the path of the one channel that holds a bare name, and "+
			"write no warning", func(ctx SpecContext) {
			name := channeltestutil.UniqueChannelName()
			holders := createRepeatHolders(ctx, name, placeReadable)
			arcName := "rep_" + rand.Text()
			key := importOlderArc(
				ctx,
				"arc",
				arcName,
				"func f() f32 { return "+name+" }",
			)
			Expect(storedText(ctx, key)).
				To(Equal("func f() f32 { return " + holders[0].path + " }"))
			Expect(programReadKeys(MustSucceed(svc.CompileProgram(ctx, key)))).
				To(ContainElement(holders[0].Key()))
			Expect(repeatWarnings(ctx, arcName)).To(BeEmpty())
		})

		DescribeTable(
			"Should keep a bare name that only channels in folders hold, refuse to "+
				"build the Arc with each path, and write one warning that names each "+
				"path",
			func(ctx SpecContext, places ...string) {
				name := channeltestutil.UniqueChannelName()
				holders := createRepeatHolders(ctx, name, places...)
				arcName := "rep_" + rand.Text()
				raw := "func f() f32 { return " + name + " }"
				key := importOlderArc(ctx, "arc", arcName, raw)
				Expect(storedText(ctx, key)).To(Equal(raw))
				Expect(svc.CompileProgram(ctx, key)).Error().
					To(noRootError(holders, false))
				warnings := repeatWarnings(ctx, arcName)
				Expect(warnings).To(HaveLen(1))
				Expect(warnings[0].Description).To(quotedPaths(holders))
			},
			Entry("two folders that Arc can read", placeReadable, placeReadable),
			Entry(
				"a folder that Arc cannot read, with the lower key",
				placeUnreadable,
				placeReadable,
			),
			Entry(
				"a folder that Arc cannot read, with the higher key",
				placeReadable,
				placeUnreadable,
			),
		)

		DescribeTable(
			"Should refuse to build an automation that imports a module whose "+
				"bare name only channels in folders hold, with each path and a "+
				"folder rename",
			func(ctx SpecContext, places ...string) {
				name := channeltestutil.UniqueChannelName()
				holders := createRepeatHolders(ctx, name, places...)
				module := "repm_" + strings.ToLower(rand.Text())
				importOlderArc(
					ctx,
					"arc-module",
					module,
					"export func g() f32 { return "+name+" }",
				)
				importer := importOlderArc(
					ctx,
					"arc",
					"rep_"+rand.Text(),
					"import "+module+"\n\nfunc f() f32 { return "+module+".g() }",
				)
				Expect(svc.CompileProgram(ctx, importer)).Error().
					To(noRootError(holders, true))
			},
			Entry("one folder that Arc cannot read", placeUnreadable),
			Entry(
				"a folder that Arc cannot read, with the lower key",
				placeUnreadable,
				placeReadable,
			),
			Entry(
				"a folder that Arc cannot read, with the higher key",
				placeReadable,
				placeUnreadable,
			),
		)

		DescribeTable(
			"Should warn about a bare name that several channels hold when the "+
				"import cannot analyze the text",
			func(ctx SpecContext, module bool) {
				name := channeltestutil.UniqueChannelName()
				holders := createRepeatHolders(ctx, name, placeTop, placeReadable)
				prefix, other := "", "missing_"+strings.ToLower(rand.Text())
				if module {
					m := "repm_" + strings.ToLower(rand.Text())
					importOlderArc(
						ctx,
						"arc-module",
						m,
						"export func h() f32 { return 1.0 }",
					)
					prefix, other = "import "+m+"\n\n", m+".h()"
				}
				arcName := "rep_" + rand.Text()
				raw := prefix + "func f() f32 { return " + name + " + " + other + " }"
				key := importOlderArc(ctx, "arc", arcName, raw)
				Expect(storedText(ctx, key)).To(Equal(raw))
				warnings := repeatWarnings(ctx, arcName)
				Expect(warnings).To(HaveLen(1))
				Expect(warnings[0].Description).To(quotedPaths(holders))
			},
			Entry("a symbol that nothing defines", false),
			Entry("an imported module", true),
		)
	},
)
