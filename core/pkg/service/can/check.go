// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package can

import (
	"context"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/legacy/device"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/validate"
)

// checker checks CAN task configs against their device and the ICD messages that they
// bind. It skips a device, an ICD, or a message that does not exist, which the
// reference and ICD checks of the bus service report.
type checker struct {
	icds    *icd.Service
	devices *device.Service
}

// ref is a message of an ICD that a config binds, at a path of the config.
type ref struct {
	path    []string
	icd     icd.Key
	message icd.MessageKey
}

// bound is the message that a ref binds, with its ICD.
type bound struct {
	path    []string
	message icd.Message
	icd     icd.ICD
}

// read checks cfg. A CAN device sends frames on its own, so an entry cannot poll it. A
// CAN FD message needs a device with CAN FD, and no two messages can match the same
// frame. A message with no CAN identifier passes, and readStart refuses it. read goes
// on past each error that keep, when not nil, keeps.
func (c checker) read(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
	keep config.Keep,
) error {
	for i, e := range cfg.Entries {
		if e.Disabled || e.Poll == nil {
			continue
		}
		if err := pass(keep, validate.PathedError(
			validate.Errorf("a CAN device sends frames on its own, so remove the poll"),
			"entries",
			strconv.Itoa(i),
			"poll",
		)); err != nil {
			return err
		}
	}
	dev, props, err := c.device(ctx, snap, cfg.Device)
	if err = pass(keep, err); err != nil {
		return err
	}
	msgs, err := c.messages(ctx, snap, readRefs(cfg))
	if err != nil {
		return err
	}
	var claims icd.CANClaims
	for i, b := range msgs {
		id, ok := identifier(b)
		if !ok {
			continue
		}
		if err = pass(keep, checkFD(id, b, dev, props)); err != nil {
			return err
		}
		taken, shared, ok := claims.Claim(id, i)
		if !ok {
			continue
		}
		if err = pass(keep, validate.PathedError(validate.Errorf(
			"message %s of ICD %s matches the same CAN ID 0x%X as message %s of "+
				"ICD %s, so the task cannot tell their frames apart",
			b.message.Name, b.icd.Name, shared,
			msgs[taken].message.Name, msgs[taken].icd.Name,
		), b.path...)); err != nil {
			return err
		}
	}
	return nil
}

// write checks cfg. A listen-only device sends no frames, and a CAN FD message needs a
// device with CAN FD. A message with no CAN identifier passes, and writeStart refuses
// it. write goes on past each error that keep, when not nil, keeps.
func (c checker) write(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
	keep config.Keep,
) error {
	dev, props, err := c.device(ctx, snap, cfg.Device)
	if err = pass(keep, err); err != nil {
		return err
	}
	if dev != nil && props.ListenOnly {
		if err = pass(keep, validate.PathedError(validate.Errorf(
			"device %s is listen-only, so a write task cannot send on it", dev.Name,
		), "device")); err != nil {
			return err
		}
	}
	msgs, err := c.messages(ctx, snap, writeRefs(cfg))
	if err != nil {
		return err
	}
	for _, b := range msgs {
		id, ok := identifier(b)
		if !ok {
			continue
		}
		if err = pass(keep, checkFD(id, b, dev, props)); err != nil {
			return err
		}
	}
	return nil
}

// readStart refuses cfg when a message of an entry has no CAN identifier, since the
// task could not match its frames.
func (c checker) readStart(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
) error {
	msgs, err := c.messages(ctx, snap, readRefs(cfg))
	if err != nil {
		return err
	}
	return identified(msgs)
}

// writeStart refuses cfg when the message of a target has no CAN identifier, since the
// task could not send its frames.
func (c checker) writeStart(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
) error {
	msgs, err := c.messages(ctx, snap, writeRefs(cfg))
	if err != nil {
		return err
	}
	return identified(msgs)
}

// readRefs returns the messages that the enabled entries of cfg read.
func readRefs(cfg *ReadConfig) []ref {
	var refs []ref
	for i, e := range cfg.Entries {
		if e.Disabled {
			continue
		}
		for j, rm := range e.Messages {
			refs = append(refs, ref{
				path: []string{
					"entries", strconv.Itoa(i), "messages", strconv.Itoa(j), "message",
				},
				icd:     e.ICD,
				message: rm.Message,
			})
		}
	}
	return refs
}

// writeRefs returns the messages that the enabled targets of cfg send.
func writeRefs(cfg *WriteConfig) []ref {
	var refs []ref
	for i, t := range cfg.Targets {
		if !t.Disabled {
			refs = append(refs, ref{
				path:    []string{"targets", strconv.Itoa(i), "message", "message"},
				icd:     t.ICD,
				message: t.Message.Message,
			})
		}
	}
	return refs
}

// device returns the device of key, read through snap, and its properties. It returns a
// nil device when none exists, and a validation error when the device is not a CAN
// device.
func (c checker) device(
	ctx context.Context,
	snap gorp.Snapshot,
	key device.Key,
) (*device.Device, Properties, error) {
	var devs []device.Device
	if err := c.devices.NewRetrieve().
		Where(device.MatchKeys(key)).
		SkipMissingKeys().
		Entries(&devs).
		Exec(ctx, snap); err != nil || len(devs) == 0 {
		return nil, Properties{}, err
	}
	dev := devs[0]
	if dev.Make != Make {
		return nil, Properties{}, validate.PathedError(validate.Errorf(
			"device %s has the make %s, not %s", dev.Name, dev.Make, Make,
		), "device")
	}
	var props Properties
	if err := dev.Properties.Unmarshal(&props); err != nil {
		return nil, Properties{}, err
	}
	return &dev, props, nil
}

// messages returns the message that each of refs binds, with its ICD, read through
// snap. It skips an ICD or a message that does not exist.
func (c checker) messages(
	ctx context.Context,
	snap gorp.Snapshot,
	refs []ref,
) ([]bound, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	icds, err := c.icds.NewRetrieve().
		Where(icd.MatchKeys(lo.Uniq(lo.Map(refs, func(r ref, _ int) icd.Key {
			return r.icd
		}))...)).
		SkipMissingKeys().
		ByKey(ctx, snap)
	if err != nil {
		return nil, err
	}
	msgs := make([]bound, 0, len(refs))
	for _, r := range refs {
		ic, ok := icds[r.icd]
		if !ok {
			continue
		}
		if m, ok := ic.Message(r.message); ok {
			msgs = append(msgs, bound{path: r.path, message: m, icd: ic})
		}
	}
	return msgs, nil
}

// identifier returns the CAN identifier of the payload of b, and false when it has
// none.
func identifier(b bound) (icd.CANIdentifier, bool) {
	if p, ok := b.message.Payload.Variant.(icd.BinaryPayload); ok &&
		p.Identifier != nil {
		if id, ok := p.Identifier.Variant.(icd.CANIdentifier); ok {
			return id, true
		}
	}
	return icd.CANIdentifier{}, false
}

// identified returns a validation error at the path of the first of msgs with no CAN
// identifier.
func identified(msgs []bound) error {
	for _, b := range msgs {
		if _, ok := identifier(b); !ok {
			return validate.PathedError(validate.Errorf(
				"message %s of ICD %s has no CAN identifier",
				b.message.Name,
				b.icd.Name,
			), b.path...)
		}
	}
	return nil
}

// pass returns nil when keep, when not nil, goes on past err, and else err.
func pass(keep config.Keep, err error) error {
	if err == nil || (keep != nil && keep(err)) {
		return nil
	}
	return err
}

// checkFD returns a validation error when id is a CAN FD frame and dev, with props,
// has no CAN FD.
func checkFD(
	id icd.CANIdentifier,
	b bound,
	dev *device.Device,
	props Properties,
) error {
	if dev == nil || !id.Fd || props.Fd != nil {
		return nil
	}
	return validate.PathedError(validate.Errorf(
		"message %s of ICD %s is a CAN FD frame, but device %s has no CAN FD",
		b.message.Name, b.icd.Name, dev.Name,
	), b.path...)
}
