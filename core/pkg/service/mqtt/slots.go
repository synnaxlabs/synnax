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
	"strings"

	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/mqtt/broker"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// readSlots returns the channel of each field that a plain entry of cfg reads, and the
// channel of each Sparkplug B entry.
func (s *Service) readSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
	reads read.Resolver,
) ([]config.Slot, error) {
	if cfg.Device == nil {
		return nil, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "choose a broker"), "device",
		)
	}
	var b broker.Broker
	if err := s.Brokers.NewRetrieve().
		Where(broker.MatchKeys(*cfg.Device)).
		Entry(&b).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	var slots []config.Slot
	for i, e := range cfg.Entries {
		switch entry := e.Variant.(type) {
		case PlainReadEntry:
			prefix := channel.EscapeName(b.Name) + "_" + channel.EscapeName(entry.Topic)
			ofEntry, err := reads.Slots(ctx, snap, []read.SlotRead{{
				Read:     readOf(i, entry),
				Keys:     []string{"entries", entry.Key},
				Prefix:   prefix,
				Disabled: entry.Disabled,
			}})
			if err != nil {
				return nil, err
			}
			slots = append(slots, ofEntry...)
		case SparkplugReadEntry:
			slots = append(slots, tagOf(i, entry).Slots(
				config.Slot{
					Name:     tagName(b.Name, entry),
					DataType: entry.DataType,
					Entry:    "tag " + entry.Tag,
					Disabled: entry.Disabled,
				},
				[]string{"entries", entry.Key},
				takesTags,
			)...)
		}
	}
	return slots, nil
}

// tagName returns the name of the channel that a deploy makes for e, a tag on the
// broker with the given name.
func tagName(brokerName string, e SparkplugReadEntry) string {
	if e.Name != "" {
		return e.Name
	}
	levels := []string{brokerName, e.Group, e.EdgeNode}
	if e.Device != "" {
		levels = append(levels, e.Device)
	}
	return channel.EscapeName(strings.Join(append(levels, e.Tag), "_"))
}
