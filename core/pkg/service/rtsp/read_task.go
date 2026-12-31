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
	"fmt"
	"time"

	"github.com/synnaxlabs/synnax/pkg/distribution/framer/frame"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/framer"
	"github.com/synnaxlabs/synnax/pkg/service/rtsp/camera"
	"github.com/synnaxlabs/x/telem"
)

// readSource is the driver.Source of an RTSP read task.
type readSource struct {
	cameras cameras
	path    string
	timeout time.Duration
	// keyframeTimeout is how long a stream may go with no keyframe before it warns.
	keyframeTimeout time.Duration
	skipHold        time.Duration
	camera          camera.Key
	channel         channel.Key
	framer          *framer.Service
	// saves is true when the task stores its frames.
	saves bool
	// clock stamps the frames of every run. It never repeats a time or goes back, so a
	// frame is never lost for its time: each frame up to the next keyframe needs it.
	clock telem.MonoClock
}

var _ driver.Source = (*readSource)(nil)

// Open implements driver.Source. The first read connects, so a task starts while its
// camera is off.
func (s *readSource) Open(ctx context.Context) (driver.Reader, error) {
	if s.saves {
		last, err := driver.LastStored(ctx, s.framer, s.channel)
		if err != nil {
			return nil, err
		}
		s.clock.Advance(last)
	}
	return &reader{readSource: s, skips: driver.NewSkips("frame", s.skipHold)}, nil
}

// reader is the driver.Reader of one run of an RTSP read task.
type reader struct {
	*readSource
	// stream is nil while the camera is not connected.
	stream *stream
	skips  *driver.Skips
	// keyframeBy is when the task starts to warn that no keyframe arrives.
	keyframeBy time.Time
	// timeChannel is the channel of the times of the frames.
	timeChannel channel.Key
	// last is the time of the last frame.
	last telem.TimeStamp
	// recording is true while a stored domain holds the frames of the stream.
	recording bool
}

// Start implements driver.Reader.
func (r *reader) Start(clocks framer.PickedClocks) { r.timeChannel = clocks[r.channel] }

// Read implements driver.Reader. It returns one frame at a time. It reads the settings
// of the camera again for each connection, so an edit applies to the next one.
func (r *reader) Read(ctx context.Context) (driver.Batch, error) {
	if r.stream == nil {
		conn, err := r.cameras.connection(ctx, r.camera)
		if err != nil {
			return driver.Batch{}, err
		}
		if r.stream, err = conn.play(ctx, r.path, r.timeout, &r.clock); err != nil {
			return driver.Batch{}, err
		}
		r.keyframeBy = time.Now().Add(r.keyframeTimeout)
	}
	var wake <-chan time.Time
	if deadline, ok := r.deadline(time.Now()); ok {
		timer := time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		wake = timer.C
	}
	select {
	case res := <-r.stream.frames:
		return r.accept(res)
	case <-wake:
		return driver.Batch{}, r.health(time.Now())
	case <-ctx.Done():
		return driver.Batch{}, ctx.Err()
	case <-r.stream.ended:
	}
	// The connection may leave frames behind.
	select {
	case res := <-r.stream.frames:
		return r.accept(res)
	default:
	}
	if r.recording {
		// The time until the camera is back holds no video, so it must not count as
		// stored. The task drops a batch that comes with the error of the stream, so
		// the next read returns that error.
		r.recording = false
		return driver.Batch{
			EndDomains: channel.Keys{r.timeChannel},
		}, r.health(time.Now())
	}
	err := r.stream.err
	r.stream.close()
	r.stream = nil
	return driver.Batch{}, err
}

// accept counts res and returns its frame.
func (r *reader) accept(res result) (driver.Batch, error) {
	now := time.Now()
	r.stream.room.Release(int64(len(res.sample)))
	r.skips.Read()
	if res.skipped != "" {
		r.skips.Skip(now, res.skipped)
	}
	if res.sample == nil {
		return driver.Batch{}, r.health(now)
	}
	if res.keyframe {
		r.keyframeBy = now.Add(r.keyframeTimeout)
	}
	r.last = res.arrived
	r.recording = r.saves
	series := telem.NewSeriesV(res.sample)
	series.DataType = telem.VideoT
	return driver.Batch{Frame: frame.NewMulti(
		[]channel.Key{r.timeChannel, r.channel},
		[]telem.Series{telem.NewSeriesV(res.arrived), series},
	)}, r.health(now)
}

// health returns the warning to show at now, or nil.
func (r *reader) health(now time.Time) error {
	// This also moves the deadline of the skips, so it runs under any warning.
	skipped := r.skips.Warning(now)
	if !now.Before(r.keyframeBy) {
		return driver.Warning{
			Message: fmt.Sprintf("No keyframe for %s", r.keyframeTimeout),
			Description: "A viewer can start only at a keyframe. Set the keyframe " +
				"interval of the camera to 2 seconds or less. Its settings may name " +
				"it the I-frame interval or the GOP length.",
		}.Degraded()
	}
	if skipped != nil {
		return skipped.Degraded()
	}
	if r.last > r.clock.Source().Add(maxClockLag) {
		return driver.Warning{
			Message: "Core clock went back",
			Description: "The last frame has a later time than the clock of the Core. " +
				"Until the clock catches up, each new frame gets a time just after the " +
				"frame before it. Check the date and time of the computer that runs " +
				"the Core.",
		}.Degraded()
	}
	return nil
}

// maxClockLag is how far the clock of the Core may be behind the last frame before the
// task warns. A small correction of the clock is normal.
const maxClockLag = telem.Second

// deadline returns the next time at which health changes with no new frame.
func (r *reader) deadline(now time.Time) (time.Time, bool) {
	deadline, ok := r.skips.Deadline()
	if now.Before(r.keyframeBy) && (!ok || r.keyframeBy.Before(deadline)) {
		return r.keyframeBy, true
	}
	return deadline, ok
}

// Close implements driver.Reader.
func (r *reader) Close() error {
	if r.stream != nil {
		r.stream.close()
	}
	return nil
}
