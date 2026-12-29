// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package modbus

import (
	"context"
	"fmt"
	"strings"

	"github.com/samber/lo"
	"github.com/synnaxlabs/alamos"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/gorp/migrate"
	"github.com/synnaxlabs/synnax/pkg/service/channel"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/modbus/server"
	"github.com/synnaxlabs/synnax/pkg/service/resource"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/net"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/validate"
)

const (
	legacyMake  = "modbus"
	defaultPort = 502
)

// legacyConnection is a frozen copy of the connection properties of a Modbus device in
// the legacy device table, as the Console of a 0.59 to 0.62 Core writes them. The
// fields hold the defaults of that Console before they decode.
type legacyConnection struct {
	Transport  string `json:"transport"`
	Host       string `json:"host"`
	Port       uint16 `json:"port"`
	SerialPort string `json:"serial_port"`
	BaudRate   uint32 `json:"baud_rate"`
	Parity     string `json:"parity"`
	StopBits   uint8  `json:"stop_bits"`
	UnitID     *uint8 `json:"unit_id"`
	SwapBytes  bool   `json:"swap_bytes"`
	SwapWords  bool   `json:"swap_words"`
	TimeoutMs  int64  `json:"timeout_ms"`
	Retries    int64  `json:"retries"`
}

type legacyRequests struct {
	MaxRegisters       int64  `json:"max_registers"`
	MaxGap             int64  `json:"max_gap"`
	WriteCodes         string `json:"write_codes"`
	MaskWriteSupported bool   `json:"mask_write_supported"`
	DelayMs            int64  `json:"delay_ms"`
}

type legacyChannels struct {
	Channels map[string]channel.Key `json:"channels"`
}

type legacyProperties struct {
	Connection legacyConnection `json:"connection"`
	Requests   legacyRequests   `json:"requests"`
	Read       legacyChannels   `json:"read"`
	Write      legacyChannels   `json:"write"`
}

func newLegacyProperties() legacyProperties {
	return legacyProperties{
		Connection: legacyConnection{
			BaudRate:  19200,
			Parity:    "even",
			StopBits:  1,
			TimeoutMs: 1000,
			Retries:   1,
		},
		Requests: legacyRequests{
			MaxRegisters: 125,
			MaxGap:       125,
			WriteCodes:   "multiple",
		},
	}
}

// legacyMigration moves each Modbus device of the legacy device table into the server
// table, under device.TypedKey of its key, and its channels into bindings. Each moved
// device keeps its status. A limit that is out of its range takes the nearest value,
// with a report. A device whose properties do not decode or whose server is invalid is
// dropped. Every Modbus device leaves the legacy table.
func (s *Service) legacyMigration(cfg ServiceConfig) gorp.Migration {
	return migrate.New(
		"v63_modbus_typed_servers",
		func(ctx context.Context, tx gorp.Tx, ins alamos.Instrumentation) error {
			var rows []device.Device
			if err := gorp.BindValues(
				cfg.Legacy.NewRetrieve().
					Where(gorp.Match[device.Key, *device.Device](func(
						_ gorp.Context,
						d *device.Device,
					) (bool, error) {
						return strings.EqualFold(d.Make, legacyMake), nil
					})),
				&rows,
			).Exec(ctx, tx); err != nil {
				return err
			}
			if err := fillFromLocations(ctx, tx, cfg.Channel, rows); err != nil {
				return err
			}
			overrides, err := taskOverrides(ctx, tx)
			if err != nil {
				return err
			}
			var renames device.Renames
			m := move{
				cfg:       cfg,
				svc:       s,
				tx:        tx,
				ins:       ins,
				overrides: overrides,
				renames:   &renames,
			}
			for _, d := range rows {
				if err := m.run(ctx, d); err != nil {
					return err
				}
				if err := cfg.Legacy.Delete(ctx, tx, d.Key); err != nil {
					return err
				}
			}
			return renames.Report(ctx, tx, ins, cfg.Status)
		},
	)
}

type move struct {
	cfg       ServiceConfig
	svc       *Service
	tx        gorp.Tx
	ins       alamos.Instrumentation
	overrides map[server.Key]map[location]overrideSet
	renames   *device.Renames
}

func (m move) run(ctx context.Context, d device.Device) error {
	p := newLegacyProperties()
	err := device.Decode(d, &p)
	if err != nil {
		return device.Drop(ctx, m.tx, m.ins, m.cfg.Status, d, err.Error())
	}
	changes := clampLimits(&p)
	next, reason := newServer(d, p)
	if reason == "" {
		if next.Group, err = device.KeepGroup(
			ctx, m.tx, m.ins, d, resource.TypeModbusServer, next.Rack.ResourceID(),
		); err != nil {
			return err
		}
		err = m.svc.Servers.NewWriter(m.tx).
			WithRenameIfTaken(true).
			Create(ctx, &next)
		if err != nil && !errors.Is(err, validate.ErrValidation) {
			return err
		}
		if err != nil {
			reason = err.Error()
		}
	}
	if reason != "" {
		return device.Drop(ctx, m.tx, m.ins, m.cfg.Status, d, reason)
	}
	m.renames.Add(next.ResourceID(), d.Name, next.Name)
	d.Name = next.Name
	if len(changes) > 0 {
		if err := device.Report(
			ctx, m.tx, m.cfg.Status, d, "Changed limits in the update", fmt.Sprintf(
				"These values were out of range, so each took the nearest one: %s.",
				strings.Join(changes, ", "),
			),
		); err != nil {
			return err
		}
	}
	if err := device.CarryStatus[server.StatusDetails](
		ctx, m.tx, m.cfg.Status, d.Key, server.ResourceID(next.Key),
	); err != nil {
		return err
	}
	return m.bind(ctx, d, p, next.Key)
}

// clampLimits sets each timeout, retry, and request limit of p that is out of its range
// to the nearest value, and returns a text for each change.
func clampLimits(p *legacyProperties) []string {
	var changes []string
	clamp := func(name string, v *int64, low, high int64) {
		if next := min(max(*v, low), high); next != *v {
			changes = append(changes, fmt.Sprintf("`%s` %d is now %d", name, *v, next))
			*v = next
		}
	}
	clamp("timeout_ms", &p.Connection.TimeoutMs, 1, 60_000)
	clamp("retries", &p.Connection.Retries, 0, 10)
	clamp("max_registers", &p.Requests.MaxRegisters, 1, 125)
	clamp("max_gap", &p.Requests.MaxGap, 0, 125)
	clamp("delay_ms", &p.Requests.DelayMs, 0, 5_000)
	return changes
}

// newServer converts the legacy device d with properties p into a server with no
// bindings. It returns a reason when d has no address to connect to.
func newServer(d device.Device, p legacyProperties) (server.Server, string) {
	c, r := p.Connection, p.Requests
	next := server.Server{Key: device.TypedKey(d.Key), Rack: d.Rack, Name: d.Name}
	next.RequestPolicy.SetDefaults()
	next.RequestPolicy.MaxReadRegisters = uint16(r.MaxRegisters)
	next.RequestPolicy.MaxGap = uint16(r.MaxGap)
	next.RequestPolicy.WriteFunction = server.WriteFunction(r.WriteCodes)
	next.RequestPolicy.MaskWriteSupported = r.MaskWriteSupported
	next.RequestPolicy.Delay = telem.TimeSpan(r.DelayMs) * telem.Millisecond
	base := server.BaseConnection{
		BytesSwapped: c.SwapBytes,
		WordsSwapped: c.SwapWords,
		Timeout:      telem.TimeSpan(c.TimeoutMs) * telem.Millisecond,
		Retries:      uint8(c.Retries),
	}
	switch c.Transport {
	case "", "tcp":
		if c.Host == "" || c.Port == 0 {
			return next, "the device has no host or port"
		}
		host, err := device.NormalHost(c.Host)
		if err != nil {
			return next, err.Error()
		}
		tcp := server.TCPConnection{
			BaseConnection: base,
			Address:        net.Address{Host: host},
			UnitID:         lo.FromPtrOr(c.UnitID, 255),
		}
		if c.Port != defaultPort {
			tcp.Address.Port = new(c.Port)
		}
		next.Connection.Variant = tcp
	case "rtu":
		next.Connection.Variant = server.RtuConnection{
			BaseConnection: base,
			SerialPort:     c.SerialPort,
			BaudRate:       server.BaudRate(c.BaudRate),
			Parity:         server.Parity(c.Parity),
			StopBits:       server.StopBits(c.StopBits),
			UnitID:         lo.FromPtrOr(c.UnitID, 1),
		}
	default:
		return next, "the transport is unknown"
	}
	return next, ""
}
