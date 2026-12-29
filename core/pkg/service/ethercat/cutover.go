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
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"uuid"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/master"
	"github.com/synnaxlabs/synnax/pkg/service/ethercat/slave"
	"github.com/synnaxlabs/synnax/pkg/service/group"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/rack"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/patch"
	"github.com/synnaxlabs/x/telem"
	xuuid "github.com/synnaxlabs/x/uuid"
	"github.com/synnaxlabs/x/validate"
	"go.uber.org/zap"
)

// masterKeyNamespace is the UUIDv5 namespace of the key of each master that the move
// creates. It must never change.
var masterKeyNamespace = uuid.MustParse("908ac3f5-e55f-4871-b98a-f95ae5783451")

// slaveIdentifier is a frozen copy of the pattern that the slave table accepts for an
// identifier.
var slaveIdentifier = regexp.MustCompile(`^$|^[A-Za-z][A-Za-z0-9_]{1,11}$`)

// The PDO index ranges of input and output entries.
const (
	minInputPDO  = 0x1A00
	maxInputPDO  = 0x1BFF
	minOutputPDO = 0x1600
	maxOutputPDO = 0x17FF
)

// legacyEntry is a frozen copy of a PDO entry that a 0.62 Core stores on a slave.
type legacyEntry struct {
	Name      string `json:"name"`
	PDOName   string `json:"pdo_name"`
	PDOIndex  uint16 `json:"pdo_index"`
	Index     uint16 `json:"index"`
	SubIndex  uint8  `json:"sub_index"`
	BitLength uint8  `json:"bit_length"`
	DataType  string `json:"data_type"`
}

// maxSerial is the largest serial number that the slave table holds.
const maxSerial = 1<<53 - 1

// legacySlave is a frozen copy of the properties of an EtherCAT slave in the legacy
// device table, as a 0.59 to 0.62 Core stores it.
type legacySlave struct {
	Identifier  string  `json:"identifier"`
	Serial      int64   `json:"serial"`
	VendorID    uint32  `json:"vendor_id"`
	ProductCode uint32  `json:"product_code"`
	Revision    uint32  `json:"revision"`
	Network     string  `json:"network"`
	Position    float64 `json:"position"`
	PDOs        struct {
		Inputs  []legacyEntry `json:"inputs"`
		Outputs []legacyEntry `json:"outputs"`
	} `json:"pdos"`
	Enabled           *bool               `json:"enabled"`
	SwitchedAt        int64               `json:"switched_at"`
	NetworkName       string              `json:"network_name"`
	OpModes           []legacyOpMode      `json:"op_modes"`
	OpMode            *legacyOpModeChoice `json:"op_mode"`
	StartupParameters []jsontext.Value    `json:"startup_parameters"`
	Settings          jsontext.Value      `json:"settings"`
	Read              legacyChannels      `json:"read"`
	Write             legacyChannels      `json:"write"`
}

// legacyRow is a legacy slave device with its decoded properties.
type legacyRow struct {
	device.Device
	props legacySlave
}

type network struct {
	rack rack.Key
	name string
}

func (n network) compare(other network) int {
	return cmp.Or(cmp.Compare(n.rack, other.rack), cmp.Compare(n.name, other.name))
}

// noNetwork is the interface of the master that holds the slaves of a rack with no
// usable network name. No adapter has this name, so no scan finds the master, and a
// task on it fails to start.
const noNetwork = "none"

// legacyMigration moves each EtherCAT slave of the legacy device table into the slave
// table, under device.TypedKey of its key. The slaves of each rack and network go under
// one new master, in bus order. The slaves of a rack whose network is not the name of
// an interface go under one master on noNetwork, with a report. Each moved slave keeps
// its status. A slave whose properties do not decode or that is invalid is dropped, and
// so is each slave of an invalid master. Every EtherCAT slave leaves the legacy table.
func (s *Service) legacyMigration(cfg ServiceConfig) gorp.Migration {
	return migrate.New(
		"v63_ethercat_typed_slaves",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var devices []device.Device
			if err := gorp.BindValues(
				cfg.Legacy.NewRetrieve().
					Where(gorp.Match[device.Key, *device.Device](func(
						_ gorp.Context,
						d *device.Device,
					) (bool, error) {
						return strings.EqualFold(d.Make, "ethercat"), nil
					})),
				&devices,
			).Exec(ctx, tx); err != nil {
				return err
			}
			var renames device.Renames
			m := move{cfg: cfg, svc: s, tx: tx, ins: ins, renames: &renames}
			networks := make(map[network][]legacyRow)
			rows := make([]legacyRow, 0, len(devices))
			for _, d := range devices {
				var r legacyRow
				if err := device.Decode(d, &r.props); err != nil {
					if err = m.drop(ctx, d, err.Error()); err != nil {
						return err
					}
					continue
				}
				r.Device = d
				rows = append(rows, r)
				n := network{rack: d.Rack, name: r.props.Network}
				if (master.Master{
					Rack: n.rack, Name: n.name, Interface: n.name,
				}).Validate() != nil {
					n.name = noNetwork
				}
				networks[n] = append(networks[n], r)
			}
			if err := fillFromEntries(ctx, tx, cfg.Channel, rows); err != nil {
				return err
			}
			// The first network keeps a name that two of them have, so their order is
			// fixed.
			for _, n := range slices.SortedFunc(maps.Keys(networks), network.compare) {
				if err := m.network(ctx, n, networks[n]); err != nil {
					return err
				}
			}
			return renames.Report(ctx, tx, ins, cfg.Status)
		},
	)
}

type move struct {
	cfg     ServiceConfig
	svc     *Service
	tx      gorp.Tx
	ins     alamos.Instrumentation
	renames *device.Renames
}

// drop drops d and deletes it from the legacy table.
func (m move) drop(ctx context.Context, d device.Device, reason string) error {
	if err := device.Drop(ctx, m.tx, m.ins, m.cfg.Status, d, reason); err != nil {
		return err
	}
	return m.cfg.Legacy.Delete(ctx, m.tx, d.Key)
}

// network moves the slaves of the rack and network n under one master.
func (m move) network(ctx context.Context, n network, rows []legacyRow) error {
	slices.SortFunc(rows, func(a, b legacyRow) int {
		return cmp.Or(
			cmp.Compare(a.props.Position, b.props.Position),
			cmp.Compare(a.Key, b.Key),
		)
	})
	mst := newMaster(n, rows)
	g, err := m.group(ctx, rows)
	if err != nil {
		return err
	}
	mst.Group = g
	name := mst.Name
	if err = m.svc.Masters.NewWriter(m.tx).
		WithRenameIfTaken(true).
		Create(ctx, &mst); err != nil {
		if !errors.Is(err, validate.ErrValidation) {
			return err
		}
		for _, r := range rows {
			if err := m.drop(ctx, r.Device, err.Error()); err != nil {
				return err
			}
		}
		return nil
	}
	m.renames.Add(mst.ResourceID(), name, mst.Name)
	keys := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		moved, err := m.slave(ctx, n, mst.Key, r)
		if err != nil {
			return err
		}
		if !moved {
			continue
		}
		keys = append(keys, device.TypedKey(r.Key))
	}
	return m.svc.Masters.NewWriter(m.tx).Apply(
		ctx,
		mst.Key,
		master.NewSetAction(master.SetPayload(patch.Set{
			Path:  []string{"slaves"},
			Value: keys,
		})),
	)
}

// newMaster returns the master of n, whose slaves are rows, with no group. It takes the
// first network name that rows hold.
func newMaster(n network, rows []legacyRow) master.Master {
	mst := master.Master{
		Key: xuuid.NewV5(
			masterKeyNamespace,
			strconv.FormatUint(uint64(n.rack), 10)+"/"+n.name,
		),
		Rack:      n.rack,
		Name:      n.name,
		Interface: n.name,
	}
	if n.name == noNetwork {
		mst.Name = "No network"
	}
	for _, r := range rows {
		if n.name != noNetwork && r.props.NetworkName != "" {
			mst.Name, mst.NetworkName = r.props.NetworkName, r.props.NetworkName
			break
		}
	}
	return mst
}

// reportNoNetwork reports that r has no network interface, and how its tasks get one.
// It does nothing when n has one.
func (m move) reportNoNetwork(ctx context.Context, n network, r legacyRow) error {
	if n.name != noNetwork {
		return nil
	}
	next := "Then select the found device in each task, because this one has no " +
		"serial number to match."
	if r.props.Serial > 0 && r.props.VendorID != 0 && r.props.ProductCode != 0 {
		next = "The device then moves to its network by itself."
	}
	return device.Report(
		ctx, m.tx, m.cfg.Status, r.Device, "No network interface",
		"A task cannot use this EtherCAT device until it is on a network. Connect it, "+
			"and let the Driver scan. "+next,
	)
}

// group returns the group of the master of rows: the group that every slave of rows
// sits in, or nil when they sit in no group or in different ones. A slave sits on its
// master, so it cannot keep a group of its own.
func (m move) group(ctx context.Context, rows []legacyRow) (*group.Key, error) {
	first := rows[0]
	for _, r := range rows {
		if lo.FromPtr(r.Group) != lo.FromPtr(first.Group) {
			for _, r := range rows {
				if r.Group != nil {
					m.warn(r.Device, "an EtherCAT slave left its group because the "+
						"slaves of its network sit in different groups")
				}
			}
			return nil, nil
		}
	}
	return device.KeepGroup(
		ctx,
		m.tx,
		m.ins,
		first.Device,
		resource.TypeEtherCATMaster,
		first.Rack.ResourceID(),
	)
}

// slave moves r of the network n into the slave table under the master with key mst. It
// returns false when it drops r.
func (m move) slave(
	ctx context.Context,
	n network,
	mst master.Key,
	r legacyRow,
) (bool, error) {
	p := r.props
	next := slave.Slave{
		Key:         device.TypedKey(r.Key),
		Rack:        r.Rack,
		Name:        r.Name,
		VendorID:    p.VendorID,
		ProductCode: p.ProductCode,
		Revision:    p.Revision,
		Master:      mst,
		Identifier:  p.Identifier,
		Disabled:    p.Enabled != nil && !*p.Enabled,
	}
	if p.Serial >= 0 && p.Serial <= maxSerial {
		next.Serial = uint64(p.Serial)
	} else {
		m.warn(r.Device, "cleared a serial number that the slave table cannot hold")
	}
	if p.SwitchedAt != 0 {
		next.SwitchedAt = new(telem.TimeStamp(p.SwitchedAt))
	}
	if !slaveIdentifier.MatchString(next.Identifier) {
		next.Identifier = ""
		m.warn(r.Device, "cleared the identifier of an EtherCAT slave")
	}
	left := m.entries(r, &next)
	m.settings(r, &next)
	m.configure(r, &next)
	if err := m.svc.Slaves.NewWriter(m.tx).
		WithRenameIfTaken(true).
		Create(ctx, &next); err != nil {
		if !errors.Is(err, validate.ErrValidation) {
			return false, err
		}
		return false, m.drop(ctx, r.Device, err.Error())
	}
	m.renames.Add(next.ResourceID(), r.Name, next.Name)
	r.Name = next.Name
	if err := m.reportNoNetwork(ctx, n, r); err != nil {
		return false, err
	}
	if err := m.reportEntries(ctx, r, left); err != nil {
		return false, err
	}
	if err := device.CarryStatus[slave.StatusDetails](
		ctx, m.tx, m.cfg.Status, r.Key, slave.ResourceID(next.Key),
	); err != nil {
		return false, err
	}
	if err := m.bind(ctx, r, next.Key); err != nil {
		return false, err
	}
	return true, m.cfg.Legacy.Delete(ctx, m.tx, r.Key)
}

// entries sets the PDO entries of next from r. It returns the entries that it leaves
// out: those with no bits, and those whose PDO index is not in the range of their
// direction. A 0.62 Driver stored the length of an entry of 256 bits as 0.
func (m move) entries(r legacyRow, next *slave.Slave) []string {
	var left []string
	for _, e := range r.props.PDOs.Inputs {
		if e.BitLength == 0 || e.PDOIndex < minInputPDO || e.PDOIndex > maxInputPDO {
			left = append(left, e.String())
			continue
		}
		next.PDOs.Inputs = append(next.PDOs.Inputs, slave.InputEntry{
			PDOEntry: e.entry(),
			PDOIndex: e.PDOIndex,
		})
	}
	for _, e := range r.props.PDOs.Outputs {
		if e.BitLength == 0 || e.PDOIndex < minOutputPDO || e.PDOIndex > maxOutputPDO {
			left = append(left, e.String())
			continue
		}
		next.PDOs.Outputs = append(next.PDOs.Outputs, slave.OutputEntry{
			PDOEntry: e.entry(),
			PDOIndex: e.PDOIndex,
		})
	}
	return left
}

// reportEntries reports the PDO entries that the move of r left out. It does nothing
// with none.
func (m move) reportEntries(ctx context.Context, r legacyRow, left []string) error {
	if len(left) == 0 {
		return nil
	}
	return device.Report(
		ctx, m.tx, m.cfg.Status, r.Device, "Removed PDO entries in the update",
		fmt.Sprintf(
			"These entries have no bits or a PDO index out of range, so the update "+
				"left them out: `%s`.",
			strings.Join(left, "`, `"),
		),
	)
}

// settings sets the catalog settings of next from r. It drops, with a warning, settings
// that do not decode or are invalid, as the next scan reads them again.
func (m move) settings(r legacyRow, next *slave.Slave) {
	raw := r.props.Settings
	if len(raw) == 0 || raw.Kind() == 'n' {
		return
	}
	var s slave.Settings
	if err := json.Unmarshal(raw, &s); err != nil {
		m.warn(r.Device, "dropped catalog settings that do not decode")
		return
	}
	// The legacy scan wrote a zero cycle for a mode that sets none.
	if s.Mode != nil && s.Mode.OpMode != nil {
		op := s.Mode.OpMode
		if op.Sync0Cycle != nil && *op.Sync0Cycle == 0 {
			op.Sync0Cycle = nil
		}
		if op.Sync1Cycle != nil && *op.Sync1Cycle == 0 {
			op.Sync1Cycle = nil
		}
	}
	if err := s.Validate(); err != nil {
		m.warn(r.Device, "dropped invalid catalog settings")
		return
	}
	next.Settings = &s
}

// String returns the name of e and its address in the object dictionary.
func (e legacyEntry) String() string {
	return fmt.Sprintf("%s 0x%04X:%02X", e.Name, e.Index, e.SubIndex)
}

func (e legacyEntry) entry() slave.PDOEntry {
	out := slave.PDOEntry{
		Name:      e.Name,
		Index:     e.Index,
		SubIndex:  e.SubIndex,
		BitLength: e.BitLength,
		DataType:  telem.DataType(e.DataType),
	}
	if e.PDOName != "" {
		out.PDOName = new(e.PDOName)
	}
	return out
}

func (m move) warn(d device.Device, msg string) {
	m.ins.L.Warn(msg, zap.String("key", d.Key), zap.String("name", d.Name))
}
