// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package http

import (
	"context"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/common/wiring"
	"github.com/synnaxlabs/synnax/pkg/service/http/server"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
)

// slots returns the slots of c, joined with its server. It leaves out a field that
// its ICD lacks, and an endpoint whose ICD lacks its request.
func (r readResolver) slots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
) ([]wiring.Slot, error) {
	icds, err := icdsOf(ctx, snap, r.icds, lo.FilterMap(
		c.Endpoints,
		func(e ReadEndpoint, _ int) (icd.Key, bool) {
			return lo.FromPtr(e.ICD), e.ICD != nil
		},
	), nil)
	if err != nil {
		return nil, err
	}
	dev := config.DeviceID(c.Device, server.ResourceID)
	pointers := pointersOf(icds)
	var slots []wiring.Slot
	for i, ep := range c.Endpoints {
		if ep.ICD == nil || ep.Request == nil {
			continue
		}
		req, ok := requestOf(icds[*ep.ICD], ep.Request.Message, ep.Request.Bindings)
		if !ok {
			continue
		}
		for j, msg := range ep.Messages {
			for k := range msg.Bindings {
				b := &msg.Bindings[k]
				pointer, ok := pointers[fieldOf{
					icd:     *ep.ICD,
					message: msg.Message,
					field:   b.Field,
				}]
				if !ok {
					continue
				}
				slots = append(slots, wiring.Slot{
					Device: dev,
					Place:  server.ReadPlace(req.method, req.path, req.query, pointer),
					Path: []string{
						"endpoints", strconv.Itoa(i),
						"messages", strconv.Itoa(j),
						"bindings", strconv.Itoa(k),
						"channel",
					},
					Channel: b.Channel,
					Set:     func(key channel.Key) { b.Channel = key },
				})
			}
		}
	}
	return wiring.Join(ctx, snap, slots, r.servers.Places)
}

// slots returns the slots of c, joined with its server. It leaves out an endpoint
// whose ICD lacks its request.
func (r writeResolver) slots(
	ctx context.Context,
	snap gorp.Snapshot,
	c *WriteConfig,
) ([]wiring.Slot, error) {
	icds, err := icdsOf(ctx, snap, r.icds, lo.FilterMap(
		c.Endpoints,
		func(e WriteEndpoint, _ int) (icd.Key, bool) {
			return lo.FromPtr(e.ICD), e.ICD != nil
		},
	), nil)
	if err != nil {
		return nil, err
	}
	dev := config.DeviceID(c.Device, server.ResourceID)
	var slots []wiring.Slot
	for i, ep := range c.Endpoints {
		if ep.ICD == nil || ep.Message == nil {
			continue
		}
		req, ok := requestOf(icds[*ep.ICD], ep.Message.Message, ep.Message.Bindings)
		if !ok {
			continue
		}
		for j := range ep.Message.Bindings {
			b := &ep.Message.Bindings[j]
			bound, ok := b.Variant.(icd.ChannelWriteBinding)
			if !ok {
				continue
			}
			slots = append(slots, wiring.Slot{
				Device: dev,
				Place:  server.WritePlace(req.method, req.path, req.query, bound.Field),
				Path: []string{
					"endpoints", strconv.Itoa(i),
					"message", "bindings", strconv.Itoa(j),
					"channel",
				},
				Channel: bound.Channel,
				Set: func(key channel.Key) {
					bound.Channel = key
					b.Variant = bound
				},
			})
		}
	}
	return wiring.Join(ctx, snap, slots, r.servers.Places)
}
