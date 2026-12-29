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
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

// checkReferences returns a validation error when checkVideo refuses the channel of c.
// A config with no channel passes, because a deploy gives it one.
func (s *Service) checkReferences(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
) error {
	if c.Channel == 0 {
		return nil
	}
	return checkChannel(ctx, snap, s.channels, c.Channel)
}

// readSlots returns the channel that holds the frames of c.
func (s *Service) readSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
) ([]config.Slot, error) {
	if c.Device == nil {
		return nil, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "choose a camera"), "device",
		)
	}
	var cam camera.Camera
	if err := s.Cameras.NewRetrieve().
		Where(camera.MatchKeys(*c.Device)).
		Entry(&cam).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	if c.Path == "" {
		return nil, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "enter the path of a stream"), "path",
		)
	}
	// A deploy changes the type of a channel that the slot does not accept. A camera
	// only reads video, so another type means that c names the wrong channel.
	if err := s.checkReferences(ctx, snap, c); err != nil &&
		!errors.Is(err, query.ErrNotFound) {
		return nil, err
	}
	return []config.Slot{{
		Name:     channel.EscapeName(cam.Name) + "_video",
		DataType: telem.VideoT,
		Accepts:  []telem.DataType{telem.VideoT},
		Path:     []string{"channel"},
		Position: []string{"channel"},
		Channel:  c.Channel,
	}}, nil
}

// readPoints returns the stream that c reads its channel from. It leaves out the query
// of the path, which can hold a password.
func readPoints(c *ReadConfig) []config.Point {
	path, _, _ := strings.Cut(c.Path, "?")
	return []config.Point{{
		Channel: c.Channel,
		Device:  config.DeviceID(c.Device, camera.ResourceID),
		Address: path,
	}}
}

// checkChannel returns a validation error when checkVideo refuses the channel with key.
func checkChannel(
	ctx context.Context,
	snap gorp.Snapshot,
	channels *channel.Service,
	key channel.Key,
) error {
	var ch channel.Channel
	if err := channels.NewRetrieve().
		Where(channel.MatchKeys(key)).
		Entry(&ch).
		Exec(ctx, snap); err != nil {
		return err
	}
	return checkVideo(ch)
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
	return validate.PathedError(err, "channel")
}
