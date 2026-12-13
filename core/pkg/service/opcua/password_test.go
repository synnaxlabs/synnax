// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package opcua_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Password", func() {
	var e *env
	BeforeEach(func(ctx SpecContext) { e = openEnv(ctx) })
	createSecret := func(ctx SpecContext) secret.Key {
		GinkgoHelper()
		s := secret.Secret{Variant: secret.StoredSecret{Base: secret.Base{Name: "pw"}}}
		Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
			return e.secrets.NewWriter(tx).Create(ctx, &s, []byte("hunter2"))
		})).To(Succeed())
		return s.Base().Key
	}

	Describe("PasswordReference", func() {
		It("Should list an OPC UA device as a use of its password", func(
			ctx SpecContext,
		) {
			key := createSecret(ctx)
			dev := e.create(ctx, opcMake, map[string]any{"password": key.String()})
			Expect(
				e.secrets.Uses(ctx, e.db, key),
			).To(HaveExactElements(dev.ResourceID()))
		})

		It("Should ignore a device of another make", func(ctx SpecContext) {
			key := createSecret(ctx)
			e.create(ctx, "modbus", map[string]any{"password": key.String()})
			Expect(e.secrets.Uses(ctx, e.db, key)).To(BeEmpty())
		})

		It("Should keep the password from being deleted while the device exists", func(
			ctx SpecContext,
		) {
			key := createSecret(ctx)
			dev := e.create(ctx, opcMake, map[string]any{"password": key.String()})
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.secrets.NewWriter(tx).Delete(ctx, key)
			})).To(MatchError(ContainSubstring(
				"because device " + dev.Key + " references it",
			)))
		})

		It("Should refuse a file secret of another rack", func(ctx SpecContext) {
			other := rack.Rack{Name: "Other Driver"}
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.racks.NewWriter(tx).Create(ctx, &other)
			})).To(Succeed())
			s := secret.Secret{Variant: secret.FileSecret{
				Base:     secret.Base{Name: "Pump password"},
				Filename: "pump.txt",
				Rack:     other.Key,
			}}
			Expect(e.db.WithTx(ctx, func(tx gorp.Tx) error {
				return e.secrets.NewWriter(tx).Create(ctx, &s, nil)
			})).To(Succeed())
			_, err := e.write(
				ctx,
				opcMake,
				map[string]any{"password": s.Base().Key.String()},
			)
			Expect(err).To(MatchError(validate.ErrValidation))
			Expect(err).To(MatchError(ContainSubstring(
				`properties.connection.password: secret "Pump password" is a file of`,
			)))
		})
	})
})
