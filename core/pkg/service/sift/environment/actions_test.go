// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package environment_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

var _ = Describe("Actions", func() {
	var base environment.Environment
	BeforeEach(func() {
		client := uuid.New()
		t := tls.TLS{
			ServerTrust:       tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			ClientCertificate: &client,
		}
		base = environment.Environment{
			Key:       uuid.New(),
			Rack:      1,
			Name:      "Production",
			Address:   net.Address{Host: "api.siftstack.com"},
			Transport: environment.Transport{Variant: environment.TLSTransport{TLS: t}},
			APIKey:    new(uuid.New()),
		}
	})

	It("Should remove the client certificate and keep the server trust", func() {
		res := MustSucceed(environment.Reduce(base, environment.NewRemoveAction(
			environment.RemovePayload{
				Path: []string{"transport"},
				Key:  "client_certificate",
				Guards: []patch.Guard{
					{Path: []string{"transport", "type"}, Value: "tls"},
				},
			},
		)))
		want := tls.TLS{
			ServerTrust: tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
		}
		Expect(res.Transport.Variant).To(Equal(environment.TLSTransport{TLS: want}))
		Expect(res.Name).To(Equal(base.Name))
		Expect(res.APIKey).To(Equal(base.APIKey))
	})

	DescribeTable("Should reject a list edit",
		func(act environment.Action) {
			Expect(environment.Reduce(base, act)).Error().
				To(MatchError(validate.ErrValidation))
		},
		Entry("an insert", environment.NewInsertAction(environment.InsertPayload{
			Path:  []string{"name"},
			Value: "x",
		})),
		Entry("a move", environment.NewMoveAction(environment.MovePayload{
			Path: []string{"name"},
			Key:  "0",
		})),
	)

	DescribeTable("Should reject a path that names no editable field",
		func(path []string) {
			Expect(environment.Reduce(base, environment.NewSetAction(
				environment.SetPayload{Path: path, Value: "x"},
			))).Error().To(SatisfyAll(
				MatchError(validate.ErrValidation),
				MatchError(ContainSubstring("the path names no editable field")),
			))
		},
		Entry("the key", []string{"key"}),
		Entry("the status", []string{"status"}),
	)
})
