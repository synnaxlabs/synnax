// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package sift connects the Core to Sift. A Sift environment holds the address of a
// Sift API, its transport, and the secret that holds its API key.
package sift

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
	"uuid"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/secret"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/x/validate"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/metadata"
	grpcstatus "google.golang.org/grpc/status"
)

// Make is the make of a Sift device.
const Make = "sift"

// keepaliveTime is how long a connection idles before it pings Sift, which closes
// streams that idle for 60 s.
const keepaliveTime = 20 * time.Second

// retrieveEnvironment returns the Sift environment with key, which must be on rk.
func retrieveEnvironment(
	ctx context.Context,
	cfg FactoryConfig,
	key environment.Key,
	rk rack.Key,
) (environment.Environment, error) {
	var e environment.Environment
	if err := cfg.Environments.NewRetrieve().
		Where(environment.MatchKeys(key)).
		Entry(&e).
		Exec(ctx, cfg.DB); err != nil {
		return environment.Environment{}, err
	}
	if e.Rack != rk {
		return environment.Environment{}, validate.Errorf(
			"Sift environment %s belongs to another rack",
			e.Name,
		)
	}
	return e, nil
}

// connectionOf returns the connection to the Sift API of e.
func connectionOf(
	ctx context.Context,
	cfg FactoryConfig,
	e environment.Environment,
) (c connection, err error) {
	err = cfg.DB.WithSnapshot(ctx, func(snap gorp.Snapshot) (err error) {
		c, err = environmentConnection(ctx, snap, cfg, e)
		return err
	})
	return c, err
}

// connect opens a connection to the Sift API of e.
func connect(
	ctx context.Context,
	cfg FactoryConfig,
	e environment.Environment,
) (*grpc.ClientConn, error) {
	c, err := connectionOf(ctx, cfg, e)
	if err != nil {
		return nil, err
	}
	return c.open()
}

// connection is what a client needs to reach a Sift API.
type connection struct {
	// addr is the gRPC target of the API.
	addr   string
	creds  credentials.TransportCredentials
	apiKey string
}

// open opens a connection to the Sift API that sends the API key with every call.
func (c connection) open() (*grpc.ClientConn, error) {
	auth := func(ctx context.Context) context.Context {
		return metadata.AppendToOutgoingContext(
			ctx,
			"authorization",
			"Bearer "+c.apiKey,
		)
	}
	return grpc.NewClient(
		c.addr,
		grpc.WithTransportCredentials(c.creds),
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: keepaliveTime}),
		grpc.WithChainUnaryInterceptor(func(
			ctx context.Context,
			method string,
			req, reply any,
			cc *grpc.ClientConn,
			invoker grpc.UnaryInvoker,
			opts ...grpc.CallOption,
		) error {
			return invoker(auth(ctx), method, req, reply, cc, opts...)
		}),
		grpc.WithChainStreamInterceptor(func(
			ctx context.Context,
			desc *grpc.StreamDesc,
			cc *grpc.ClientConn,
			method string,
			streamer grpc.Streamer,
			opts ...grpc.CallOption,
		) (grpc.ClientStream, error) {
			return streamer(auth(ctx), desc, cc, method, opts...)
		}),
	)
}

// target returns the gRPC target of a Sift URI. It drops an http or https scheme and a
// trailing slash, so that a URI copied from a browser connects.
func target(uri string) string {
	if scheme, rest, ok := strings.Cut(uri, "://"); ok &&
		(strings.EqualFold(scheme, "https") || strings.EqualFold(scheme, "http")) {
		uri = rest
	}
	return strings.TrimSuffix(uri, "/")
}

// failure returns a driver.Failure that says why a call to the Sift API at addr failed,
// or err itself when the call did not fail with a gRPC status.
func failure(addr string, err error) error {
	st, ok := grpcstatus.FromError(err)
	if err == nil || !ok {
		return err
	}
	switch st.Code() {
	case codes.Unauthenticated:
		return driver.Failure{
			Message: "Authentication failed",
			Description: "Sift rejected the API key. Check that the key is current and " +
				"that it belongs to the Sift environment of the address.",
		}
	case codes.PermissionDenied:
		return driver.Failure{
			Message:     "Permission denied",
			Description: "The API key has no permission for this: " + st.Message() + ".",
		}
	case codes.Unavailable, codes.DeadlineExceeded:
		reason := st.Message()
		switch {
		case st.Code() == codes.DeadlineExceeded:
			reason = "Sift did not answer in time"
		case strings.Contains(reason, "produced zero addresses"):
			reason = "the host was not found"
		// Windows says that the target machine actively refused the connection.
		case strings.Contains(reason, "connection refused"),
			strings.Contains(reason, "actively refused"):
			reason = "the connection was refused"
		}
		return driver.Failure{
			Message: "Failed to reach Sift",
			Description: fmt.Sprintf(
				"Could not reach %s: %s. Check the address, and that the network of "+
					"the Core can reach Sift.",
				addr,
				reason,
			),
		}
	case codes.OK,
		codes.Canceled,
		codes.Unknown,
		codes.InvalidArgument,
		codes.NotFound,
		codes.AlreadyExists,
		codes.ResourceExhausted,
		codes.FailedPrecondition,
		codes.Aborted,
		codes.OutOfRange,
		codes.Unimplemented,
		codes.Internal,
		codes.DataLoss:
		fallthrough
	default:
		return driver.Failure{
			Message:     "Sift rejected the request",
			Description: st.Message() + ".",
		}
	}
}

// isLocal reports whether uri names this computer, which Sift's own clients reach
// without TLS.
func isLocal(uri string) bool {
	host, _, err := net.SplitHostPort(uri)
	if err != nil {
		host = uri
	}
	return host == "localhost" || net.ParseIP(host).IsLoopback()
}

// APIKeyReference returns the reference from each Sift device to the secret that holds
// its API key. Registered on the device table, it lists the device as a use of the
// secret, stops the secret from being deleted while the device exists, and refuses a
// file secret of a rack other than the device's.
func APIKeyReference(
	secrets *secret.Service,
) gorp.Reference[device.Key, device.Device] {
	return secret.NewReference(
		secrets,
		secret.ReferenceConfig[device.Key, device.Device]{
			Name: "properties.api_key",
			Targets: func(dev *device.Device) []secret.Key {
				if dev.Make != Make {
					return nil
				}
				var props Properties
				if err := dev.Properties.Unmarshal(&props); err != nil ||
					props.APIKey == uuid.Nil() {
					return nil
				}
				return []secret.Key{props.APIKey}
			},
			Rack: func(dev *device.Device) rack.Key { return dev.Rack },
		},
	)
}
