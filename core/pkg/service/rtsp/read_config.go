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

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// checkReferences returns a validation error when the camera of c binds its path to a
// channel that checkVideo refuses. A path that the camera does not bind passes, because
// a client binds it at the first deploy.
func (s *Service) checkReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
) error {
	if c.Device == nil {
		return nil
	}
	var cam camera.Camera
	err := s.Cameras.NewRetrieve().
		Where(camera.MatchKeys(*c.Device)).
		Entry(&cam).
		Exec(ctx, snap)
	if errors.Is(err, query.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	key := streamChannel(cam, c.Path)
	if key == 0 {
		return nil
	}
	var ch channel.Channel
	if err := s.channels.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, snap); err != nil {
		return err
	}
	return checkVideo(ch)
}

// streamChannel returns the key of the channel that c binds the stream at path to, or
// zero when it binds none.
func streamChannel(c camera.Camera, path string) channel.Key {
	for _, r := range c.Reads {
		if r.Path == path {
			return r.Channel
		}
	}
	return 0
}

// checkVideo returns a validation error when ch does not hold video, or does not store
// its samples.
func checkVideo(ch channel.Channel) error {
	var err error
	switch {
	case ch.DataType != telem.VideoT:
		err = validate.Errorf(
			"channel %s holds %s, but a camera needs a %s channel",
			ch.Name, ch.DataType, telem.VideoT,
		)
	case ch.Virtual:
		err = validate.Errorf(
			"channel %s is virtual, but a camera needs a channel that stores its samples",
			ch.Name,
		)
	}
	return validate.PathedError(err, "path")
}
