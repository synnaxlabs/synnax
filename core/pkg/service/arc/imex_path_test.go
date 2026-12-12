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
	"strings"
	"sync"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/arc/text"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/synnax/pkg/service/actions"
	"github.com/synnaxlabs/synnax/pkg/service/arc"
	"github.com/synnaxlabs/synnax/pkg/service/arc/versions"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ImEx paths", func() {
	// createIn creates a channel named name in the top-level folder named folder, or at
	// the top level when folder is empty.
	createIn := func(ctx context.Context, folder, name string) channel.Channel {
		GinkgoHelper()
		ch := channel.Channel{
			Name:        name,
			DataType:    telem.Float32T,
			Virtual:     true,
			Leaseholder: node.KeyFree,
		}
		if folder != "" {
			f := MustSucceed(
				groupSvc.CreateOrRetrieve(ctx, folder, resource.TypeChannel),
			)
			ch.Group = &f.Key
		}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return channelSvc.NewWriter(tx).Create(ctx, &ch)
		})).To(Succeed())
		return ch
	}
	// importText imports a file of version, with the file type fileType, that holds an
	// Arc named name with the text raw, and returns the Arc that the Core stored.
	importText := func(
		ctx context.Context,
		version imex.Version,
		fileType, name, raw string,
	) arc.Base {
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
			id, err = imexSvc.Import(
				ctx,
				tx,
				env,
				imex.ImportOptions{Parent: testParent},
			)
			return err
		})).To(Succeed())
		key := MustSucceed(uuid.Parse(id.Key))
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, key)
			})).To(Succeed())
		})
		var a arc.Arc
		Expect(svc.NewRetrieve().Where(arc.MatchKeys(key)).Entry(&a).Exec(ctx, db)).
			To(Succeed())
		return a.Base()
	}
	rawOf := func(b arc.Base) string {
		GinkgoHelper()
		return textOf(b).Materialize().Raw
	}
	// storedGuard returns the stored compile error of a text that reads by name a kept
	// channel in a folder that Arc cannot read by its path. topLevel is whether a
	// channel that is not in a folder has the name.
	storedGuard := func(name string, topLevel bool) string {
		guard := `"` + name + `" read a channel in a folder that Arc cannot read by ` +
			`its path, but a bare name now reads only a channel that is not in a folder`
		if !topLevel {
			guard += ", and no such channel has the name"
		}
		return guard + "\n  note: open it in the editor to see the channel and how " +
			"to fix it"
	}
	// warnings returns the description of each warning status named name.
	warnings := func(ctx context.Context, name string) []string {
		GinkgoHelper()
		var statuses []status.Status[any]
		Expect(statusSvc.NewRetrieve[any]().
			Where(status.MatchNames[any](name)).
			Where(status.MatchVariants[any](status.VariantWarning)).
			Entries(&statuses).
			Exec(ctx, db)).To(Succeed())
		descriptions := make([]string, len(statuses))
		for i, s := range statuses {
			descriptions[i] = s.Description
		}
		return descriptions
	}

	It("Should write the path of a channel in a folder that an older file reads by a "+
		"bare name", func(ctx SpecContext) {
		folder, name := "plant_"+rand.Text(), channeltestutil.UniqueChannelName()
		createIn(ctx, folder, name)
		expected := "func f() f32 { return " + folder + "." + name + " }"
		b := importText(ctx, 4, "arc", "paths", "func f() f32 { return "+name+" }")
		Expect(rawOf(b)).To(Equal(expected))
	})

	It("Should leave a bare name whose path Arc cannot read, and list its "+
		"channel", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		ch := createIn(ctx, "Stand "+rand.Text(), name)
		text := "func f() f32 { return " + name + " }"
		b := importText(ctx, 4, "arc", "paths", text)
		Expect(rawOf(b)).To(Equal(text))
		Expect(b.Reads).To(Equal([]channel.Key{ch.Key()}))
		Expect(b.Writes).To(BeEmpty())
	})

	It("Should give the caches the lists of an Arc that an older file reads by a bare "+
		"name", func(ctx SpecContext) {
		var (
			mu      sync.Mutex
			batches []actions.Scoped[arc.Key, arc.Action]
		)
		DeferCleanup(svc.OnAction(
			func(_ context.Context, b actions.Scoped[arc.Key, arc.Action]) {
				mu.Lock()
				defer mu.Unlock()
				batches = append(batches, b)
			},
		))
		name := channeltestutil.UniqueChannelName()
		ch := createIn(ctx, "Stand "+rand.Text(), name)
		b := importText(ctx, 4, "arc", "paths", "func f() f32 { return "+name+" }")
		Expect(b.Reads).To(Equal([]channel.Key{ch.Key()}))
		mu.Lock()
		defer mu.Unlock()
		// A cache applies the actions in order, so the last create is the Arc it holds.
		var last *arc.Arc
		for _, batch := range batches {
			if batch.Key != b.Key {
				continue
			}
			Expect(batch.DispatchKey).To(BeEmpty())
			for _, a := range batch.Actions {
				if a.Type == arc.ActionTypeCreate {
					last = &a.Create.Arc
				}
			}
		}
		Expect(last).ToNot(BeNil())
		Expect(last.Base().Reads).To(Equal([]channel.Key{ch.Key()}))
		Expect(last.Base().Writes).To(BeEmpty())
	})

	It("Should list the channel in a folder that an older file that does not parse "+
		"reads by a bare name", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		ch := createIn(ctx, "plant_"+rand.Text(), name)
		text := "func f() f32 { return " + name
		b := importText(ctx, 4, "arc", "paths", text)
		Expect(rawOf(b)).To(Equal(text))
		Expect(b.Reads).To(Equal([]channel.Key{ch.Key()}))
		Expect(b.Writes).To(BeEmpty())
	})

	It("Should refuse to compile an imported bare name of a channel in a folder that "+
		"Arc cannot read", func(ctx SpecContext) {
		name, place := channeltestutil.UniqueChannelName(), "Stand "+rand.Text()
		createIn(ctx, place, name)
		b := importText(ctx, 4, "arc", "paths", "func f() f32 { return "+name+" }")
		Expect(svc.CompileProgram(ctx, b.Key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring(storedGuard(name, false)),
			Not(ContainSubstring(place)),
		)))
	})

	DescribeTable(
		"Should read the top-level channel of a name that a newer channel in a folder "+
			"also holds",
		func(ctx SpecContext, place string) {
			name := channeltestutil.UniqueChannelName()
			top := createIn(ctx, "", name)
			other := createIn(ctx, place, name)
			Expect(other.Key()).To(BeNumerically(">", top.Key()))
			text := "func f() f32 { return " + name + " }"
			b := importText(ctx, 4, "arc", "paths_"+rand.Text(), text)
			Expect(rawOf(b)).To(Equal(text))
			Expect(b.Reads).To(BeEmpty())
			Expect(b.Writes).To(BeEmpty())
			MustSucceed(svc.CompileProgram(ctx, b.Key))
			Expect(warnings(ctx, b.Name)).To(ConsistOf(SatisfyAll(
				ContainSubstring(`reads "`+name+`", which 2 channels hold`),
				Not(ContainSubstring(place)),
				ContainSubstring("It reads the top-level channel"),
			)))
		},
		Entry("whose path Arc can read", "plant_"+rand.Text()),
		Entry("whose path Arc cannot read", "Stand "+rand.Text()),
	)

	It("Should keep a name that only channels in several folders hold, warn, and "+
		"refuse its compile", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		first, second := "plant_"+rand.Text(), "plant_"+rand.Text()
		createIn(ctx, first, name)
		createIn(ctx, second, name)
		text := "func f() f32 { return " + name + " }"
		b := importText(ctx, 4, "arc", "paths_"+rand.Text(), text)
		Expect(rawOf(b)).To(Equal(text))
		Expect(b.Reads).To(BeEmpty())
		Expect(b.Writes).To(BeEmpty())
		Expect(svc.CompileProgram(ctx, b.Key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring(`channels in folders have the name "`+name+`". read one `+
				`by its path`),
			Not(ContainSubstring(first)),
			Not(ContainSubstring(second)),
		)))
		Expect(warnings(ctx, b.Name)).To(ConsistOf(SatisfyAll(
			ContainSubstring(`reads "`+name+`", which 2 channels hold`),
			ContainSubstring("No top-level channel holds the name"),
			Not(ContainSubstring(first)),
			Not(ContainSubstring(second)),
		)))
	})

	It("Should warn about a name that several channels hold that a text writes", func(
		ctx SpecContext,
	) {
		name := channeltestutil.UniqueChannelName()
		src := channeltestutil.UniqueChannelName()
		place := "plant_" + rand.Text()
		createIn(ctx, "", name)
		createIn(ctx, place, name)
		createIn(ctx, "", src)
		text := "func mirror() { " + name + " = " + src + " }\n" + src + " -> mirror()"
		b := importText(ctx, 4, "arc", "paths_"+rand.Text(), text)
		Expect(rawOf(b)).To(Equal(text))
		Expect(warnings(ctx, b.Name)).To(ConsistOf(SatisfyAll(
			ContainSubstring(`reads "`+name+`", which 2 channels hold`),
			Not(ContainSubstring(place)),
		)))
	})

	It("Should write the path of each other name of a text that keeps a name that "+
		"several channels hold", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		other := channeltestutil.UniqueChannelName()
		folder := "plant_" + rand.Text()
		createIn(ctx, "plant_"+rand.Text(), name)
		createIn(ctx, "plant_"+rand.Text(), name)
		createIn(ctx, folder, other)
		b := importText(
			ctx,
			4,
			"arc",
			"paths",
			"func f() f32 { return "+name+" + "+other+" }",
		)
		Expect(rawOf(b)).To(Equal(
			"func f() f32 { return " + name + " + " + folder + "." + other + " }",
		))
	})

	It("Should not warn about a name that one channel holds", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		createIn(ctx, "plant_"+rand.Text(), name)
		b := importText(
			ctx,
			4,
			"arc",
			"paths_"+rand.Text(),
			"func f() f32 { return "+name+" }",
		)
		Expect(warnings(ctx, b.Name)).To(BeEmpty())
	})

	It("Should list a kept channel of an imported Arc that imports a module, and "+
		"refuse its compile", func(ctx SpecContext) {
		name, place := channeltestutil.UniqueChannelName(), "Stand "+rand.Text()
		kept := createIn(ctx, place, name)
		module := "m_" + strings.ToLower(rand.Text())
		importText(ctx, 4, "arc-module", module, "export func f() f32 { return 1.0 }")
		text := "import " + module + "\nfunc g() f32 { return " + name + " + " +
			module + ".f() }"
		b := importText(ctx, 4, "arc", "paths", text)
		Expect(rawOf(b)).To(Equal(text))
		Expect(b.Reads).To(Equal([]channel.Key{kept.Key()}))
		Expect(b.Writes).To(BeEmpty())
		Expect(svc.CompileProgram(ctx, b.Key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring(storedGuard(name, false)),
			Not(ContainSubstring(place)),
		)))
	})

	It("Should warn about a name that several channels hold in an imported Arc that "+
		"imports a module", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		folder := "plant_" + rand.Text()
		createIn(ctx, "", name)
		createIn(ctx, folder, name)
		module := "m_" + strings.ToLower(rand.Text())
		importText(ctx, 4, "arc-module", module, "export func f() f32 { return 1.0 }")
		arcName := "paths_" + rand.Text()
		text := "import " + module + "\nfunc g() f32 { return " + name + " + " +
			module + ".f() }"
		b := importText(ctx, 4, "arc", arcName, text)
		Expect(rawOf(b)).To(Equal(text))
		Expect(warnings(ctx, arcName)).To(ConsistOf(SatisfyAll(
			ContainSubstring(`reads "`+name+`", which 2 channels hold`),
			Not(ContainSubstring(folder)),
			ContainSubstring("It reads the top-level channel"),
		)))
	})

	DescribeTable("Should refuse to build an automation that imports a module that "+
		"reads by a bare name a listed channel in a folder that Arc cannot read", func(
		ctx SpecContext,
		topLevel bool,
	) {
		name, place := channeltestutil.UniqueChannelName(), "Stand "+rand.Text()
		kept := createIn(ctx, place, name)
		module := "m_" + strings.ToLower(rand.Text())
		m := importText(
			ctx,
			4,
			"arc-module",
			module,
			"export func f() f32 { return "+name+" }",
		)
		Expect(m.Reads).To(Equal([]channel.Key{kept.Key()}))
		if topLevel {
			createIn(ctx, "", name)
		}
		a := newAutomation(arc.Base{
			Name: "uses_" + module,
			Source: arc.Source{Variant: arc.TextSource{Text: text.Text{
				Raw: "import " + module + "\n\nfunc g() f32 { return " + module +
					".f() }",
			}}},
		})
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &a)
		})).To(Succeed())
		DeferCleanup(func(ctx SpecContext) {
			Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Delete(ctx, a.Base().Key)
			})).To(Succeed())
		})
		Expect(svc.CompileProgram(ctx, a.Base().Key)).Error().To(MatchError(SatisfyAll(
			ContainSubstring(`module "`+module+`"`),
			ContainSubstring(storedGuard(name, topLevel)),
			Not(ContainSubstring(place)),
		)))
	},
		Entry("beside a top-level channel of the name", true),
		Entry("with no top-level channel of the name", false),
	)

	It("Should keep the text of a file of the path version", func(ctx SpecContext) {
		name := channeltestutil.UniqueChannelName()
		createIn(ctx, "plant_"+rand.Text(), name)
		text := "func f() f32 { return " + name + " }"
		Expect(
			rawOf(importText(ctx, versions.PathVersion, "arc", "paths", text)),
		).To(Equal(text))
	})
})
