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
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"uuid"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/eclipse/paho.mqtt.golang/packets"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/service/driver"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	xjson "github.com/synnaxlabs/x/json"
	"github.com/synnaxlabs/x/payload"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
	"golang.org/x/net/proxy"
)

const (
	defaultSampleCount    = 20
	maxSampleCount        = 1000
	defaultSampleDuration = 5 * time.Second
	// maxSampleTopics is the most topics that a sample keeps.
	maxSampleTopics = 500
	// sampleByteLimit is the most payload bytes that a sample holds while it reads.
	sampleByteLimit = 16 << 20
)

// testConnectionArgs describe a broker that need not be a stored device yet, so that
// the Console can test a connection before it saves the device.
type testConnectionArgs struct {
	// Device is the key of the broker device that the test edits. Empty for a broker
	// that is not a device yet.
	Device device.Key `json:"device"`
	// Location is the host of the broker.
	Location string `json:"location"`
	// Properties are the connection properties of the broker device.
	Properties msgpack.EncodedJSON `json:"properties"`
}

// test tests a connection to the broker of args one stage at a time: dial, TLS, and
// connect, where the broker checks the credentials. It returns a driver.Failure for the
// first stage that fails. A broker whose tasks hold a connection with the same settings
// reports that connection instead. A test does not connect with the client ID of a
// connection that tasks hold, because the broker would drop that connection. It
// returns a driver.Failure when the properties of args are not valid or a certificate
// file fails to load, and the error of ctx when ctx ends first.
func (s *scanner) test(ctx context.Context, args testConnectionArgs) error {
	dev := device.Device{
		Key:        args.Device,
		Location:   args.Location,
		Properties: args.Properties,
	}
	props, err := parseProperties(dev)
	if err != nil {
		return err
	}
	cfg, err := newClientConfigOf(dev, props)
	if err != nil {
		return err
	}
	held, connected, inUse := s.pool.running(args.Device)
	if inUse && held.equal(cfg) {
		if !connected {
			return driver.Failure{
				Message: "Connection down",
				Description: "The tasks of this broker hold a connection with these " +
					"settings. It is down and tries again on its own.",
			}
		}
		return nil
	}
	// A broker drops the older of two sessions with one client ID, so each test derives
	// an ID of its own. A set ID is kept, because a broker can allow only it.
	if props.ClientID == "" {
		cfg.clientID = deriveClientID(uuid.New().String())
	}
	if err = dialBroker(ctx, cfg, s.operationTimeout); err == nil {
		if inUse && held.clientID == cfg.clientID {
			return driver.Failure{
				Message: "Client ID in use",
				Description: fmt.Sprintf(
					"A running task of this broker connects with client ID %q. The "+
						"broker would drop that task to let the test log in with the "+
						"same ID. Stop the tasks of this broker to test these settings.",
					cfg.clientID,
				),
			}
		}
		if err = probe(ctx, s.ins, cfg, s.operationTimeout); err != nil {
			err = connectFailure(err)
		}
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// dialBroker dials the broker of cfg and, when cfg uses TLS, completes a handshake. It
// returns a driver.Failure when the broker is not reachable.
func dialBroker(
	ctx context.Context,
	cfg clientConfig,
	operationTimeout time.Duration,
) error {
	u, err := url.Parse(cfg.url)
	if err != nil {
		return err
	}
	addr := u.Host
	dialCtx, cancel := context.WithTimeout(ctx, operationTimeout)
	defer cancel()
	conn, err := proxy.Dial(dialCtx, "tcp", addr)
	if err != nil {
		return driver.Failure{
			Message: "Failed to reach broker",
			Description: fmt.Sprintf(
				"Could not reach %s: %s. Check the host and the port, and that the "+
					"network of the Core can reach the broker.",
				addr, err,
			),
		}
	}
	if cfg.tls != nil {
		err = driver.Handshake(dialCtx, conn, addr, cfg.tls)
	}
	if cErr := conn.Close(); cErr != nil && !errors.Is(cErr, net.ErrClosed) {
		return cErr
	}
	return err
}

// connect dials the broker of cfg, as a connection test does, and then opens a client
// with opts. It returns a driver.Failure when the broker is not reachable or refuses
// the client, and the error of ctx when ctx ends first.
func connect(
	ctx context.Context,
	ins alamos.Instrumentation,
	cfg clientConfig,
	opts *paho.ClientOptions,
	operationTimeout time.Duration,
) (*session, func(), error) {
	err := dialBroker(ctx, cfg, operationTimeout)
	if err == nil {
		client, disconnect, oErr := open(
			ctx, ins, paho.NewClient, opts, operationTimeout,
		)
		if oErr == nil {
			return client, disconnect, nil
		}
		err = connectFailure(oErr)
	}
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	return nil, nil, err
}

func connectFailure(err error) error {
	switch {
	case errors.Is(err, packets.ErrorRefusedNotAuthorised),
		errors.Is(err, packets.ErrorRefusedBadUsernameOrPassword):
		return driver.Failure{
			Message:     "Authentication failed",
			Description: fmt.Sprintf("%s. Check the username and the password.", err),
		}
	case errors.Is(err, packets.ErrorRefusedIDRejected):
		return driver.Failure{
			Message: "Client ID rejected",
			Description: fmt.Sprintf(
				"%s. Set a client ID that the broker accepts.", err,
			),
		}
	case errors.Is(err, packets.ErrorRefusedServerUnavailable):
		return driver.Failure{
			Message:     "Broker not available",
			Description: fmt.Sprintf("%s. Try again later.", err),
		}
	default:
		return driver.Failure{
			Message: "Failed to connect",
			Description: fmt.Sprintf(
				"%s. Check that the TLS setting matches the port of the broker.", err,
			),
		}
	}
}

// browseArgs select what a browse listens to.
type browseArgs struct {
	// Device is the key of the broker device to browse.
	Device device.Key `json:"device"`
	// Filter is the topic filter to subscribe to. Empty selects every topic.
	Filter string `json:"filter"`
	// Duration is the longest time to listen for, in milliseconds. Zero selects 3 s,
	// and the most is 20 s. A browse ends early once its answer is full.
	Duration int `json:"duration"`
	// Limit is the most topics to return. Zero selects 500, and the most is 5,000.
	Limit int `json:"limit"`
}

// heardTopic is what a browse heard on one topic. It holds what the answer shows of the
// last message, not the message.
type heardTopic struct {
	browsedTopic
	// retained is the number of retained messages heard.
	retained int
	// inferrer holds the shapes of every message heard, except a retained message heard
	// after a live one.
	inferrer *xjson.Inferrer
}

// infer sets the shapes of the messages heard.
func (t *heardTopic) infer() { t.Shapes = t.inferrer.Shapes() }

// heard is what a browse heard on each topic.
type heard struct {
	topics    []*heardTopic
	truncated bool
	// listened is how long the browse listened for.
	listened time.Duration
}

// hear listens to the filter of args for its duration, and keeps what the answer shows
// of the last message of each topic. Once it has listened for minBrowseListen, it ends
// early when the answer is full: the topics no longer fit, or more topics than the
// limit arrived.
func (s *scanner) hear(ctx context.Context, args browseArgs) (heard, error) {
	if args.Filter == "" {
		args.Filter = defaultBrowseFilter
	}
	if args.Limit <= 0 {
		args.Limit = defaultBrowseLimit
	}
	args.Limit = min(args.Limit, maxBrowseLimit)
	var (
		mu  sync.Mutex
		res heard
		by  = make(map[string]*heardTopic)
		// changed holds the topics that a message changed since the last check.
		changed = make(set.Set[*heardTopic])
		// encoded holds the answer of each topic as of the last check.
		encoded = make(map[*heardTopic]jsontext.Value)
	)
	// full reports whether the answer is full. It encodes only the topics that changed
	// since the last check, and fits their encodings outside the lock.
	full := func() (bool, error) {
		mu.Lock()
		if res.truncated {
			mu.Unlock()
			return true, nil
		}
		if len(changed) == 0 {
			mu.Unlock()
			return false, nil
		}
		for t := range changed {
			t.infer()
			b, err := json.Marshal(t.browsedTopic)
			if err != nil {
				mu.Unlock()
				return false, err
			}
			encoded[t] = b
		}
		clear(changed)
		answers := slices.Collect(maps.Values(encoded))
		mu.Unlock()
		_, cut, err := driver.Fit(browseResult{}, [][]jsontext.Value{answers})
		if cut {
			// A message can shrink the answer before the browse fits it again, and
			// the browse must still say that it ended early.
			mu.Lock()
			res.truncated = true
			mu.Unlock()
		}
		return cut, err
	}
	listened, err := s.listen(
		ctx,
		args.Device,
		[]string{args.Filter},
		browseDuration(args.Duration),
		func(m paho.Message) bool {
			mu.Lock()
			defer mu.Unlock()
			t, seen := by[m.Topic()]
			if !seen {
				if len(by) >= args.Limit {
					res.truncated = true
					return false
				}
				t = &heardTopic{Topic: m.Topic(), inferrer: xjson.NewInferrer()}
				by[m.Topic()] = t
			}
			t.Count++
			if m.Retained() {
				t.retained++
				// The retained message was written before each live message of the
				// subscription, but a broker can send it after one. It is then older
				// than the last message, so the inferrer must not read it out of order.
				if t.Count > t.retained {
					return false
				}
			}
			p := m.Payload()
			t.LastSeen, t.Retained = telem.Now(), m.Retained()
			t.Format, t.Payload = payload.FormatJSON, ""
			if !t.inferrer.Add(p, t.LastSeen) {
				t.Format = driver.FormatOf(p)
			}
			if t.Format != payload.FormatBinary {
				t.Payload = driver.CutText(p, browsePayloadLimit)
			}
			changed.Add(t)
			return false
		},
		full,
	)
	if err != nil {
		return heard{}, err
	}
	mu.Lock()
	defer mu.Unlock()
	res.listened = listened
	for _, t := range by {
		res.topics = append(res.topics, t)
	}
	slices.SortFunc(res.topics, func(a, b *heardTopic) int {
		return strings.Compare(a.Topic, b.Topic)
	})
	return res, nil
}

// sampleArgs select the messages that a sample reads.
type sampleArgs struct {
	// Device is the key of the broker device to sample.
	Device device.Key `json:"device"`
	// Topics are the topic filters to subscribe to.
	Topics []string `json:"topics"`
	// Count is the most messages to keep from each topic. Zero selects 20, and the most
	// is 1,000.
	Count int `json:"count"`
	// Duration is the longest time to listen for, in milliseconds. Zero selects 5 s,
	// and the most is 20 s.
	Duration int `json:"duration"`
}

// sampledMessage is one message that a sample read.
type sampledMessage struct {
	// Time is the time that the message arrived.
	Time telem.TimeStamp `json:"time"`
	// Format is the format of the whole payload.
	Format payload.Format `json:"format"`
	// Payload is the start of the payload, from at most 16 KiB: text when Format is
	// json or text, and hex digits otherwise.
	Payload string `json:"payload"`
	// Truncated is true when the Core cut the payload at the sample limit.
	Truncated bool `json:"truncated"`
	// Retained is true when the message is the retained message of its topic.
	Retained bool `json:"retained"`
}

// sampledTopic is the sample of one topic.
type sampledTopic struct {
	// Topic is the name of the topic.
	Topic string `json:"topic"`
	// Messages are the messages read, in the order that they were written: the retained
	// message first, then the others in the order that they arrived.
	Messages []sampledMessage `json:"messages"`
}

// sampleResult is the data that answers a sample.
type sampleResult struct {
	// Topics are the topics read, sorted by name.
	Topics []sampledTopic `json:"topics"`
	// Shapes are the shapes of the JSON payloads. The source of a shape is a topic.
	Shapes []xjson.Shape `json:"shapes"`
	// Truncated is true when the broker delivered more topics or payload bytes than a
	// sample holds, or when the messages read do not all fit in the answer. The shapes
	// still come from every message read.
	Truncated bool `json:"truncated"`
}

// heardMessage is a message that a sample read, with its whole payload.
type heardMessage struct {
	sampledMessage
	payload []byte
}

// sample listens to the topics of args until each holds args.Count messages, or until
// args.Duration passes when a topic is a wildcard filter, and infers the shapes of the
// payloads. The answer keeps the messages that driver.Fit keeps, and the shapes come
// from every message read.
func (s *scanner) sample(ctx context.Context, args sampleArgs) (sampleResult, error) {
	if err := validateSampleTopics(args.Topics); err != nil {
		return sampleResult{}, err
	}
	count := min(max(cmp.Or(args.Count, defaultSampleCount), 1), maxSampleCount)
	duration := min(
		cmp.Or(time.Duration(args.Duration)*time.Millisecond, defaultSampleDuration),
		maxBrowseDuration,
	)
	// Only a set of exact topics can be complete before the duration ends.
	literal := !slices.ContainsFunc(args.Topics, func(t string) bool {
		return strings.ContainsAny(t, "+#")
	})
	h := &hearing{
		by:      make(map[string][]heardMessage),
		count:   count,
		literal: literal,
		topics:  len(args.Topics),
	}
	if _, err := s.listen(
		ctx, args.Device, args.Topics, duration, h.hear, nil,
	); err != nil {
		return sampleResult{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	by, truncated := h.by, h.truncated
	res, sampled := newSampleResult(by)
	kept, cut, err := driver.Fit(res, sampled)
	if err != nil {
		return sampleResult{}, err
	}
	for i := range res.Topics {
		res.Topics[i].Messages = kept[i]
	}
	res.Truncated = truncated || cut
	return res, nil
}

// hearing holds the messages that a sample hears on each topic.
type hearing struct {
	mu sync.Mutex
	by map[string][]heardMessage
	// count is the number of messages to hear on each topic.
	count int
	// literal is true when every topic is exact, so the sample can end once each
	// topic holds count messages.
	literal bool
	topics  int
	// full is the number of topics that hold count messages.
	full      int
	held      int
	truncated bool
}

// hear keeps m unless its topic is full, the sample holds too many topics, or the
// payload passes the byte limit. It returns true when the sample is complete.
func (h *hearing) hear(m paho.Message) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	messages, seen := h.by[m.Topic()]
	payload := m.Payload()
	switch {
	case seen && len(messages) == h.count:
		return false
	case !seen && len(h.by) == maxSampleTopics:
		h.truncated = true
		return false
	case h.held+len(payload) > sampleByteLimit:
		h.truncated = true
		return true
	}
	h.held += len(payload)
	msg := heardMessage{Time: telem.Now(), Retained: m.Retained(), payload: payload}
	// The retained message was written before each live message of the subscription,
	// but a broker can send it after one.
	if m.Retained() {
		h.by[m.Topic()] = slices.Insert(messages, 0, msg)
	} else {
		h.by[m.Topic()] = append(messages, msg)
	}
	if len(h.by[m.Topic()]) == h.count {
		h.full++
	}
	return h.literal && h.full >= h.topics
}

// validateSampleTopics checks that topics is not empty and has no repeats.
func validateSampleTopics(topics []string) error {
	if len(topics) == 0 {
		return errors.Wrap(validate.ErrValidation, "topics: must be non-empty")
	}
	for i, topic := range topics {
		if slices.Index(topics, topic) < i {
			return errors.Wrapf(
				validate.ErrValidation, "topics: must not repeat %q", topic,
			)
		}
	}
	return nil
}

// newSampleResult returns a result with a topic for each topic in by, sorted by name,
// and the shapes of every message heard. It returns the sampled messages of each
// topic in the same order.
func newSampleResult(by map[string][]heardMessage) (sampleResult, [][]sampledMessage) {
	var (
		names   = slices.Sorted(maps.Keys(by))
		sampled = make([][]sampledMessage, len(names))
		docs    []xjson.Document
	)
	for _, name := range names {
		for _, m := range by[name] {
			docs = append(
				docs,
				xjson.Document{Source: name, Data: m.payload, Time: m.Time},
			)
		}
	}
	shapes, samples := driver.Infer(docs, driver.FormatOf)
	res := sampleResult{Topics: make([]sampledTopic, len(names)), Shapes: shapes}
	d := 0
	for i, name := range names {
		res.Topics[i].Topic = name
		for _, m := range by[name] {
			msg := m.sampledMessage
			s := samples[d]
			d++
			msg.Format, msg.Payload, msg.Truncated = s.Format, s.Payload, s.Truncated
			sampled[i] = append(sampled[i], msg)
		}
	}
	return res, sampled
}

// listen subscribes a client of its own to filters on the broker device key, and passes
// each message to handle until duration passes, ctx ends, handle returns true, or full
// returns true. A nil full is never true. listen checks full each fullCheckInterval,
// once it has listened for min(duration, minBrowseListen) after the broker took the
// subscription, and returns the error of full. It returns how long it listened, from
// the subscribe request to its end, so that a rate covers every message it counts.
func (s *scanner) listen(
	ctx context.Context,
	key device.Key,
	filters []string,
	duration time.Duration,
	handle func(paho.Message) (stop bool),
	full func() (bool, error),
) (time.Duration, error) {
	_, cfg, err := s.browseConfig(ctx, key)
	if err != nil {
		return 0, err
	}
	var (
		stopped = make(chan struct{})
		once    sync.Once
	)
	opts := newClientOptions(cfg, s.operationTimeout)
	opts.SetDefaultPublishHandler(func(_ paho.Client, m paho.Message) {
		if handle(m) {
			once.Do(func() { close(stopped) })
		}
	})
	client, disconnect, err := connect(ctx, s.ins, cfg, opts, s.operationTimeout)
	if err != nil {
		return 0, err
	}
	defer disconnect()
	subs := make(map[string]byte, len(filters))
	for _, f := range filters {
		subs[f] = 0
	}
	start := time.Now()
	token := client.SubscribeMultiple(subs, nil)
	if err = waitSubscribe(ctx, token, s.operationTimeout); err != nil {
		return 0, err
	}
	subscribed := time.Now()
	earliest := min(duration, minBrowseListen)
	timer := time.NewTimer(duration)
	defer timer.Stop()
	ticker := time.NewTicker(fullCheckInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-timer.C:
			return time.Since(start), nil
		case <-stopped:
			return time.Since(start), nil
		case <-ticker.C:
			if full == nil || time.Since(subscribed) < earliest {
				continue
			}
			done, err := full()
			if err != nil {
				return 0, err
			}
			if done {
				return time.Since(start), nil
			}
		}
	}
}
