// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package role_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role/versions"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("ImEx", func() {
	var tx gorp.Tx
	BeforeEach(func() { tx = DeferClose(db.OpenTx()) })
	create := func(ctx SpecContext, r role.Role) role.Role {
		GinkgoHelper()
		Expect(svc.NewWriter(tx, true).Create(ctx, &r)).To(Succeed())
		return r
	}
	retrieve := func(ctx SpecContext, id resource.ID) role.Role {
		GinkgoHelper()
		var r role.Role
		Expect(svc.NewRetrieve().
			Where(role.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
			Entry(&r).
			Exec(ctx, tx)).To(Succeed())
		return r
	}
	export := func(ctx SpecContext, r role.Role) imex.Envelope {
		GinkgoHelper()
		return WireRoundTrip(MustSucceed(svc.Export(ctx, tx, role.ResourceID(r.Key))))
	}
	importOne := func(
		ctx SpecContext,
		env imex.Envelope,
		opts imex.ImportOptions,
	) (resource.ID, error) {
		write, err := svc.Decode(ctx, env)
		if err != nil {
			return resource.ID{}, err
		}
		return write(ctx, tx, opts)
	}

	It("Should report the form of its files", func() {
		Expect(svc.Type()).To(Equal(resource.TypeRole))
		Expect(svc.Match(map[string]any{"name": "Main"})).To(BeFalse())
		Expect(svc.RequiresLinks()).To(BeFalse())
		Expect(svc.Format("")).To(SatisfyAll(
			HaveField("Type", resource.TypeRole),
			HaveField("Version", versions.Latest),
			HaveField("Updates", true),
		))
	})

	It("Should import the role of an export under a new key", func(ctx SpecContext) {
		r := create(ctx, role.Role{Name: "Shift lead", Description: "Runs a shift"})
		id := MustSucceed(importOne(ctx, export(ctx, r), imex.ImportOptions{
			RenameIfTaken: true,
		}))
		got := retrieve(ctx, id)
		Expect(got.Key).ToNot(Equal(r.Key))
		Expect(got.Name).To(Equal("Shift lead (1)"))
		Expect(got.Description).To(Equal("Runs a shift"))
	})

	It("Should update the record of the options and keep its key", func(
		ctx SpecContext,
	) {
		r := create(ctx, role.Role{Name: "Shift lead"})
		env := export(ctx, r)
		env.Name = "Operator lead"
		id := role.ResourceID(r.Key)
		Expect(importOne(ctx, env, imex.ImportOptions{Record: &id})).To(Equal(id))
		Expect(retrieve(ctx, id).Name).To(Equal("Operator lead"))
	})

	It("Should never make a built-in role", func(ctx SpecContext) {
		var env imex.Envelope
		Expect(json.Unmarshal([]byte(
			`{"version":1,"type":"role","name":"Shift lead","internal":true}`,
		), &env)).To(Succeed())
		id := MustSucceed(importOne(ctx, env, imex.ImportOptions{}))
		Expect(retrieve(ctx, id).Internal).To(BeFalse())
	})

	It("Should refuse to update a built-in role", func(ctx SpecContext) {
		r := create(ctx, role.Role{Name: "Owner of all", Internal: true})
		id := role.ResourceID(r.Key)
		Expect(importOne(ctx, export(ctx, r), imex.ImportOptions{Record: &id})).
			Error().To(MatchError(validate.ErrValidation))
	})

	It("Should return not found for a record that does not exist", func(
		ctx SpecContext,
	) {
		r := create(ctx, role.Role{Name: "Shift lead"})
		id := role.ResourceID(uuid.New())
		Expect(importOne(ctx, export(ctx, r), imex.ImportOptions{Record: &id})).
			Error().To(MatchError(query.ErrNotFound))
	})

	It("Should refuse a version that the Core does not read", func(ctx SpecContext) {
		var env imex.Envelope
		Expect(json.Unmarshal(
			[]byte(`{"version":99,"type":"role","name":"Shift lead"}`), &env,
		)).To(Succeed())
		Expect(svc.Decode(ctx, env)).Error().To(
			MatchError(ContainSubstring("and the file has version 99")),
		)
	})
})
