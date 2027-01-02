// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package websocket_test

import (
	"context"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/bus"
	bustestutil "github.com/synnaxlabs/synnax/pkg/service/bus/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/certificate"
	certtestutil "github.com/synnaxlabs/synnax/pkg/service/certificate/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	secrettestutil "github.com/synnaxlabs/synnax/pkg/service/secret/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	tasktestutil "github.com/synnaxlabs/synnax/pkg/service/task/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/websocket"
	"github.com/synnaxlabs/synnax/pkg/service/websocket/server"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/patch"
	. "github.com/synnaxlabs/x/testutil"
)

// secretsKey encrypts the secrets of every spec, which share their database.
var secretsKey = secret.NewEncryptionKey()

// openSecrets opens the secret and certificate services on s.
func openSecrets(
	ctx context.Context,
	s bustestutil.Services,
) (*secret.Service, *certificate.Service) {
	GinkgoHelper()
	secrets := secrettestutil.OpenService(
		ctx,
		s.DB,
		secret.ServiceConfig{EncryptionKey: secretsKey},
	)
	return secrets, MustOpen(certificate.OpenService(ctx, certificate.ServiceConfig{
		DB:      s.DB,
		Secret:  secrets,
		Status:  s.Status,
		Rack:    1,
		HostKey: 1,
	}))
}

// openWebSocket opens a WebSocket service on s.
func openWebSocket(ctx context.Context, s bustestutil.Services) *websocket.Service {
	GinkgoHelper()
	secrets, certs := openSecrets(ctx, s)
	return MustOpen(websocket.OpenService(ctx, websocket.ServiceConfig{
		DB:          s.DB,
		Channel:     s.Channel,
		ICD:         s.ICD,
		Status:      s.Status,
		Secret:      secrets,
		Certificate: certs,
	}))
}

var _ = bustestutil.DescribeService(
	"websocket",
	func() bustestutil.Services { return services },
	func(
		ctx context.Context,
		s bustestutil.Services,
	) *bus.Service[websocket.ReadConfig, websocket.WriteConfig, *websocket.ReadConfig, *websocket.WriteConfig] {
		return openWebSocket(ctx, s).Service
	},
)

var _ = Describe("Service", func() {
	It("Should store the configs of WebSocket read, write, and scan tasks", func(
		ctx SpecContext,
	) {
		svc := openWebSocket(ctx, services)
		Expect(svc.Read.Type()).To(Equal("websocket_read"))
		Expect(svc.Write.Type()).To(Equal("websocket_write"))
		Expect(svc.Scan.Type()).To(Equal("websocket_scan"))
		Expect(svc.Stores()).To(HaveExactElements(svc.Read, svc.Write, svc.Scan))
	})
})

// openDevices opens a service on the services of the suite. Its read store comes first,
// then its write store.
func openDevices(ctx context.Context) bustestutil.Devices {
	GinkgoHelper()
	svc := openWebSocket(ctx, services)
	return bustestutil.Devices{
		Services: services,
		Stores:   []config.Store{svc.Read, svc.Write},
		Create: func(
			ctx context.Context,
			tx gorp.Tx,
			key uuid.UUID,
			rack rack.Key,
		) error {
			var d server.Server
			d.SetDefaults()
			d.Key, d.Rack, d.Name = key, rack, "Feed "+key.String()
			d.Address = net.Address{Host: "feed.example.com"}
			return svc.Servers.NewWriter(tx).Create(ctx, &d)
		},
		Set: func(
			ctx context.Context,
			tx gorp.Tx,
			key uuid.UUID,
			set patch.Set,
		) error {
			act := server.NewSetAction(server.SetPayload(set))
			return svc.Servers.NewWriter(tx).Apply(ctx, key, act)
		},
	}
}

var _ = bustestutil.DescribeDeviceEdits(
	openDevices,
	patch.Set{Path: []string{"path"}, Value: "/v2/feed"},
)

var _ = bustestutil.DescribePoints(openDevices, server.ResourceID)

var _ = bustestutil.DescribeSlots(openDevices)

var _ = It(
	"Should change the config hash of a task with a new value of the private key "+
		"that its server connects with",
	func(ctx SpecContext) {
		secrets, certs := openSecrets(ctx, services)
		svc := MustOpen(websocket.OpenService(ctx, websocket.ServiceConfig{
			DB:          services.DB,
			Channel:     services.Channel,
			ICD:         services.ICD,
			Status:      services.Status,
			Secret:      secrets,
			Certificate: certs,
		}))
		tasks := MustOpen(tasktestutil.OpenTasks(ctx, tasktestutil.TasksConfig{
			DB:     services.DB,
			Status: services.Status,
			Rack:   services.Rack,
			Stores: svc.Stores(),
		}))
		pem, privateKey := certtestutil.NewPair()
		client := certificate.StoredCertificate{
			Key:  uuid.New(),
			Name: "Feed client",
			Pem:  pem,
		}
		c := certificate.Certificate{Variant: client}
		srv := server.Server{
			Rack:    services.Rack.EmbeddedKey,
			Name:    "Feed",
			Address: net.Address{Host: "feed.example.com"},
		}
		srv.SetDefaults()
		srv.Transport = tls.Transport{Variant: tls.TLSTransport{TLS: tls.TLS{
			ServerTrust:       tls.ServerTrust{Variant: tls.SystemRootsServerTrust{}},
			ClientCertificate: &client.Key,
		}}}
		Expect(services.DB.WithTx(ctx, func(tx gorp.Tx) error {
			err := certs.NewWriter(tx).Create(ctx, &c, []byte(privateKey))
			if err != nil {
				return err
			}
			return svc.Servers.NewWriter(tx).Create(ctx, &srv)
		})).To(Succeed())
		key := MustSucceed(
			tasks.Create(ctx, svc.Read, msgpack.EncodedJSON{"device": srv.Key}),
		)
		hash := func() string {
			GinkgoHelper()
			var t task.Task
			Expect(tasks.NewRetrieve().
				Where(task.MatchKeys(key)).
				Entry(&t).
				Exec(ctx, services.DB)).To(Succeed())
			return t.ConfigHash
		}
		before := hash()
		stored, ok := c.Variant.(certificate.StoredCertificate)
		Expect(ok).To(BeTrue())
		Expect(services.DB.WithTx(ctx, func(tx gorp.Tx) error {
			_, err := secrets.NewWriter(tx).Apply(
				ctx,
				*stored.PrivateKey,
				secret.NewReplaceValueAction(
					secret.ReplaceValuePayload{Value: privateKey},
				),
			)
			return err
		})).To(Succeed())
		Expect(hash()).ToNot(Equal(before))
	},
)
