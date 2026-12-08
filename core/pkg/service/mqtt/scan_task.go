// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package mqtt

import (
	"context"
	"time"
	"uuid"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xjson "github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const (
	// testConnectionCommand tests a connection to the broker that its arguments
	// describe, one stage at a time.
	testConnectionCommand = "test_connection"
	// browseCommand lists the topics that a broker device delivers for a time.
	browseCommand = "browse"
	// sampleCommand reads messages from topics of a broker device and infers their
	// shapes.
	sampleCommand = "sample"

	defaultBrowseFilter   = "#"
	defaultBrowseDuration = 3 * time.Second
	maxBrowseDuration     = 20 * time.Second
	defaultBrowseLimit    = 500
	maxBrowseLimit        = 5000
	// browsePayloadLimit is the longest payload sample, in bytes, of a browsed topic.
	browsePayloadLimit = 256
	// fullCheckInterval is how often a browse checks whether its answer is full.
	fullCheckInterval = 100 * time.Millisecond
	// minBrowseListen is the least time that a browse listens before it ends early, so
	// that the rate of each topic covers live messages and not only the retained ones
	// that a broker sends at once.
	minBrowseListen = time.Second
)

var errReconnecting = errors.New("the connection is down and tries again on its own")

// browsedTopic is one topic that a browse heard, with its last payload and the shapes
// of its JSON messages.
type browsedTopic struct {
	Topic string `json:"topic"`
	// Count is the number of messages heard, with a retained message.
	Count int `json:"count"`
	// Rate is the number of messages per second over the time that the browse
	// listened, without a retained message.
	Rate float64 `json:"rate"`
	// LastSeen is the time that the last message arrived.
	LastSeen telem.TimeStamp `json:"last_seen"`
	// Payload is the start of the last payload. Empty when the payload is not text.
	Payload string `json:"payload"`
	// Format is the format of the whole last payload.
	Format   payload.Format `json:"format"`
	Retained bool           `json:"retained"`
	// Shapes are the shapes of the JSON messages heard, in the order first heard.
	Shapes []xjson.Shape `json:"shapes"`
}

type browseResult struct {
	Topics []browsedTopic `json:"topics"`
	// Truncated is true when the broker delivered more topics than the limit, or when
	// the topics do not all fit in the answer.
	Truncated bool `json:"truncated"`
}

// scanner is the driver.Scanner of the MQTT scan task.
type scanner struct {
	ins    alamos.Instrumentation
	pool   *pool
	db     *gorp.DB
	device *device.Service
	// operationTimeout bounds one connect, subscribe, or publish of a probe, a test, or
	// a browse.
	operationTimeout time.Duration
}

var _ driver.Scanner[device.Device] = (*scanner)(nil)

// Check implements driver.Scanner. A broker with running tasks reports the state of
// their shared connection, and the error of the last edit of its properties that the
// connection could not take. Any other broker gets a test connection.
func (s *scanner) Check(ctx context.Context, dev device.Device) error {
	pooled, connected, err := s.pool.state(dev.Key)
	if err != nil || connected {
		return err
	}
	if pooled {
		return errReconnecting
	}
	cfg, err := newClientConfig(dev)
	if err != nil {
		return err
	}
	// A task can connect while the probe runs, and a broker drops the older of two
	// sessions with one client ID.
	cfg.clientID = deriveClientID(dev.Key + "/probe")
	return probe(ctx, s.ins, cfg, s.operationTimeout)
}

// Exec implements driver.Scanner.
func (s *scanner) Exec(
	ctx context.Context,
	cmd task.Command,
) (msgpack.EncodedJSON, error) {
	switch cmd.Type {
	case testConnectionCommand:
		var args testConnectionArgs
		if err := unmarshalArgs(cmd, &args); err != nil {
			return nil, err
		}
		return nil, s.test(ctx, args)
	case browseCommand:
		var args browseArgs
		if err := unmarshalArgs(cmd, &args); err != nil {
			return nil, err
		}
		res, err := s.browse(ctx, args)
		if err != nil {
			return nil, err
		}
		return msgpack.NewEncodedJSON(res)
	case sampleCommand:
		var args sampleArgs
		if err := unmarshalArgs(cmd, &args); err != nil {
			return nil, err
		}
		res, err := s.sample(ctx, args)
		if err != nil {
			return nil, err
		}
		return msgpack.NewEncodedJSON(res)
	case browseSparkplugCommand:
		res, err := s.browseSparkplug(ctx, cmd)
		if err != nil {
			return nil, err
		}
		return msgpack.NewEncodedJSON(res)
	}
	return nil, driver.ErrUnsupportedCommand
}

// unmarshalArgs decodes the arguments of cmd into args.
func unmarshalArgs(cmd task.Command, args any) error {
	if err := cmd.Args.Unmarshal(args); err != nil {
		return errors.Wrapf(validate.ErrValidation, "invalid arguments: %s", err)
	}
	return nil
}

// probe reports whether a client can connect to the broker of cfg.
func probe(
	ctx context.Context,
	ins alamos.Instrumentation,
	cfg clientConfig,
	operationTimeout time.Duration,
) error {
	_, disconnect, err := open(
		ctx,
		ins,
		paho.NewClient,
		newClientOptions(cfg, operationTimeout),
		operationTimeout,
	)
	if err != nil {
		return err
	}
	disconnect()
	return nil
}

func (s *scanner) browse(ctx context.Context, args browseArgs) (browseResult, error) {
	heard, err := s.hear(ctx, args)
	if err != nil {
		return browseResult{}, err
	}
	topics := make([]browsedTopic, len(heard.topics))
	listened := heard.listened.Seconds()
	for i, t := range heard.topics {
		t.Rate = float64(t.Count-t.retained) / listened
		t.infer()
		topics[i] = t.browsedTopic
	}
	kept, truncated, err := driver.Fit(browseResult{}, [][]browsedTopic{topics})
	if err != nil {
		return browseResult{}, err
	}
	return browseResult{
		Topics:    kept[0],
		Truncated: heard.truncated || truncated,
	}, nil
}

// browseDuration returns the time that a browse listens for, from its argument in
// milliseconds.
func browseDuration(ms int) time.Duration {
	duration := time.Duration(ms) * time.Millisecond
	if duration <= 0 {
		duration = defaultBrowseDuration
	}
	return min(duration, maxBrowseDuration)
}

// browseConfig returns the properties of a browse's broker device and the config of its
// client. A browse has its own client and client ID. A wildcard subscription on the
// shared connection would overlap the subscriptions of the tasks. It returns a
// driver.Failure when the properties of the device are not valid.
func (s *scanner) browseConfig(
	ctx context.Context,
	key device.Key,
) (properties, clientConfig, error) {
	var dev device.Device
	if err := s.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		return s.device.NewRetrieve().
			Where(device.MatchKeys(key)).
			Entry(&dev).
			Exec(ctx, snap)
	}); err != nil {
		return properties{}, clientConfig{}, err
	}
	props, err := parseProperties(dev)
	if err != nil {
		return properties{}, clientConfig{}, err
	}
	cfg, err := newClientConfigOf(dev, props)
	if err != nil {
		return properties{}, clientConfig{}, err
	}
	// A broker drops the older of two sessions with one client ID, so each browse and
	// sample derives an ID of its own.
	cfg.clientID = deriveClientID(uuid.New().String())
	// A browse is never the host application, so it sets no STATE last will.
	cfg.hostID = ""
	return props, cfg, nil
}
