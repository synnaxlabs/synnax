// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package policy_test

import (
	"encoding/json/v2"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/policy/versions"
	"github.com/synnaxlabs/synnax/pkg/service/access/rbac/role"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	. "github.com/synnaxlabs/synnax/pkg/service/imex/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("ImEx", func() {
	var tx gorp.Tx
	BeforeEach(func() { tx = DeferClose(db.OpenTx()) })
	create := func(ctx SpecContext) policy.Policy {
		GinkgoHelper()
		p := policy.Policy{
			Role:    owner.Key,
			Name:    "Read logs",
			Objects: []resource.ID{{Type: "log", Key: "k1"}, {Type: "label"}},
			Actions: []access.Action{access.ActionRetrieve},
		}
		Expect(svc.NewWriter(tx, true).Create(ctx, &p)).To(Succeed())
		return p
	}
	createBuiltin := func(ctx SpecContext) role.Role {
		GinkgoHelper()
		builtin := role.Role{Name: "Built-in", Internal: true}
		Expect(roleSvc.NewWriter(tx, true).Create(ctx, &builtin)).To(Succeed())
		return builtin
	}
	retrieve := func(ctx SpecContext, id resource.ID) policy.Policy {
		GinkgoHelper()
		var p policy.Policy
		Expect(svc.NewRetrieve().
			Where(policy.MatchKeys(MustSucceed(uuid.Parse(id.Key)))).
			Entry(&p).
			Exec(ctx, tx)).To(Succeed())
		return p
	}
	export := func(ctx SpecContext, p policy.Policy) imex.Envelope {
		GinkgoHelper()
		return WireRoundTrip(
			MustSucceed(svc.Export(ctx, tx, policy.ResourceID(p.Key))),
		)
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
		opts.Tree = true
		return write(ctx, tx, opts)
	}

	It("Should report the form of its files", func() {
		Expect(svc.Type()).To(Equal(resource.TypePolicy))
		Expect(svc.Match(map[string]any{"name": "Main"})).To(BeFalse())
		Expect(svc.RequiresLinks()).To(BeFalse())
		Expect(svc.Format("")).To(SatisfyAll(
			HaveField("Type", resource.TypePolicy),
			HaveField("Version", versions.Latest),
		))
	})

	It("Should name its role and each of its objects as links", func() {
		Expect(svc.Format("").Links).To(ConsistOf(
			imex.Link{Path: "role", Type: resource.TypeRole},
			imex.Link{Path: "objects.*", ID: true},
		))
	})

	It("Should export the role and leave out the internal mark", func(
		ctx SpecContext,
	) {
		p := create(ctx)
		env := export(ctx, p)
		body := MustSucceed(env.Decode[map[string]any]())
		Expect(body).To(HaveKeyWithValue("role", owner.Key.String()))
		Expect(body).ToNot(HaveKey("internal"))
	})

	It("Should lift an exported file to the same file", func(ctx SpecContext) {
		ExpectLifts(
			ctx, svc, MustSucceed(svc.Export(ctx, tx, create(ctx).ResourceID())),
		)
	})

	It("Should refuse to lift a version that the Core does not read", func(
		ctx SpecContext,
	) {
		Expect(svc.Lift(ctx, imex.Envelope{Version: 99, Type: "policy"})).Error().
			To(MatchError(ContainSubstring("and the file has version")))
	})

	It("Should return not found for the export of a policy that does not exist", func(
		ctx SpecContext,
	) {
		Expect(svc.Export(ctx, tx, policy.ResourceID(uuid.New()))).Error().
			To(MatchError(query.ErrNotFound))
	})

	It("Should import the policy of an export under a new key", func(
		ctx SpecContext,
	) {
		p := create(ctx)
		id := MustSucceed(importOne(ctx, export(ctx, p), imex.ImportOptions{
			RenameIfTaken: true,
		}))
		got := retrieve(ctx, id)
		Expect(got.Key).ToNot(Equal(p.Key))
		Expect(got.Name).To(Equal("Read logs (1)"))
		Expect(got.Role).To(Equal(p.Role))
		Expect(got.Objects).To(Equal(p.Objects))
		Expect(got.Actions).To(Equal(p.Actions))
	})

	It("Should update the record of the options and keep its key", func(
		ctx SpecContext,
	) {
		p := create(ctx)
		env := export(ctx, p)
		env.Name = "Read the logs"
		id := policy.ResourceID(p.Key)
		Expect(importOne(ctx, env, imex.ImportOptions{Record: &id})).To(Equal(id))
		Expect(retrieve(ctx, id).Name).To(Equal("Read the logs"))
	})

	It("Should refuse to update a policy of a built-in role", func(ctx SpecContext) {
		p := create(ctx)
		env := export(ctx, p)
		p.Key, p.Handle = uuid.Nil(), ""
		p.Name, p.Role = "Read all", createBuiltin(ctx).Key
		Expect(svc.NewWriter(tx, true).Create(ctx, &p)).To(Succeed())
		id := policy.ResourceID(p.Key)
		Expect(importOne(ctx, env, imex.ImportOptions{Record: &id})).Error().
			To(MatchError(ContainSubstring("built-in role Built-in")))
	})

	It("Should refuse a file that is not in a tree", func(ctx SpecContext) {
		env := export(ctx, create(ctx))
		write := MustSucceed(svc.Decode(ctx, env))
		Expect(write(ctx, tx, imex.ImportOptions{RenameIfTaken: true})).Error().
			To(MatchError(ContainSubstring("cannot be imported by itself")))
	})

	It("Should refuse a policy of a built-in role", func(ctx SpecContext) {
		p := create(ctx)
		p.Role = createBuiltin(ctx).Key
		env := imex.Envelope{
			Version: versions.Latest, Type: "policy", Name: "Read more",
		}
		Expect(env.Encode(p)).To(Succeed())
		Expect(importOne(ctx, WireRoundTrip(env), imex.ImportOptions{})).Error().
			To(MatchError(ContainSubstring("built-in role Built-in")))
	})

	It("Should refuse a version that the Core does not read", func(ctx SpecContext) {
		var env imex.Envelope
		Expect(json.Unmarshal(
			[]byte(`{"version":99,"type":"policy","name":"Read logs"}`), &env,
		)).To(Succeed())
		Expect(svc.Decode(ctx, env)).Error().To(
			MatchError(ContainSubstring("and the file has version 99")),
		)
	})
})
