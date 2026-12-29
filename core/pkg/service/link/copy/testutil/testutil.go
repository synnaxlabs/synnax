// Copyright 2026 Synnax Labs, Inc.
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
	"uuid"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/freighter"
	"github.com/synnaxlabs/freighter/http"
	"github.com/synnaxlabs/gorp"
	apichannel "github.com/synnaxlabs/synnax/pkg/api/channel"
	apiframer "github.com/synnaxlabs/synnax/pkg/api/framer"
	apitestutil "github.com/synnaxlabs/synnax/pkg/api/testutil"
	"github.com/synnaxlabs/synnax/pkg/distribution/testutil"
	"github.com/synnaxlabs/synnax/pkg/service"
	"github.com/synnaxlabs/synnax/pkg/service/auth"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	channeltestutil "github.com/synnaxlabs/synnax/pkg/service/channel/testutil"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/testutil/layer"
	"github.com/synnaxlabs/synnax/pkg/service/user"
	"github.com/synnaxlabs/synnax/pkg/storage"
	transport "github.com/synnaxlabs/synnax/pkg/transport/http/framer"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	. "github.com/synnaxlabs/x/testutil"
	"github.com/synnaxlabs/x/validate"
)

// Core is a Core in memory.
type Core struct {
	*service.Layer
	DB *gorp.DB
	// Client calls the frame routes of the Core as its root user.
	Client *http.Client
	// Errors decodes the errors of the Core.
	Errors *errors.Codec
	// ClusterKey is the cluster key of the Core.
	ClusterKey uuid.UUID
	// address is where a Core of Serve answers.
	address net.Address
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
			RootCredentials: auth.Credentials{Username: "root", Password: "p"},
		})),
		Errors: errors.NewCodec(
			freighter.ErrorProvider(),
			cesium.ErrorProvider(),
			storage.ErrorProvider(),
			validate.ErrorProvider(),
		),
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

// serve serves the frame routes of c to its Client, whose user is root.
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
	unary[apiframer.TimesWithDataRequest, apiframer.TimesWithDataResponse](
		router, root, "times-with-data", svc.TimesWithData,
	)
	unary[apiframer.DeleteRequest, struct{}](router, root, "delete", svc.Delete)
	server := httptest.NewServer(router)
	DeferCleanup(server.Close)
	c.Client = MustSucceed(http.NewClient(http.ClientConfig{
		URL: server.URL, Transport: server.Client().Transport, Errors: c.Errors,
	}))
}

// unary serves handle on the frame route at path as the user root.
func unary[RQ, RS freighter.Payload](
	router *http.Router,
	root user.User,
	path string,
	handle func(context.Context, RQ) (RS, error),
) {
	router.NewUnaryServer[RQ, RS]("/api/v1/frame/" + path).BindHandler(
		func(ctx context.Context, req RQ) (RS, error) {
			return handle(apitestutil.AuthedCtx(ctx, root), req)
		},
	)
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

// Stored returns the samples that c stores for key, an int64 channel.
func (c *Core) Stored(ctx context.Context, key channel.Key) []int64 {
	GinkgoHelper()
	it := MustSucceed(c.Framer.OpenIterator(ctx, framer.IteratorConfig{
		Keys: channel.Keys{key}, Bounds: telem.TimeRangeMax,
	}))
	var values []int64
	for ok := it.SeekFirst(); ok && it.Next(framer.IteratorAutoSpan); {
		for _, s := range it.Value().Get(key).Series {
			values = append(values, s.Unmarshal[int64]()...)
		}
	}
	Expect(it.Error()).To(Succeed())
	Expect(it.Close()).To(Succeed())
	return values
}

// Held returns the time ranges that c holds for key.
func (c *Core) Held(ctx context.Context, key channel.Key) []telem.TimeRange {
	GinkgoHelper()
	return MustSucceed(c.Channel.TimesWithData(ctx, key, telem.TimeRangeMax))
}
