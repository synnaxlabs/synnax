// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil starts Cores for the specs of copies.
package testutil

import (
	"context"
	"net/http/httptest"
	"slices"
	"time"
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/api"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/link"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	transport "github.com/synnaxlabs/synnax/pkg/transport/http/framer"
	"github.com/synnaxlabs/x/confluence"
	confluencetestutil "github.com/synnaxlabs/x/confluence/testutil"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/signal"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
)

// Core is a Core in memory.
type Core struct {
	*service.Layer
	DB *gorp.DB
	// Client writes frames on the Core as its root user.
	Client *http.Client
	// Errors encodes the errors of the Core.
	Errors *errors.Codec
	// ClusterKey is the cluster key of the Core.
	ClusterKey uuid.UUID
	// name is the name of a Core of Serve.
	name string
	// address is where a Core of Serve answers.
	address net.Address
	// gate serves the API of a Core of Serve.
	gate *gate
}

// Open opens a Core that runs until the end of the spec or of the suite.
func Open(ctx context.Context) Core {
	GinkgoHelper()
	return open(ctx, testutil.NewNode(ctx))
}

func open(ctx context.Context, node testutil.Node) Core {
	GinkgoHelper()
	c := Core{
		DB:         node.DB,
		ClusterKey: node.Identity.Key,
		Layer: MustOpenContext(layer.Open(ctx, node, service.LayerConfig{
			RootCredentials: auth.Credentials{
				Username: "root",
				Password: "synnax-password",
			},
		})),
		Errors: api.NewErrorCodec(),
	}
	StartRun(c.Framer.Run)
	var root user.User
	Expect(c.User.NewRetrieve().
		Where(user.MatchRootUser(true)).
		Entry(&root).
		Exec(ctx, c.DB)).To(Succeed())
	c.serve(root)
	return c
}

// serve serves the write route of c to its Client, whose user is root.
func (c *Core) serve(root user.User) {
	GinkgoHelper()
	channels := MustSucceed(apichannel.NewService(apichannel.ServiceConfig{
		DB:          c.DB,
		RBAC:        c.RBAC,
		Channel:     c.Channel,
		Calculation: c.Calculation,
		Holders:     c.TaskHolders,
		TaskPoints:  c.TaskPoints,
		Impact:      c.Impact,
		Tree:        c.Tree,
	}))
	svc := MustSucceed(apiframer.NewService(apiframer.ServiceConfig{
		Namer: MustSucceed(apichannel.NewNamer(apichannel.NamerConfig{
			DB: c.DB, Channel: c.Channel, RBAC: c.RBAC,
		})),
		DB:          c.DB,
		Framer:      c.Framer,
		Channel:     c.Channel,
		Calculation: c.Calculation,
		RBAC:        c.RBAC,
		Errors:      c.Errors,
		User:        c.User,
		APIKey:      c.APIKey,
		Password:    c.Password,
		Rack:        c.Rack,
		Task:        c.Task,
		Activity:    c.Activity,
		Ranger:      c.Ranger,
	}))
	router := MustSucceed(http.NewRouter(http.RouterConfig{Errors: c.Errors}))
	route := router.NewStreamServer[apiframer.WriterRequest, apiframer.WriterResponse](
		"/api/v1/frame/write",
		transport.WithCodec(channels, router.StreamMessageSizeLimit()),
	)
	route.BindHandler(func(ctx context.Context, stream apiframer.WriterStream) error {
		return svc.Write(apitestutil.AuthedCtx(ctx, root), stream)
	})
	StartRun(router.Run)
	server := httptest.NewServer(router)
	DeferCleanup(server.Close)
	c.Client = MustSucceed(http.NewClient(http.ClientConfig{
		URL: server.URL, Transport: server.Client().Transport,
		// A client that knows more errors than a link would hide what a link loses.
		Errors: link.NewErrorCodec(),
	}))
}

// CreateChannels creates n stored int64 channels.
func (c *Core) CreateChannels(ctx context.Context, n int) channel.Keys {
	GinkgoHelper()
	channels := make([]channel.Channel, n)
	for i := range channels {
		channels[i] = channel.Channel{
			Name: channeltestutil.UniqueChannelName(), DataType: telem.Int64T,
		}
	}
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		return c.Channel.NewWriter(tx).CreateMany(ctx, &channels)
	})).To(Succeed())
	return channel.KeysFromChannels(channels)
}

// ApplyTo applies acts to the channel of c with key.
func (c *Core) ApplyTo(ctx context.Context, key channel.Key, acts ...channel.Action) {
	GinkgoHelper()
	Expect(c.DB.WithTx(ctx, func(tx gorp.Tx) error {
		_, err := c.Channel.NewWriter(tx).Apply(ctx, key, acts...)
		return err
	})).To(Succeed())
}

// Stored returns the samples that c stores for key, an int64 channel.
func (c *Core) Stored(ctx context.Context, key channel.Key) []int64 {
	GinkgoHelper()
	return c.StoredAs[int64](ctx, key)
}

// StoredAs returns the samples that c stores for key, a channel of T, each in the unit
// that it is stored in.
func (c *Core) StoredAs[T telem.Sample](ctx context.Context, key channel.Key) []T {
	GinkgoHelper()
	it := MustSucceed(c.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys: channel.Keys{key}, Bounds: telem.TimeRangeMax,
		Units: framer.UnitSelection{Stored: true},
	}))
	var values []T
	for ok := it.SeekFirst(); ok && it.Next(framer.IteratorAutoSpan); {
		for _, s := range it.Value().Get(key).Series {
			values = append(values, s.Unmarshal[T]()...)
		}
	}
	Expect(it.Error()).To(Succeed())
	Expect(it.Close()).To(Succeed())
	return values
}

// Listen streams the live samples of key. hear waits until value comes, for at most
// timeout.
func (c *Core) Listen(
	ctx context.Context,
	key channel.Key,
	timeout time.Duration,
) (hear func(value int64)) {
	GinkgoHelper()
	s := MustSucceed(c.Framer.NewStreamer(ctx, framer.StreamerConfig{
		Keys: channel.Keys{key}, SendOpenAck: true,
	}))
	sCtx, cancel := signal.WithCancel(context.WithoutCancel(ctx))
	in, out := confluencetestutil.Attach(s, 100)
	s.Flow(sCtx, confluence.CloseOutputInletsOnExit())
	DeferCleanup(func() {
		in.Close()
		Eventually(out.Outlet()).Should(BeClosed())
		cancel()
	})
	Eventually(out.Outlet()).Should(Receive())
	return func(value int64) {
		GinkgoHelper()
		Eventually(out.Outlet()).WithTimeout(timeout).Should(Receive(WithTransform(
			func(res framer.StreamerResponse) (values []int64) {
				for _, series := range res.Frame.Get(key).Series {
					values = append(values, series.Unmarshal[int64]()...)
				}
				return values
			},
			ContainElement(value),
		)))
	}
}

// Held returns the time ranges that c holds for key.
func (c *Core) Held(ctx context.Context, key channel.Key) []telem.TimeRange {
	GinkgoHelper()
	return MustSucceed(c.Channel.TimesWithData(ctx, key, telem.TimeRangeMax))
}

// Corrupt overwrites each stored entry of the table of E, so that no read decodes it.
func Corrupt[K gorp.Key, E gorp.Entry[K]](ctx context.Context, db *gorp.DB) {
	GinkgoHelper()
	var keys [][]byte
	iter := MustSucceed(gorp.WrapReader[K, E](db).OpenIterator(gorp.IterOptions{}))
	for iter.First(); iter.Valid(); iter.Next() {
		keys = append(keys, slices.Clone(iter.Key()))
	}
	Expect(iter.Close()).To(Succeed())
	Expect(keys).ToNot(BeEmpty())
	Expect(db.WithTx(ctx, func(tx gorp.Tx) error {
		for _, key := range keys {
			if err := tx.Set(ctx, key, []byte("corrupt")); err != nil {
				return err
			}
		}
		return nil
	})).To(Succeed())
}
