// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package kafka

import (
	"context"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/icd/read"
	"github.com/synnaxlabs/synnax/pkg/service/icd/write"
	"github.com/synnaxlabs/synnax/pkg/service/kafka/cluster"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
)

// slotPrefix returns the prefix of the names of the channels that a deploy makes for a
// record of topic, on the cluster with key.
func (s *Service) slotPrefix(
	ctx context.Context,
	snap gorp.Snapshot,
	key *cluster.Key,
) (func(topic, recordKey string) string, error) {
	if key == nil {
		return nil, validate.PathedError(
			errors.Wrap(validate.ErrValidation, "choose a cluster"), "device",
		)
	}
	var c cluster.Cluster
	if err := s.Clusters.NewRetrieve().
		Where(cluster.MatchKeys(*key)).
		Entry(&c).
		Exec(ctx, snap); err != nil {
		return nil, err
	}
	return func(topic, recordKey string) string {
		prefix := channel.EscapeName(c.Name) + "_" + channel.EscapeName(topic)
		if recordKey == "" {
			return prefix
		}
		return prefix + "_" + channel.EscapeName(recordKey)
	}, nil
}

// readSlots returns the channel of each field that a record of cfg reads.
func (s *Service) readSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) ([]config.Slot, error) {
	prefix, err := s.slotPrefix(ctx, snap, cfg.Device)
	if err != nil {
		return nil, err
	}
	return s.resolver.reads.Slots(
		ctx, snap, lo.FlatMap(cfg.Topics, func(topic ReadTopic, t int) []read.SlotRead {
			return lo.Map(topic.Records, func(rec ReadRecord, i int) read.SlotRead {
				return read.SlotRead{
					Read:          readOf(t, i, topic.Name, rec),
					Keys:          []string{"topics", topic.Key, "records", rec.Key},
					Prefix:        prefix(topic.Name, rec.RecordKey),
					Disabled:      rec.Disabled,
					VirtualShared: true,
				}
			})
		}),
	)
}

// writeSlots returns the command channel of each field that a target of cfg sends.
func (s *Service) writeSlots(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
) ([]config.Slot, error) {
	prefix, err := s.slotPrefix(ctx, snap, cfg.Device)
	if err != nil {
		return nil, err
	}
	return s.writes.writes.Slots(
		ctx, snap, lo.Map(cfg.Targets, func(t WriteTarget, i int) write.SlotWrite {
			return write.SlotWrite{
				Write:    writeOf(i, t),
				Keys:     []string{"targets", t.Key, "message"},
				Prefix:   prefix(t.Topic, t.RecordKey),
				Disabled: t.Disabled,
			}
		}),
	)
}
