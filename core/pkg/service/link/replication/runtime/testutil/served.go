// Copyright 2027 Synnax Labs, Inc.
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
	stdnet "net"
	"net/http/httptest"
	"strings"
	"time"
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
	"github.com/synnaxlabs/synnax/pkg/service/license"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	svctestutil "github.com/synnaxlabs/synnax/pkg/service/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	thttp "github.com/synnaxlabs/synnax/pkg/transport/http"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Serve opens a Core with the given name that serves its whole API until the end of
// the spec or of the suite.
func Serve(ctx context.Context, name string) Core {
	GinkgoHelper()
	return serve(ctx, testutil.NewNode(ctx), name, &line{})
}

// ServeOnDisk opens a Core as Serve does, on a disk as that of OpenOnDisk.
func ServeOnDisk(
	ctx context.Context,
	name string,
) (c Core, setFree func(telem.Size)) {
	GinkgoHelper()
	node, setFree := nodeOnDisk(ctx)
	return serve(ctx, node, name, &line{}), setFree
}

// ServeLimited opens a Core as Serve does, whose license allows the number of channels.
func ServeLimited(ctx context.Context, name string, channels uint32) Core {
	GinkgoHelper()
	signer, lic := svctestutil.NewSigner(), svctestutil.NewLicense()
	lic.Channels = channels
	return serve(ctx, testutil.NewNode(ctx), name, &line{}, service.LayerConfig{
		License: license.ServiceConfig{
			Key: signer.Sign(lic), Anchors: signer.Anchors,
		},
	})
}

func serve(
	ctx context.Context,
	node testutil.Node,
	name string,
	l *line,
	cfgs ...service.LayerConfig,
) Core {
	GinkgoHelper()
	c := Core{
		DB:         node.DB,
		ClusterKey: node.Identity.Key,
		Layer: MustOpenContext(layer.Open(
			ctx, node, append(cfgs, service.LayerConfig{
				RootCredentials: auth.Credentials{
					Username: "root",
					Password: "synnax-password",
				},
			})...,
		)),
		Errors: api.NewErrorCodec(),
		name:   name,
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
	c.gate = &gate{Handler: router}
	server := httptest.NewUnstartedServer(c.gate)
	l.Listener, server.Listener = server.Listener, l
	server.Start()
	DeferCleanup(server.Close)
	c.address = MustSucceed(net.Parse(strings.TrimPrefix(server.URL, "http://")))
	// The calls of a Core that dialed this one come over the connection of its link.
	serveLinked(c.Link.Listener(), c.gate)
	return c
}

// LinkTo opens a link with the given name from c to the Core to, on which c acts as a
// new user with every right, and waits until it is up.
func (c *Core) LinkTo(ctx context.Context, to Core, name string) link.Key {
	GinkgoHelper()
	return c.LinkAs(ctx, to, name, to.CreateUser(ctx))
}

// CreateUser creates a user of c with every right.
func (c *Core) CreateUser(ctx context.Context) (key user.Key) {
	GinkgoHelper()
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		u, err := c.User.NewWriter(tx).Create(ctx, user.User{
			Name: "link " + uuid.New().String(), Role: c.RBAC.Builtin.OwnerKey,
		})
		key = u.Key
		return err
	})).To(Succeed())
	return key
}

// LinkAs opens a link as LinkTo does, on which c acts as the user of to with key as.
func (c *Core) LinkAs(
	ctx context.Context,
	to Core,
	name string,
	as user.Key,
) link.Key {
	GinkgoHelper()
	key := c.createLink(ctx, name, dialRoute(to.address), to.createAPIKey(ctx, as))
	Eventually(func() error {
		session, err := c.Link.Session(ctx, key)
		if err != nil {
			return err
		}
		session.Close()
		return nil
	}).WithTimeout(10 * time.Second).Should(Succeed())
	return key
}

func (c *Core) createAPIKey(ctx context.Context, as user.Key) (key string) {
	GinkgoHelper()
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) (err error) {
		_, key, err = c.APIKey.NewWriter(tx).Create(
			ctx, user.ResourceID(as), "link", apikey.Expiry{},
		)
		return err
	})).To(Succeed())
	return key
}

// PointTo makes the link of c with the given key lead to the Core to, on which c then
// acts as a new user with every right.
func (c *Core) PointTo(ctx context.Context, key link.Key, to Core) {
	GinkgoHelper()
	apiKey := to.createAPIKey(ctx, to.CreateUser(ctx))
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		s, err := c.createSecret(ctx, tx, apiKey)
		if err != nil {
			return err
		}
		return c.Link.NewWriter(tx).Apply(
			ctx, key,
			link.NewSetAction(link.SetPayload{
				Path: []string{"route", "address"}, Value: to.address,
			}),
			link.NewSetAction(link.SetPayload{Path: []string{"secret"}, Value: s}),
		)
	})).To(Succeed())
}

// LinkDown opens a link with the given name from c to an address where no Core answers.
func (c *Core) LinkDown(ctx context.Context, name string) link.Key {
	GinkgoHelper()
	closed := MustSucceed(stdnet.Listen("tcp", "127.0.0.1:0"))
	address := MustSucceed(net.Parse(closed.Addr().String()))
	Expect(closed.Close()).To(Succeed())
	return c.createLink(ctx, name, dialRoute(address), "no key")
}

func dialRoute(address net.Address) link.Route {
	return link.Route{Variant: link.DialRoute{
		Address:   address,
		Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
	}}
}

func (c *Core) createLink(
	ctx context.Context,
	name string,
	route link.Route,
	apiKey string,
) link.Key {
	GinkgoHelper()
	l := link.Link{Name: name, Route: route}
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		var err error
		if l.Secret, err = c.createSecret(ctx, tx, apiKey); err != nil {
			return err
		}
		return c.Link.NewWriter(tx).Create(ctx, &l)
	})).To(Succeed())
	return l.Key
}

func (c *Core) createSecret(
	ctx context.Context,
	tx gorp.Tx,
	value string,
) (secret.Key, error) {
	s := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: uuid.New().String()},
	}}
	err := c.Secret.NewWriter(tx).Create(ctx, &s, []byte(value))
	return s.Base().Key, err
}
