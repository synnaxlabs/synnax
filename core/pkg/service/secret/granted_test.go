// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package secret_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/access"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/secret/grant"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/query"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Granted", func() {
	type hostArgs struct {
		Host string `json:"host"`
	}
	var (
		e   *env
		rk  resource.ID
		key secret.Key
	)
	BeforeEach(func(ctx SpecContext) {
		e = newStore(ctx)
		e.svc = MustOpen(openService(ctx, e, secret.NewEncryptionKey()))
		rk = coreRack.ResourceID()
		key = e.createStored(ctx, "Password", "hunter2").Base().Key
	})
	// commandWith returns a command with args for one task.
	taskKey := uuid.New()
	commandWith := func(args msgpack.EncodedJSON) task.Command {
		return task.Command{
			Task: taskKey, Type: "test_connection", Key: "cmd", Args: args,
		}
	}
	// carrying returns a command that carries a grant for subject with g.
	carrying := func(
		ctx SpecContext,
		subject resource.ID,
		g grant.Grant,
	) task.Command {
		GinkgoHelper()
		g.Subject = subject
		g.Command = commandWith(msgpack.EncodedJSON{"host": "plc"})
		granted := MustSucceed(e.svc.Grant(ctx, e.db, g))
		return commandWith(msgpack.EncodedJSON{"grant": granted.String()})
	}

	Describe("UnmarshalArgs", func() {
		It("Should decode the arguments of a command with no grant", func(
			ctx SpecContext,
		) {
			var args hostArgs
			cmd := commandWith(msgpack.EncodedJSON{"host": "plc"})
			granted := MustSucceed(e.svc.UnmarshalArgs(ctx, rk, cmd, &args))
			Expect(args).To(Equal(hostArgs{Host: "plc"}))
			Expect(granted).To(Equal(secret.Granted{}))
		})

		It("Should decode the arguments that the grant stores, once", func(
			ctx SpecContext,
		) {
			var args hostArgs
			cmd := carrying(ctx, rk, grant.Grant{Secrets: []secret.Key{key}})
			granted := MustSucceed(e.svc.UnmarshalArgs(ctx, rk, cmd, &args))
			Expect(args).To(Equal(hostArgs{Host: "plc"}))
			Expect(granted.Lookup(key)).To(Equal([]byte("hunter2")))
			Expect(e.svc.UnmarshalArgs(ctx, rk, cmd, &args)).Error().
				To(MatchError(access.ErrDenied))
		})

		It("Should deny a grant for another rack", func(ctx SpecContext) {
			var args hostArgs
			cmd := carrying(
				ctx, otherRack.ResourceID(), grant.Grant{Secrets: []secret.Key{key}},
			)
			Expect(e.svc.UnmarshalArgs(ctx, rk, cmd, &args)).Error().
				To(MatchError(access.ErrDenied))
			Expect(args).To(Equal(hostArgs{}))
		})

		DescribeTable("Should refuse arguments that do not decode",
			func(ctx SpecContext, encoded msgpack.EncodedJSON) {
				var args hostArgs
				Expect(e.svc.UnmarshalArgs(ctx, rk, commandWith(encoded), &args)).
					Error().To(SatisfyAll(
					MatchError(validate.ErrValidation),
					MatchError(ContainSubstring("invalid arguments")),
				))
			},
			Entry("a grant that is no key", msgpack.EncodedJSON{"grant": "first"}),
			Entry("a field of another type", msgpack.EncodedJSON{"host": 7}),
		)
	})

	Describe("Lookup", func() {
		It("Should deny a secret that no grant holds", func() {
			Expect(secret.Granted{}.Lookup(key)).Error().To(SatisfyAll(
				MatchError(access.ErrDenied),
				MatchError(ContainSubstring(
					"grant does not hold secret "+key.String(),
				)),
			))
		})

		It("Should refuse a secret that the Core cannot read", func(ctx SpecContext) {
			// Only the other rack reads its own file, so the grant holds no value.
			file := e.createFile(ctx, "Client key", "k.pem", otherRack).Base().Key
			reader := otherRack.ResourceID()
			cmd := carrying(ctx, reader, grant.Grant{Secrets: []secret.Key{file}})
			var args hostArgs
			granted := MustSucceed(e.svc.UnmarshalArgs(ctx, reader, cmd, &args))
			Expect(granted.HoldsSecret(file)).To(BeTrue())
			Expect(granted.Lookup(file)).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring(
					"the Core cannot read secret "+file.String(),
				)),
			))
		})
	})

	It("Should report the secrets and the certificates that it holds", func(
		ctx SpecContext,
	) {
		cert := uuid.New()
		cmd := carrying(ctx, rk, grant.Grant{
			Secrets:      []secret.Key{key},
			Certificates: []uuid.UUID{cert},
		})
		var args hostArgs
		granted := MustSucceed(e.svc.UnmarshalArgs(ctx, rk, cmd, &args))
		Expect(granted.HoldsSecret(key)).To(BeTrue())
		Expect(granted.HoldsSecret(cert)).To(BeFalse())
		Expect(granted.HoldsCertificate(cert)).To(BeTrue())
		Expect(granted.HoldsCertificate(key)).To(BeFalse())
	})

	Describe("Service.Lookup", func() {
		It("Should read any secret", func(ctx SpecContext) {
			Expect(e.svc.Lookup(ctx, e.db)(key)).To(Equal([]byte("hunter2")))
		})

		It("Should return not found for a missing secret", func(ctx SpecContext) {
			Expect(e.svc.Lookup(ctx, e.db)(uuid.New())).Error().
				To(MatchError(query.ErrNotFound))
		})
	})
})
