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
	"context"
	"crypto/rand"
	"encoding/json/v2"
	"fmt"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/group"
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
func importOlderArc(ctx context.Context, fileType, name, raw string) arc.Key {
	GinkgoHelper()
	return importArc(ctx, 4, fileType, name, raw)
}

// importArc imports a file of version and fileType that holds an Arc named name with
// the text raw. It deletes the Arc when the spec ends.
func importArc(
	ctx context.Context,
	version imex.Version,
	fileType, name, raw string,
) arc.Key {
	GinkgoHelper()
	file := MustSucceed(json.Marshal(map[string]any{
		"version": version,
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

// createIn creates a virtual float32 channel named name in the top-level folder named
// folder, or at the top level when folder is empty.
func createIn(ctx context.Context, folder, name string) channel.Channel {
	GinkgoHelper()
	ch := channel.Channel{
		Name:        name,
		DataType:    telem.Float32T,
		Virtual:     true,
		Leaseholder: node.KeyFree,
	}
	if folder != "" {
		f := MustSucceed(groupSvc.CreateOrRetrieve(ctx, folder, resource.TypeChannel))
		ch.Group = &f.Key
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		return channelSvc.NewWriter(tx).Create(ctx, &ch)
	})).To(Succeed())
	return ch
}

// createNested creates a top-level virtual float32 channel named top and one named
// nested in folder. It deletes both when the spec ends.
func createNested(
	ctx SpecContext,
	top, nested string,
	folder group.Key,
) (channel.Channel, channel.Channel) {
	GinkgoHelper()
	chs := []channel.Channel{
		{Name: top, DataType: telem.Float32T, Virtual: true, Leaseholder: node.KeyFree},
		{
			Name:        nested,
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
			Group:       &folder,
		},
	}
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		w := channelSvc.NewWriter(tx)
		for i := range chs {
			if err := w.Create(ctx, &chs[i]); err != nil {
				return err
			}
		}
		return nil
	})).To(Succeed())
	DeferCleanup(func(ctx SpecContext) {
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			w := channelSvc.NewWriter(tx)
			for _, k := range channel.KeysFromChannels(chs) {
				if err := w.Delete(ctx, k, false); err != nil {
					return err
				}
			}
			return nil
		})).To(Succeed())
	})
	return chs[0], chs[1]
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

// folderOf returns the folder of h, or "" when h is a top-level channel.
func folderOf(h repeatHolder) string {
	if h.path == h.Name {
		return ""
	}
	return strings.TrimSuffix(h.path, "."+h.Name)
}

// foldersOf returns the folder of each of holders that is not a top-level channel.
func foldersOf(holders []repeatHolder) []string {
	var folders []string
	for _, h := range holders {
		if folder := folderOf(h); folder != "" {
			folders = append(folders, folder)
		}
	}
	return folders
}

// guardHint is the hint of a guard error of a stored compile.
const guardHint = "open it in the editor to see the channel and how to fix it"

// compileText returns a matcher for the error of a stored compile that holds each of
// texts. A stored compile has no one subject, so the error names none of folders and
// offers no folder rename.
func compileText(folders []string, texts ...OmegaMatcher) OmegaMatcher {
	matchers := make([]OmegaMatcher, 0, 1+len(texts)+len(folders))
	matchers = append(matchers, Not(ContainSubstring("rename the folder")))
	matchers = append(matchers, texts...)
	for _, folder := range folders {
		matchers = append(matchers, Not(ContainSubstring(folder)))
	}
	return MatchError(SatisfyAll(matchers...))
}

// storedHint returns a matcher for the error of a stored compile of a text that reads
// the bare name name, which only channels in folders hold.
func storedHint(name string, folders ...string) OmegaMatcher {
	return compileText(folders, ContainSubstring(fmt.Sprintf(
		"channels in folders have the name %q. read one by its path",
		name,
	)))
}

// storedGuard returns a matcher for the error of a stored compile of a text that reads
// by the bare name name a listed channel in a folder that Arc cannot read by its path.
// top is whether a top-level channel has the name.
func storedGuard(name string, top bool, folders ...string) OmegaMatcher {
	text := fmt.Sprintf(
		"%q read a channel in a folder that Arc cannot read by its path, but a "+
			"bare name now reads only a channel that is not in a folder",
		name,
	)
	suffix := text + ", and no such channel has the name"
	match := ContainSubstring(suffix)
	if top {
		match = SatisfyAll(ContainSubstring(text), Not(ContainSubstring(suffix)))
	}
	return compileText(folders, match, ContainSubstring(guardHint))
}

// storedMoved returns a matcher for the error of a stored compile of a text whose bare
// name name now reads a top-level channel in place of a listed channel in a folder.
func storedMoved(name string, folders ...string) OmegaMatcher {
	return compileText(
		folders,
		ContainSubstring(fmt.Sprintf(
			"%q now reads a channel that is not in a folder, but it read a channel in "+
				"a folder before",
			name,
		)),
		ContainSubstring(guardHint),
	)
}

// expectRepeatWarning expects warnings to hold one warning that names the bare name of
// holders and none of their folders.
func expectRepeatWarning(warnings []status.Status[any], holders []repeatHolder) {
	GinkgoHelper()
	Expect(warnings).To(HaveLen(1))
	text := warnings[0].Message + "\n" + warnings[0].Description
	Expect(text).To(ContainSubstring(holders[0].Name))
	for _, folder := range foldersOf(holders) {
		Expect(text).ToNot(ContainSubstring(folder))
	}
}

var _ = Describe("Check: a bare name of an older Arc file that several channels hold",
	func() {
		DescribeTable(
			"Should keep the bare name, read the top-level channel, and write one "+
				"warning that names no folder",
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
				expectRepeatWarning(repeatWarnings(ctx, arcName), holders)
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
				"build the Arc with no folder named, and write one warning that names "+
				"no folder",
			func(ctx SpecContext, places ...string) {
				name := channeltestutil.UniqueChannelName()
				holders := createRepeatHolders(ctx, name, places...)
				arcName := "rep_" + rand.Text()
				raw := "func f() f32 { return " + name + " }"
				key := importOlderArc(ctx, "arc", arcName, raw)
				Expect(storedText(ctx, key)).To(Equal(raw))
				Expect(svc.CompileProgram(ctx, key)).Error().
					To(storedHint(name, foldersOf(holders)...))
				expectRepeatWarning(repeatWarnings(ctx, arcName), holders)
			},
			Entry("two folders that Arc can read", placeReadable, placeReadable),
			Entry(
				"two folders that Arc cannot read",
				placeUnreadable,
				placeUnreadable,
			),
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
				"bare name only channels in folders hold, with no folder named",
			func(ctx SpecContext, listed bool, places ...string) {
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
				want := storedHint(name, foldersOf(holders)...)
				if listed {
					want = storedGuard(name, false, foldersOf(holders)...)
				}
				Expect(svc.CompileProgram(ctx, importer)).Error().To(want)
			},
			Entry("one folder that Arc cannot read", true, placeUnreadable),
			Entry(
				"two folders that Arc cannot read",
				false,
				placeUnreadable,
				placeUnreadable,
			),
			Entry(
				"a folder that Arc cannot read, with the lower key",
				false,
				placeUnreadable,
				placeReadable,
			),
			Entry(
				"a folder that Arc cannot read, with the higher key",
				false,
				placeReadable,
				placeUnreadable,
			),
		)

		It("Should refuse the bare name of a listed channel in a folder that Arc "+
			"cannot read when a top-level channel takes the name, with no folder "+
			"named", func(ctx SpecContext) {
			name := channeltestutil.UniqueChannelName()
			holders := createRepeatHolders(ctx, name, placeUnreadable)
			key := importOlderArc(
				ctx,
				"arc",
				"rep_"+rand.Text(),
				"func f() f32 { return "+name+" }",
			)
			Expect(svc.CompileProgram(ctx, key)).Error().
				To(storedGuard(name, false, foldersOf(holders)...))
			createRepeatHolders(ctx, name, placeTop)
			Expect(svc.CompileProgram(ctx, key)).Error().
				To(storedGuard(name, true, foldersOf(holders)...))
		})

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
				expectRepeatWarning(repeatWarnings(ctx, arcName), holders)
			},
			Entry("a symbol that nothing defines", false),
			Entry("an imported module", true),
		)
	},
)
