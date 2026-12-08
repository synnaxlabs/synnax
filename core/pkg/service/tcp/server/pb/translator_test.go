// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/synnax/pkg/service/label"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/tcp/server"
	"github.com/synnaxlabs/synnax/pkg/service/tcp/server/pb"
	"github.com/synnaxlabs/x/filter"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Translator", func() {
	It("Should round trip a server", func() {
		s := server.Server{
			Key:     uuid.New(),
			Rack:    rack.NewKey(1, 2),
			Name:    "Scale",
			Address: net.Endpoint{Host: "scale.local", Port: 4001},
		}
		encoded := MustSucceed(pb.ServerToPB(s))
		Expect(pb.ServerFromPB(encoded)).To(Equal(s))
	})

	It("Should round trip a server with its status", func() {
		key := uuid.New()
		r := rack.NewKey(1, 2)
		s := server.Server{
			Key:     key,
			Rack:    r,
			Name:    "Scale",
			Address: net.Endpoint{Host: "scale.local", Port: 4001},
			Status: &server.Status{
				Key:     "status",
				Variant: status.VariantSuccess,
				Message: "Connected",
				Details: server.StatusDetails{Rack: r, Server: key, Connected: true},
				Labels:  []label.Key{uuid.New()},
			},
		}
		encoded := MustSucceed(pb.ServerToPB(s))
		Expect(pb.ServerFromPB(encoded)).To(Equal(s))
	})

	It("Should round trip a filter tree", func() {
		key := uuid.New()
		r := rack.NewKey(1, 2)
		w := server.Where{
			Or: []server.Where{
				{
					And: []server.Where{
						{Name: &filter.String{Eq: new("Scale")}},
						{Rack: &filter.Set[rack.Key]{Eq: &r}},
					},
				},
				{Not: &server.Where{Key: &filter.Set[server.Key]{Eq: &key}}},
			},
		}
		encoded := MustSucceed(pb.WhereToPB(w))
		Expect(pb.WhereFromPB(encoded)).To(Equal(w))
	})
})
