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
	"fmt"
	"slices"
	"sort"
	"sync"
	"time"

	paho "github.com/eclipse/paho.mqtt.golang"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/sparkplug"
	"github.com/synnaxlabs/synnax/pkg/service/task"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
)

const (
	// browseSparkplugCommand lists the edge nodes of a broker, or the tags of one edge
	// node.
	browseSparkplugCommand = "browse_sparkplug"
	// birthQuiet is the silence after a node birth that ends a browse of its tags. The
	// births of the devices follow the birth of their edge node at once.
	birthQuiet = 500 * time.Millisecond
)

type browseSparkplugArgs struct {
	// Broker is the key of the broker to browse.
	Broker broker.Key `json:"broker"`
	// Group limits a browse for edge nodes to one group ID.
	Group string `json:"group"`
	// EdgeNode selects a browse for the tags of this edge node of Group. Empty selects
	// a browse for edge nodes.
	EdgeNode string `json:"edge_node"`
	// Duration is the longest time to listen for, in milliseconds. Zero selects 3 s.
	Duration int `json:"duration"`
}

// browsedNode is one edge node that a browse heard.
type browsedNode struct {
	Group    string   `json:"group"`
	EdgeNode string   `json:"edge_node"`
	Devices  []string `json:"devices"`
}

// browsedTag is one tag of a birth message.
type browsedTag struct {
	// Device is the device ID. Empty for a tag of the edge node.
	Device string `json:"device"`
	Name   string `json:"name"`
	// DataType is the config form of the Sparkplug B data type, or its name in the
	// specification for a type with no config form.
	DataType string `json:"data_type"`
	// Value is the text of the value in the birth message.
	Value string `json:"value"`
	// Supported is true when a read task can take the values of the tag.
	Supported bool `json:"supported"`
}

type browseSparkplugResult struct {
	// Nodes holds the edge nodes of a browse for edge nodes.
	Nodes []browsedNode `json:"nodes"`
	// Tags holds the tags of a browse of one edge node.
	Tags []browsedTag `json:"tags"`
}

func (s *scanner) browseSparkplug(
	ctx context.Context,
	cmd task.Command,
) (browseSparkplugResult, error) {
	var (
		args browseSparkplugArgs
		res  = browseSparkplugResult{Nodes: []browsedNode{}, Tags: []browsedTag{}}
	)
	if err := unmarshalArgs(cmd, &args); err != nil {
		return browseSparkplugResult{}, err
	}
	b, cfg, err := s.browseConfig(ctx, args.Broker)
	if err != nil {
		return browseSparkplugResult{}, err
	}
	duration := browseDuration(args.Duration)
	if args.EdgeNode == "" {
		if args.Group != "" {
			if err := sparkplug.ValidateID("group", args.Group); err != nil {
				return browseSparkplugResult{}, err
			}
		}
		if res.Nodes, err = browseNodes(
			ctx,
			s.ins,
			cfg,
			s.operationTimeout,
			nodeFilters(b, args.Group),
			duration,
		); err != nil {
			return browseSparkplugResult{}, err
		}
		return res, nil
	}
	node := sparkplug.NodeID{Group: args.Group, EdgeNode: args.EdgeNode}
	if err := node.Validate(); err != nil {
		return browseSparkplugResult{}, err
	}
	if res.Tags, err = browseTags(
		ctx, s.ins, cfg, s.operationTimeout, node, duration,
	); err != nil {
		return browseSparkplugResult{}, err
	}
	return res, nil
}

// nodeFilters returns the topic filters of a browse for edge nodes: the group that
// the user gave, else the groups of the broker, else every group.
func nodeFilters(b broker.Broker, group string) []string {
	if group != "" {
		return sparkplug.GroupFilters([]string{group})
	}
	return sparkplug.GroupFilters(b.Sparkplug.Groups)
}

// browseNodes lists the edge nodes and devices that publish during duration. An edge
// node reports by exception, so a quiet one does not appear.
func browseNodes(
	ctx context.Context,
	ins alamos.Instrumentation,
	cfg clientConfig,
	operationTimeout time.Duration,
	filters []string,
	duration time.Duration,
) ([]browsedNode, error) {
	var (
		mu    sync.Mutex
		nodes = make(map[sparkplug.NodeID]set.Set[string])
	)
	opts := newClientOptions(cfg, operationTimeout)
	opts.SetDefaultPublishHandler(func(_ paho.Client, m paho.Message) {
		topic, err := sparkplug.ParseTopic(m.Topic())
		if err != nil || topic.Type == sparkplug.State {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if nodes[topic.Node] == nil {
			nodes[topic.Node] = make(set.Set[string])
		}
		if topic.Device != "" {
			nodes[topic.Node].Add(topic.Device)
		}
	})
	client, disconnect, err := connect(ctx, ins, cfg, opts, operationTimeout)
	if err != nil {
		return nil, err
	}
	defer disconnect()
	subs := make(map[string]byte, len(filters))
	for _, f := range filters {
		subs[f] = 0
	}
	token := client.SubscribeMultiple(subs, nil)
	if err := waitSubscribe(ctx, token, operationTimeout); err != nil {
		return nil, err
	}
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
	}
	mu.Lock()
	defer mu.Unlock()
	return sortedNodes(nodes), nil
}

// sortedNodes returns the edge nodes in nodes, each with its sorted devices, sorted by
// group and edge node.
func sortedNodes(nodes map[sparkplug.NodeID]set.Set[string]) []browsedNode {
	res := make([]browsedNode, 0, len(nodes))
	for id, devices := range nodes {
		n := browsedNode{
			Group: id.Group, EdgeNode: id.EdgeNode, Devices: make([]string, 0),
		}
		for d := range devices {
			n.Devices = append(n.Devices, d)
		}
		slices.Sort(n.Devices)
		res = append(res, n)
	}
	sort.Slice(res, func(i, j int) bool {
		if res[i].Group != res[j].Group {
			return res[i].Group < res[j].Group
		}
		return res[i].EdgeNode < res[j].EdgeNode
	})
	return res
}

// browseTags asks node for a rebirth and lists the tags of the births that follow.
func browseTags(
	ctx context.Context,
	ins alamos.Instrumentation,
	cfg clientConfig,
	operationTimeout time.Duration,
	node sparkplug.NodeID,
	duration time.Duration,
) ([]browsedTag, error) {
	var (
		host   = sparkplug.NewHost(sparkplug.DefaultRebirthInterval)
		births = make(chan sparkplug.Event, 16)
		// collected closes when the browse stops reading births.
		collected = make(chan struct{})
	)
	opts := newClientOptions(cfg, operationTimeout).SetOrderMatters(true)
	opts.SetDefaultPublishHandler(func(_ paho.Client, m paho.Message) {
		topic, err := sparkplug.ParseTopic(m.Topic())
		if err != nil || !topic.Type.InSession() {
			return
		}
		msg, err := sparkplug.Decode(topic, m.Payload())
		if err != nil {
			return
		}
		// Only the delivery goroutine of the client uses host.
		ev := host.Handle(msg)
		if ev.Type != sparkplug.NBirth && ev.Type != sparkplug.DBirth {
			return
		}
		select {
		case births <- ev:
		case <-collected:
		}
	})
	client, disconnect, err := connect(ctx, ins, cfg, opts, operationTimeout)
	if err != nil {
		return nil, err
	}
	defer disconnect()
	// A handler that waits on births must end before the client disconnects.
	defer close(collected)
	if err := requestRebirth(ctx, client, node, operationTimeout); err != nil {
		return nil, err
	}
	tags, born, err := collectBirths(ctx, births, node, duration)
	if err != nil {
		return nil, err
	}
	if !born {
		return nil, errors.Newf(
			"edge node %s did not answer the rebirth request", node,
		)
	}
	return sortedTags(tags), nil
}

// requestRebirth subscribes client to the messages of node and asks node for a rebirth.
func requestRebirth(
	ctx context.Context,
	client paho.Client,
	node sparkplug.NodeID,
	operationTimeout time.Duration,
) error {
	filters := make(map[string]byte)
	for _, filter := range node.Filters() {
		filters[filter] = 0
	}
	token := client.SubscribeMultiple(filters, nil)
	if err := waitSubscribe(ctx, token, operationTimeout); err != nil {
		return err
	}
	rebirth, err := sparkplug.EncodeRebirth(node, telem.Now())
	if err != nil {
		return err
	}
	return wait(ctx, client.Publish(
		rebirth.Topic, rebirth.QoS, rebirth.Retained, rebirth.Payload,
	), operationTimeout)
}

// collectBirths returns the tags of the births of node, until duration passes with no
// birth or birthQuiet passes after a birth. born is false when node sent no birth of
// an edge node.
func collectBirths(
	ctx context.Context,
	births <-chan sparkplug.Event,
	node sparkplug.NodeID,
	duration time.Duration,
) (tags map[tagID]browsedTag, born bool, err error) {
	tags = make(map[tagID]browsedTag)
	timer := time.NewTimer(duration)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, false, ctx.Err()
		case <-timer.C:
			return tags, born, nil
		case ev := <-births:
			if ev.Type == sparkplug.NBirth {
				born = true
				clear(tags)
			}
			for _, m := range ev.Metrics {
				if m.Name == sparkplug.BdSeqMetric {
					continue
				}
				id := tagID{node: node, device: ev.Device, name: m.Name}
				tags[id] = newBrowsedTag(ev.Device, m)
			}
			if born {
				timer.Reset(birthQuiet)
			}
		}
	}
}

// sortedTags returns the tags in tags sorted by device and name.
func sortedTags(tags map[tagID]browsedTag) []browsedTag {
	res := make([]browsedTag, 0, len(tags))
	for _, t := range tags {
		res = append(res, t)
	}
	sort.Slice(res, func(i, j int) bool {
		if res[i].Device != res[j].Device {
			return res[i].Device < res[j].Device
		}
		return res[i].Name < res[j].Name
	})
	return res
}

func newBrowsedTag(device string, m sparkplug.Metric) browsedTag {
	t := browsedTag{
		Device:    device,
		Name:      m.Name,
		DataType:  m.DataType.String(),
		Supported: m.DataType.Supported(),
	}
	for name, dt := range sparkplugTypes {
		if dt == m.DataType {
			t.DataType = string(name)
		}
	}
	if m.Value != nil {
		t.Value = fmt.Sprint(m.Value)
	}
	return t
}
