// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package sift

import (
	"context"
	"uuid"

	assetsv1 "github.com/sift-stack/sift/go/gen/sift/assets/v1"
	pingv1 "github.com/sift-stack/sift/go/gen/sift/ping/v1"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/ranger"
	"github.com/synnaxlabs/synnax/pkg/service/sift/environment"
	"github.com/synnaxlabs/synnax/pkg/service/status"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/stringer"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
	"google.golang.org/grpc"
)

const (
	// testConnectionCommand tests the connection to a Sift environment, which need not
	// be stored.
	testConnectionCommand = "test_connection"
	// listAssetsCommand lists the assets that a Sift environment can see.
	listAssetsCommand = "list_assets"
	// uploadCommand queues an upload of the data of a range or a time range.
	uploadCommand = "upload"
	// listUploadsCommand lists the uploads of a range.
	listUploadsCommand = "list_uploads"
)

type listAssetsArgs struct {
	// Environment is the key of the Sift environment to list the assets of.
	Environment environment.Key `json:"environment"`
}

type listAssetsResult struct {
	// Assets are the names of the assets, in the order Sift lists them.
	Assets []string `json:"assets"`
	// Last is the asset of the newest upload to the environment, or empty.
	Last string `json:"last"`
}

type listUploadsArgs struct {
	// Range is the key of the range to list the uploads of.
	Range ranger.Key `json:"range"`
}

// validate rejects a zero range, which names no range.
func (a listUploadsArgs) validate() error {
	v := validate.New()
	v.Ternary("range", a.Range == uuid.Nil(), "required")
	return v.Error()
}

type listUploadsResult struct {
	// Uploads are the keys of the statuses of the uploads, newest first.
	Uploads []status.Key `json:"uploads"`
}

// listAssetsPageSize is the most assets Sift returns in one page.
const listAssetsPageSize = 1000

// scanner checks the Sift environments of a rack and answers their commands.
type scanner struct {
	cfg FactoryConfig
	// rack is the rack of the task, which must hold the environment a command names.
	rack rack.Key
}

var _ driver.Scanner[environment.Environment] = scanner{}

// Check implements driver.Scanner.
func (s scanner) Check(ctx context.Context, e environment.Environment) error {
	return withEnvironment(ctx, s.cfg, e, ping)
}

func ping(ctx context.Context, conn *grpc.ClientConn) error {
	_, err := pingv1.NewPingServiceClient(conn).Ping(ctx, &pingv1.PingRequest{})
	return err
}

// Exec implements driver.Scanner.
func (s scanner) Exec(
	ctx context.Context,
	cmd task.Command,
) (msgpack.EncodedJSON, error) {
	switch cmd.Type {
	case testConnectionCommand:
		return nil, s.testConnection(ctx, cmd)
	case listAssetsCommand:
		return s.listAssets(ctx, cmd)
	case uploadCommand:
		key, err := queueUpload(ctx, s.cfg, s.rack, cmd.Args)
		if err != nil {
			return nil, driver.Failure{
				Message:     "Failed to upload to Sift",
				Description: stringer.Sentences(err.Error()),
			}
		}
		return msgpack.NewEncodedJSON(uploadResult{Status: key})
	case listUploadsCommand:
		var args listUploadsArgs
		if err := cmd.Args.Unmarshal(&args); err != nil {
			return nil, errors.Wrap(err, "invalid arguments")
		}
		if err := args.validate(); err != nil {
			return nil, err
		}
		keys, err := rangeUploads(ctx, s.cfg.DB, s.cfg.Status, args.Range)
		if err != nil {
			return nil, err
		}
		return msgpack.NewEncodedJSON(listUploadsResult{Uploads: keys})
	default:
		return nil, driver.ErrUnsupportedCommand
	}
}

func (s scanner) listAssets(
	ctx context.Context,
	cmd task.Command,
) (msgpack.EncodedJSON, error) {
	var args listAssetsArgs
	if err := cmd.Args.Unmarshal(&args); err != nil {
		return nil, errors.Wrap(err, "invalid arguments")
	}
	e, err := retrieveEnvironment(ctx, s.cfg, args.Environment, s.rack)
	if err != nil {
		return nil, err
	}
	res := listAssetsResult{Assets: []string{}}
	if err := withEnvironment(
		ctx,
		s.cfg,
		e,
		func(ctx context.Context, conn *grpc.ClientConn) error {
			client := assetsv1.NewAssetServiceClient(conn)
			req := &assetsv1.ListAssetsRequest{PageSize: listAssetsPageSize}
			for {
				page, err := client.ListAssets(ctx, req)
				if err != nil {
					return err
				}
				for _, a := range page.Assets {
					res.Assets = append(res.Assets, a.Name)
				}
				if page.NextPageToken == "" {
					return nil
				}
				req.PageToken = page.NextPageToken
			}
		},
	); err != nil {
		return nil, err
	}
	if res.Last, err = lastAsset(ctx, s.cfg.DB, s.cfg.Status, e.Key); err != nil {
		return nil, err
	}
	return msgpack.NewEncodedJSON(res)
}

// withEnvironment connects to the Sift API of e and calls f with the connection. f must
// return within the factory timeout.
func withEnvironment(
	ctx context.Context,
	cfg FactoryConfig,
	e environment.Environment,
	f func(context.Context, *grpc.ClientConn) error,
) error {
	c, err := connectionOf(ctx, cfg, e)
	if err != nil {
		return err
	}
	return withConnection(ctx, cfg, c, f)
}

// withConnection opens c and calls f with the connection. f must return within the
// timeout of cfg.
func withConnection(
	ctx context.Context,
	cfg FactoryConfig,
	c connection,
	f func(context.Context, *grpc.ClientConn) error,
) error {
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout.Duration())
	defer cancel()
	creds := &handshakeCreds{TransportCredentials: c.creds}
	c.creds = creds
	conn, err := c.open()
	if err != nil {
		return err
	}
	defer func() {
		if err := conn.Close(); err != nil {
			cfg.L.Warn("failed to close connection", zap.Error(err))
		}
	}()
	if err = f(ctx, conn); err == nil {
		return nil
	}
	if rejected := creds.rejected.Load(); rejected != nil {
		return *rejected
	}
	return failure(c.addr, err)
}
