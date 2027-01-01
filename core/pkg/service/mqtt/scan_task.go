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

	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xjson "github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const (
	// testConnectionCommand tests the connection to a broker, which need not be stored.
	testConnectionCommand = "test_connection"
	// browseCommand lists the topics that a broker delivers for a time.
	browseCommand = "browse"
	// sampleCommand reads messages from topics of a broker and infers their shapes.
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
	// Rate is the number of messages per second over the time that the browse listened,
	// without a retained message.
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
	ins     alamos.Instrumentation
	pool    *pool
	brokers brokers
	// rack is the rack that each broker a command names must be on.
	rack rack.Key
	// operationTimeout bounds one connect, subscribe, or publish of a probe or a
	// browse.
	operationTimeout time.Duration
	newClient        clientFactory
}

var _ driver.Scanner[broker.Broker] = (*scanner)(nil)

// brokerResources returns the brokers on rackKey, for a scan task to check.
func brokerResources(
	brokers *broker.Service,
	rackKey rack.Key,
) driver.Resources[broker.Key, broker.Broker, *broker.Broker, broker.StatusDetails] {
	return driver.Resources[broker.Key, broker.Broker, *broker.Broker, broker.StatusDetails]{
		Observe: brokers.Observe(),
		Retrieve: func(ctx context.Context, snap gorp.Snapshot) ([]broker.Broker, error) {
			var found []broker.Broker
			err := brokers.NewRetrieve().
				Where(broker.MatchRacks(rackKey)).
				Entries(&found).
				Exec(ctx, snap)
			return found, err
		},
		Owns: func(b broker.Broker) bool { return b.Rack == rackKey },
		Name: func(b broker.Broker) string { return b.Name },
		Details: func(b broker.Broker, connected bool) broker.StatusDetails {
			return broker.StatusDetails{
				Rack:      b.Rack,
				Broker:    b.Key,
				Connected: connected,
			}
		},
		Connected: func(d broker.StatusDetails) bool { return d.Connected },
	}
}

// Check implements driver.Scanner. A broker with running tasks reports the state of
// their shared connection, and the error of the last edit of its settings that the
// connection could not take. Any other broker gets a test connection.
func (s *scanner) Check(ctx context.Context, b broker.Broker) error {
	pooled, connected, err := s.pool.state(b.Key)
	if err != nil || connected {
		return err
	}
	if pooled {
		return errReconnecting
	}
	var cfg clientConfig
	if err := s.brokers.db.WithSnapshot(ctx, func(snap gorp.Snapshot) error {
		lookup := s.brokers.secrets.Lookup(ctx, snap)
		cfg, err = s.brokers.clientConfig(ctx, snap, b, lookup)
		return err
	}); err != nil {
		return err
	}
	// A task can connect while the probe runs, and a broker drops the older of two
	// sessions with one client ID.
	cfg.clientID = deriveClientID(b.Key.String() + "/probe")
	return s.probe(ctx, cfg)
}

// Exec implements driver.Scanner.
func (s *scanner) Exec(
	ctx context.Context,
	cmd task.Command,
) (msgpack.EncodedJSON, error) {
	switch cmd.Type {
	case testConnectionCommand:
		return nil, s.testConnection(ctx, cmd)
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

// probe reports whether a client can connect to the broker of cfg. Its error is a
// driver.Failure that says why the broker is not reachable or refused the client.
func (s *scanner) probe(ctx context.Context, cfg clientConfig) error {
	_, disconnect, err := s.connect(
		ctx, cfg, newClientOptions(cfg, s.operationTimeout),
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

// browseConfig returns the broker of a browse and the config of its client. A browse
// has its own client and client ID. A wildcard subscription on the shared connection
// would overlap the subscriptions of the tasks. It returns a validation error when key
// names no broker on the rack of the scan task, and a driver.Failure when the settings
// of the broker are not valid.
func (s *scanner) browseConfig(
	ctx context.Context,
	key broker.Key,
) (broker.Broker, clientConfig, error) {
	var named *broker.Key
	if key != uuid.Nil() {
		named = &key
	}
	b, err := s.brokers.onRack(ctx, "broker", named, s.rack)
	if err != nil {
		return broker.Broker{}, clientConfig{}, err
	}
	cfg, err := s.brokers.config(ctx, key)
	if errors.Is(err, validate.ErrValidation) {
		return broker.Broker{}, clientConfig{}, settingsFailure(err)
	}
	if err != nil {
		return broker.Broker{}, clientConfig{}, err
	}
	// A broker drops the older of two sessions with one client ID, so each browse and
	// sample derives an ID of its own.
	cfg.clientID = deriveClientID(uuid.New().String())
	// A browse is never the host application, so it sets no STATE last will.
	cfg.hostID = ""
	return b, cfg, nil
}
