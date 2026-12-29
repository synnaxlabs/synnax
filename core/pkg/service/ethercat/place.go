// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package ethercat

import (
	"context"
	"regexp"
	"strconv"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/query"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

var entryAddressForm = regexp.MustCompile(
	`^0[xX]([0-9a-fA-F]{1,4}):([0-9a-fA-F]{1,2})$`,
)

// parseEntryAddress returns the index and the subindex that entryAddress names.
func parseEntryAddress(address string) (index uint16, subIndex uint8, err error) {
	m := entryAddressForm.FindStringSubmatch(address)
	if m == nil {
		return 0, 0, validate.Errorf(
			"the channel cannot use %q: its entry has an address such as %q",
			address, entryAddress(0x6000, 1),
		)
	}
	i, err := strconv.ParseUint(m[1], 16, 16)
	if err != nil {
		return 0, 0, err
	}
	s, err := strconv.ParseUint(m[2], 16, 8)
	if err != nil {
		return 0, 0, err
	}
	return uint16(i), uint8(s), nil
}

// placer moves the entries of the EtherCAT task configs.
type placer struct{ svc *Service }

func (p placer) slave(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (slave.Slave, error) {
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return slave.Slave{}, err
	}
	var s slave.Slave
	if err = p.svc.Slaves.NewRetrieve().
		Where(slave.MatchKeys(key)).
		Entry(&s).
		Exec(ctx, snap); err != nil {
		return slave.Slave{}, err
	}
	return s, nil
}

// beside implements config.Placement. One task uses the slaves of one bus.
func (p placer) beside(
	ctx context.Context,
	snap gorp.Snapshot,
	a, b resource.ID,
) (bool, error) {
	from, err := p.slave(ctx, snap, a)
	if err != nil {
		return false, err
	}
	to, err := p.slave(ctx, snap, b)
	if err != nil {
		return false, err
	}
	return from.Master == to.Master, nil
}

// heldEntry is where a channel is before it moves.
type heldEntry struct {
	slave    *slave.Key
	index    uint16
	subIndex uint8
	dataType *telem.DataType
}

// entry moves a channel to another process data entry. The channel takes the data type
// of the entry. The function entries returns the ones in the direction of the channel.
func (p placer) entry(
	ctx context.Context,
	snap gorp.Snapshot,
	held heldEntry,
	entries func(slave.PDOs) []slave.PDOEntry,
	at config.Point,
) ([]patch.Set, error) {
	index, subIndex, err := parseEntryAddress(at.Address)
	if err != nil {
		return nil, err
	}
	var sets []patch.Set
	if config.DeviceID(held.slave, slave.ResourceID) != at.Device {
		sets = append(sets, patch.Set{Path: []string{"device"}, Value: at.Device.Key})
	}
	if held.index != index {
		sets = append(sets, patch.Set{Path: []string{"index"}, Value: index})
	}
	if held.subIndex != subIndex {
		sets = append(sets, patch.Set{Path: []string{"sub_index"}, Value: subIndex})
	}
	if len(sets) == 0 {
		return nil, nil
	}
	s, err := p.slave(ctx, snap, at.Device)
	if err != nil {
		return nil, err
	}
	to, ok := lo.Find(entries(s.PDOs), func(e slave.PDOEntry) bool {
		return e.Index == index && e.SubIndex == subIndex
	})
	if !ok {
		return nil, validate.Errorf(
			"%s has no entry %s for the channel",
			s.Name,
			at.Address,
		)
	}
	if held.dataType == nil || *held.dataType != to.DataType {
		sets = append(sets, patch.Set{Path: []string{"data_type"}, Value: to.DataType})
	}
	return sets, nil
}

func entryNotFound(key string) error {
	return errors.Wrapf(query.ErrNotFound, "no entry with key %q", key)
}

// errUnresolved is returned for a channel that has no address to move from.
var errUnresolved = errors.Wrap(
	validate.ErrValidation, "the channel has no entry yet: pick one in the task first",
)

func (p placer) read(
	ctx context.Context,
	snap gorp.Snapshot,
	c *ReadConfig,
	at config.Point,
) ([]patch.Set, error) {
	ch, ok := lo.Find(c.Channels, func(ch ReadChannel) bool {
		return ch.Variant != nil && ch.Base().Key == at.Entry
	})
	if !ok {
		return nil, entryNotFound(at.Entry)
	}
	v, ok := ch.Variant.(EntryReadChannel)
	if !ok {
		return nil, errUnresolved
	}
	return p.entry(ctx, snap, heldEntry{
		slave: v.Device, index: v.Index, subIndex: v.SubIndex, dataType: v.DataType,
	}, func(p slave.PDOs) []slave.PDOEntry {
		return lo.Map(p.Inputs, func(e slave.InputEntry, _ int) slave.PDOEntry {
			return e.PDOEntry
		})
	}, at)
}

func (p placer) write(
	ctx context.Context,
	snap gorp.Snapshot,
	c *WriteConfig,
	at config.Point,
) ([]patch.Set, error) {
	ch, ok := lo.Find(c.Channels, func(ch WriteChannel) bool {
		return ch.Variant != nil && ch.Base().Key == at.Entry
	})
	if !ok {
		return nil, entryNotFound(at.Entry)
	}
	v, ok := ch.Variant.(EntryWriteChannel)
	if !ok {
		return nil, errUnresolved
	}
	return p.entry(ctx, snap, heldEntry{
		slave: v.Device, index: v.Index, subIndex: v.SubIndex, dataType: v.DataType,
	}, func(p slave.PDOs) []slave.PDOEntry {
		return lo.Map(p.Outputs, func(e slave.OutputEntry, _ int) slave.PDOEntry {
			return e.PDOEntry
		})
	}, at)
}
