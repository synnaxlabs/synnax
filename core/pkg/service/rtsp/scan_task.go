// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package rtsp

import (
	"context"
	"time"

	"github.com/bluenviron/gortsplib/v5/pkg/liberrors"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
)

// testConnectionCommand tests the connection to a camera, which need not be stored.
const testConnectionCommand = "test_connection"

// scanner is the driver.Scanner of the RTSP scan task.
type scanner struct {
	cameras cameras
	// rack is the rack of the task, which spends the grants of its commands.
	rack    rack.Key
	timeout time.Duration
}

var _ driver.Scanner[camera.Camera] = scanner{}

// Check implements driver.Scanner. It asks the camera for its options with no login,
// because a camera locks out a client after a few refused ones. Any answer shows that
// the camera is reachable, a refusal too.
func (s scanner) Check(ctx context.Context, cam camera.Camera) error {
	var conn connection
	if err := s.cameras.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		var err error
		conn, err = s.cameras.dial(ctx, snap, cam)
		return err
	}); err != nil {
		return err
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	client, u, err := conn.open(runCtx, "/", s.timeout)
	if err != nil {
		return err
	}
	defer client.Close()
	_, err = client.Options(u)
	if _, answered := errors.AsType[liberrors.ErrClientBadStatusCode](err); answered {
		return nil
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.Newf("The camera at %s did not answer.", conn.host)
	}
	if err != nil {
		return errors.Wrapf(err, "The connection to the camera at %s failed", conn.host)
	}
	return nil
}

// Exec implements driver.Scanner.
func (s scanner) Exec(
	ctx context.Context,
	cmd task.Command,
) (msgpack.EncodedJSON, error) {
	if cmd.Type == testConnectionCommand {
		return nil, s.testConnection(ctx, cmd)
	}
	return nil, driver.ErrUnsupportedCommand
}

// cameraResources returns the cameras on rackKey, for a scan task to check.
func cameraResources(
	cameras *camera.Service,
	rackKey rack.Key,
) driver.Resources[camera.Key, camera.Camera, *camera.Camera, camera.StatusDetails] {
	return driver.Resources[camera.Key, camera.Camera, *camera.Camera, camera.StatusDetails]{
		Observe: cameras.Observe(),
		Retrieve: func(ctx context.Context, snap gorp.Snapshot) ([]camera.Camera, error) {
			var found []camera.Camera
			err := cameras.NewRetrieve().
				Where(camera.MatchRacks(rackKey)).
				Entries(&found).
				Exec(ctx, snap)
			return found, err
		},
		Owns: func(c camera.Camera) bool { return c.Rack == rackKey },
		Name: func(c camera.Camera) string { return c.Name },
		Details: func(c camera.Camera, connected bool) camera.StatusDetails {
			return camera.StatusDetails{
				Rack: c.Rack, Camera: c.Key, Connected: connected,
			}
		},
		Connected: func(d camera.StatusDetails) bool { return d.Connected },
	}
}
