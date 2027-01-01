// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package cluster_test

import (
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	racktestutil "github.com/synnaxlabs/synnax/pkg/service/rack/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

var _ = Describe("Destination", func() {
	var (
		db  *gorp.DB
		svc *cluster.Service
		r   cluster.Cluster
	)
	BeforeEach(func(ctx SpecContext) {
		env := racktestutil.OpenServices(ctx)
		db = env.DB
		secrets := secrettestutil.OpenService(ctx, db)
		certs := MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
			DB:      db,
			Secret:  secrets,
			Status:  env.Status,
			Rack:    env.Rack.EmbeddedKey,
			HostKey: 1,
		}))
		svc = MustOpen(cluster.OpenService(ctx, cluster.ServiceConfig{
			DB:          db,
			Status:      env.Status,
			Secret:      secrets,
			Certificate: certs,
			Rack:        env.Rack,
		}))
		Expect(env.DB.WithTx(ctx, func(tx gorp.Tx) error {
			return env.Rack.NewWriter(tx).Apply(
				ctx, env.Rack.EmbeddedKey, rack.NewSetAction(rack.SetPayload{
					Path: []string{
						"integrations",
					},
					Value: []string{cluster.Integration},
				}),
			)
		})).To(Succeed())
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: "Password"},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return secrets.NewWriter(tx).Create(ctx, &s, []byte("value"))
		})).To(Succeed())
		key := s.Base().Key
		r = cluster.Cluster{}
		r.SetDefaults()
		r.Key, r.Rack, r.Name = uuid.New(), env.Rack.EmbeddedKey, "Plant"
		r.Brokers = []net.Address{{Host: "kafka.example.com"}}
		r.Auth = cluster.Auth{Variant: cluster.ScramSha256Auth{
			Credentials: cluster.Credentials{Username: "op", Password: key},
		}}
		Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
			return svc.NewWriter(tx).Create(ctx, &r)
		})).To(Succeed())
	})
	redirected := func(ctx SpecContext, path []string, value any) []resource.ID {
		GinkgoHelper()
		return secrettestutil.Redirected(
			ctx, db, svc.Destination(), cluster.ResourceID(r.Key),
			func(tx gorp.Tx) error {
				return svc.NewWriter(tx).Apply(ctx, r.Key, cluster.NewSetAction(
					cluster.SetPayload{Path: path, Value: value},
				))
			},
		)
	}

	DescribeTable("Should redirect the secrets with a change to",
		func(ctx SpecContext, path []string, value any) {
			Expect(redirected(ctx, path, value)).
				To(ConsistOf(cluster.ResourceID(r.Key)))
		},
		Entry("the brokers",
			[]string{"brokers"}, []any{map[string]any{"host": "other.example.com"}}),
		Entry("the transport",
			[]string{"transport"}, map[string]any{
				"type":         "tls",
				"server_trust": map[string]any{"type": "validation_disabled"},
			}),
		Entry("the mechanism",
			[]string{"auth", "mechanism"}, "plain"),
	)

	DescribeTable("Should not redirect the secrets with a change to",
		func(ctx SpecContext, path []string, value any) {
			Expect(redirected(ctx, path, value)).To(BeEmpty())
		},
		Entry("the name",
			[]string{"name"}, "Renamed"),
		Entry("the handle",
			[]string{"handle"}, "renamed"),
	)
})
