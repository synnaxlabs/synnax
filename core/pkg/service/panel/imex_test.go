// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package panel_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/synnax/pkg/service/panel"
	"github.com/synnaxlabs/synnax/pkg/service/panel/versions"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	var (
		tx    gorp.Tx
		owner user.User
	)
	BeforeEach(func(ctx SpecContext) {
		owner = createUser(ctx)
		tx = DeferClose(db.OpenTx())
	})
	write := func(
		ctx SpecContext, text string, opts imex.ImportOptions,
	) (resource.ID, error) {
		var env imex.Envelope
		if err := json.Unmarshal([]byte(text), &env); err != nil {
			return resource.ID{}, err
		}
		write, err := svc.Decode(ctx, env)
		if err != nil {
			return resource.ID{}, err
		}
		return write(ctx, tx, opts)
	}
	inTree := func() imex.ImportOptions {
		return imex.ImportOptions{Parent: proj.ResourceID(), Tree: true}
	}
	retrieve := func(ctx SpecContext, id resource.ID) panel.Panel {
		GinkgoHelper()
		var p panel.Panel
		Expect(svc.NewRetrieve().
			Where(panel.MatchKeys(MustSucceed(resource.ParseUUIDKey(id)))).
			Entry(&p).
			Exec(ctx, tx)).To(Succeed())
		return p
	}
	const file = `{"version":6,"type":"panel","name":"Operations",` +
		`"root":{"variant":"leaf","tabs":[]}}`

	It("Should leave out the key, the project, and the owner", func(
		ctx SpecContext,
	) {
		p := panel.Panel{
			Name: "Operations", Project: &proj.Key, Owner: &owner.Key,
		}
		Expect(svc.NewWriter(tx).Create(ctx, &p)).To(Succeed())
		env := MustSucceed(svc.Export(ctx, tx, panel.ResourceID(p.Key)))
		Expect(string(MustSucceed(json.Marshal(env)))).To(Equal(file))
	})

	It("Should lift an exported file to the same file", func(ctx SpecContext) {
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(file), &env)).To(Succeed())
		lifted := MustSucceed(svc.Lift(ctx, env))
		Expect(string(MustSucceed(json.Marshal(lifted)))).To(Equal(file))
	})

	It("Should refuse to lift a version that the Core does not read", func(
		ctx SpecContext,
	) {
		Expect(svc.Lift(ctx, imex.Envelope{Version: 7, Type: "panel"})).Error().
			To(MatchError(ContainSubstring("and the file has version")))
	})

	It("Should return not found for the export of no panel", func(ctx SpecContext) {
		Expect(svc.Export(ctx, tx, panel.ResourceID(uuid.New()))).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should create a shared panel in the project", func(ctx SpecContext) {
		id := MustSucceed(write(
			ctx, file[:len(file)-1]+`,"owner":"`+owner.Key.String()+`"}`, inTree(),
		))
		p := retrieve(ctx, id)
		Expect(p.Name).To(Equal("Operations"))
		Expect(p.Project).To(HaveValue(Equal(proj.Key)))
		Expect(p.Owner).To(BeNil())
	})

	It(
		"Should replace the panel of the file and keep its handle",
		func(ctx SpecContext) {
			id := MustSucceed(write(ctx, file, inTree()))
			made := retrieve(ctx, id).Handle
			Expect(made).ToNot(BeEmpty())
			opts := inTree()
			opts.Record = &id
			Expect(write(ctx, `{"version":6,"type":"panel","name":"Purge",`+
				`"icon":"valve","root":{"variant":"leaf","tabs":[]}}`, opts)).
				To(Equal(id))
			p := retrieve(ctx, id)
			Expect(p.Name).To(Equal("Purge"))
			Expect(p.Icon).To(HaveValue(Equal("valve")))
			Expect(p.Handle).To(Equal(made))
		},
	)

	It("Should return not found for the update of no panel", func(ctx SpecContext) {
		opts := inTree()
		opts.Record = new(panel.ResourceID(uuid.New()))
		Expect(write(ctx, file, opts)).Error().To(MatchError(query.ErrNotFound))
	})

	DescribeTable("Should refuse", func(
		ctx SpecContext, text string, change func(*imex.ImportOptions), message string,
	) {
		opts := inTree()
		change(&opts)
		Expect(write(ctx, text, opts)).Error().To(SatisfyAll(
			MatchError(validate.ErrValidation),
			MatchError(ContainSubstring(message)),
		))
	},
		Entry("a file outside a tree", file,
			func(o *imex.ImportOptions) { o.Tree = false },
			"a panel file cannot be imported by itself"),
		Entry("a parent that is no project", file,
			func(o *imex.ImportOptions) { o.Parent = resource.ID{Type: "rack"} },
			"parent: must be a project"),
		Entry("a newer version", `{"version":7,"type":"panel","name":"Operations"}`,
			func(*imex.ImportOptions) {}, "version"),
		Entry("a file with no root", `{"version":6,"type":"panel","name":"Operations"}`,
			func(*imex.ImportOptions) {},
			`file is not a panel: no "root" field`),
	)

	It("Should describe the file", func() {
		format := svc.Format("panel")
		Expect(format.Type).To(Equal(resource.TypePanel))
		Expect(format.Version).To(Equal(versions.Latest))
		Expect(format.Links).To(ContainElement(imex.Link{
			Path:     "root.**.tabs.*.resource",
			ID:       true,
			Item:     true,
			Union:    "root.**.tabs.*.variant",
			Variants: []string{"resource"},
		}))
	})
})
