// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"context"
	"net/http/httptest"
	"strings"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/auth/apikey"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	thttp "github.com/synnaxlabs/synnax/pkg/transport/http"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

// Serve opens a Core with the given name that serves its whole API until the end of
// the spec or of the suite.
func Serve(ctx context.Context, name string) Core {
	GinkgoHelper()
	return serve(ctx, testutil.NewNode(ctx), name, &line{})
}

// ServeOnDisk opens a Core as Serve does, on a disk that setFull fills and empties.
func ServeOnDisk(ctx context.Context, name string) (c Core, setFull func(full bool)) {
	GinkgoHelper()
	node, setFull := nodeOnDisk(ctx)
	return serve(ctx, node, name, &line{}), setFull
}

func serve(ctx context.Context, node testutil.Node, name string, l *line) Core {
	GinkgoHelper()
	c := Core{
		DB:         node.DB,
		ClusterKey: node.Identity.Key,
		Layer: MustOpenContext(layer.Open(ctx, node, service.LayerConfig{
			RootCredentials: auth.Credentials{Username: "root", Password: "p"},
		})),
		Errors: api.NewErrorCodec(),
	}
	StartRun(c.Run)
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return c.Core.NewWriter(tx).Rename(ctx, name)
	})).To(Succeed())
	routes := MustSucceed(api.NewLayer(api.LayerConfig{
		Service: c.Layer, Distribution: node.Layer, Errors: c.Errors,
	}))
	router := MustSucceed(http.NewRouter(http.RouterConfig{Errors: c.Errors}))
	thttp.Bind(routes, router)
	StartRun(router.Run)
	server := httptest.NewUnstartedServer(router)
	l.Listener, server.Listener = server.Listener, l
	server.Start()
	DeferCleanup(server.Close)
	c.address = MustSucceed(net.Parse(strings.TrimPrefix(server.URL, "http://")))
	// The calls of a Core that dialed this one come over the connection of its link.
	serveLinked(c.Link.Listener(), router)
	return c
}

// LinkTo opens a link with the given name from c to the Core to, on which c acts as a
// new user with every right, and waits until it is up.
func (c *Core) LinkTo(ctx context.Context, to Core, name string) link.Key {
	GinkgoHelper()
	var apiKey string
	Expect(to.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
		u, err := to.User.NewWriter(tx).Create(ctx, user.User{
			Name: "link " + uuid.New().String(), Role: to.RBAC.Builtin.OwnerKey,
		})
		if err != nil {
			return err
		}
		_, apiKey, err = to.APIKey.NewWriter(tx).Create(
			ctx, user.ResourceID(u.Key), "link", apikey.Expiry{},
		)
		return err
	})).To(Succeed())
	l := link.Link{Name: name, Route: link.Route{Variant: link.DialRoute{
		Address:   to.address,
		Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
	}}}
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		s := secret.Secret{Variant: secret.StoredSecret{
			Base: secret.Base{Name: uuid.New().String()},
		}}
		if err := c.Secret.NewWriter(tx).Create(
			ctx, &s, []byte(apiKey),
		); err != nil {
			return err
		}
		l.Secret = s.Base().Key
		return c.Link.NewWriter(tx).Create(ctx, &l)
	})).To(Succeed())
	Eventually(func() error {
		session, err := c.Link.Session(ctx, l.Key)
		if err != nil {
			return err
		}
		session.Close()
		return nil
	}).Should(Succeed())
	return l.Key
}
