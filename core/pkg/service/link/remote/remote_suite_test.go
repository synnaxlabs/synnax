// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package remote_test

import (
	"context"
	stdnet "net"
	stdhttp "net/http"
	"testing"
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
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/tls"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	transport "github.com/synnaxlabs/synnax/pkg/transport/http"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/net"
	. "github.com/synnaxlabs/x/testutil"
)

func TestRemote(t *testing.T) {
	RegisterFailHandler(Fail)
	msgpack.RegisterUUID()
	RunSpecs(t, "Link Remote Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()

// served is a Core in memory that serves its API at address.
type served struct {
	*service.Layer
	db         *gorp.DB
	clusterKey uuid.UUID
	address    net.Address
}

// serve opens a Core with the given name until the end of the spec.
func serve(ctx context.Context, name string) served {
	GinkgoHelper()
	node := testutil.NewNode(ctx)
	c := served{
		db:         node.DB,
		clusterKey: node.Identity.Key,
		Layer: MustOpenContext(layer.Open(ctx, node, service.LayerConfig{
			RootCredentials: auth.Credentials{
				Username: "root",
				Password: "synnax-password",
			},
		})),
	}
	StartRun(c.Run)
	Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
		return c.Core.NewWriter(tx).Rename(ctx, name)
	})).To(Succeed())
	errs := api.NewErrorCodec()
	routes := MustSucceed(api.NewLayer(api.LayerConfig{
		Service: c.Layer, Distribution: node.Layer, Errors: errs,
	}))
	router := MustSucceed(http.NewRouter(http.RouterConfig{Errors: errs}))
	transport.Bind(routes, router)
	StartRun(router.Run)
	front := MustSucceed(stdnet.Listen("tcp", "127.0.0.1:0"))
	c.address = MustSucceed(net.Parse(front.Addr().String()))
	// The calls of a Core that dialed this one come over the connection of its link.
	for _, l := range []stdnet.Listener{front, c.Link.Listener()} {
		server := &stdhttp.Server{Handler: router, ReadHeaderTimeout: time.Minute}
		ended := make(chan error, 1)
		go func() { ended <- server.Serve(l) }()
		DeferCleanup(func() {
			Expect(server.Close()).To(Succeed())
			Eventually(ended).Should(Receive(Or(
				MatchError(stdhttp.ErrServerClosed), MatchError(stdnet.ErrClosed),
			)))
		})
	}
	return c
}

// createUser creates a user of c with every right, and an API key for it.
func (c served) createUser(ctx context.Context) (key user.Key, apiKey string) {
	GinkgoHelper()
	Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
		u, err := c.User.NewWriter(tx).Create(ctx, user.User{
			Name: "Link", Role: c.RBAC.Builtin.OwnerKey,
		})
		if err != nil {
			return err
		}
		key = u.Key
		_, apiKey, err = c.APIKey.NewWriter(tx).Create(
			ctx, user.ResourceID(key), "link", apikey.Expiry{},
		)
		return err
	})).To(Succeed())
	return key, apiKey
}

// linkTo creates a link with the given name from c to the Core at address, which c logs
// in to with apiKey.
func (c served) linkTo(
	ctx context.Context,
	name string,
	address net.Address,
	apiKey string,
) link.Key {
	GinkgoHelper()
	s := secret.Secret{Variant: secret.StoredSecret{
		Base: secret.Base{Name: uuid.New().String()},
	}}
	l := link.Link{Name: name, Route: link.Route{Variant: link.DialRoute{
		Address:   address,
		Transport: tls.Transport{Variant: tls.PlaintextTransport{}},
	}}}
	Expect(c.db.WithTx(ctx, func(tx gorp.Tx) error {
		if err := c.Secret.NewWriter(tx).Create(ctx, &s, []byte(apiKey)); err != nil {
			return err
		}
		l.Secret = s.Base().Key
		return c.Link.NewWriter(tx).Create(ctx, &l)
	})).To(Succeed())
	return l.Key
}
