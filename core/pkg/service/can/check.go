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
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/gorp"
	canbus "github.com/synnaxlabs/synnax/pkg/service/can/bus"
	"github.com/synnaxlabs/synnax/pkg/service/icd"
	"github.com/synnaxlabs/synnax/pkg/service/task/config"
	"github.com/synnaxlabs/x/validate"
)

// checker checks CAN task configs against their bus and the ICD messages that they
// bind. It skips a bus, an ICD, or a message that does not exist, which the reference
// and ICD checks of the bus service report.
type checker struct {
	icds  *icd.Service
	buses *canbus.Service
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

// read checks cfg. A CAN FD message needs a bus with CAN FD, no two messages can match
// the same frame, and the bus must be able to send each request. A message with no CAN
// identifier passes, and readStart refuses it. read goes on past each error that keep,
// when not nil, keeps.
func (c checker) read(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *ReadConfig,
	keep config.Keep,
) error {
	b, err := c.bus(ctx, snap, cfg.Device)
	if err != nil {
		return err
	}
	if err = checkRequests(cfg, b, keep); err != nil {
		return err
	}
	msgs, err := c.messages(ctx, snap, readRefs(cfg))
	if err != nil {
		return err
	}
	var claims icd.CANClaims
	for i, m := range msgs {
		id, ok := identifier(m)
		if !ok {
			continue
		}
		if err = pass(keep, checkFD(id, m, b)); err != nil {
			return err
		}
		taken, shared, ok := claims.Claim(id, i)
		if !ok {
			continue
		}
		if err = pass(keep, validate.PathedError(validate.Errorf(
			"message %s of ICD %s matches the same CAN ID 0x%X as message %s of "+
				"ICD %s, so the task cannot tell their frames apart",
			m.message.Name, m.icd.Name, shared,
			msgs[taken].message.Name, msgs[taken].icd.Name,
		), m.path...)); err != nil {
			return err
		}
	}
	return nil
}

// write checks cfg. A listen-only bus sends no frames, a CAN FD message needs a bus
// with CAN FD, and a write task sends only messages of one frame. A message with no
// CAN identifier passes, and writeStart refuses it. write goes on past each error that
// keep, when not nil, keeps.
func (c checker) write(
	ctx context.Context,
	snap gorp.Snapshot,
	cfg *WriteConfig,
	keep config.Keep,
) error {
	b, err := c.bus(ctx, snap, cfg.Device)
	if err != nil {
		return err
	}
	if b != nil && b.ListenOnly {
		if err = pass(keep, validate.PathedError(validate.Errorf(
			"CAN bus %s is listen-only, so a write task cannot send on it", b.Name,
		), "device")); err != nil {
			return err
		}
	}
	msgs, err := c.messages(ctx, snap, writeRefs(cfg))
	if err != nil {
		return err
	}
	for _, m := range msgs {
		id, ok := identifier(m)
		if !ok {
			continue
		}
		if err = pass(keep, checkFD(id, m, b)); err != nil {
			return err
		}
		if err = pass(keep, checkSingleFrame(id, m)); err != nil {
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

// bus returns the bus of key, read through snap. It returns nil when key is nil or no
// bus has it.
func (c checker) bus(
	ctx context.Context,
	snap gorp.Snapshot,
	key *canbus.Key,
) (*canbus.Bus, error) {
	if key == nil {
		return nil, nil
	}
	var buses []canbus.Bus
	if err := c.buses.NewRetrieve().
		Where(canbus.MatchKeys(*key)).
		SkipMissingKeys().
		Entries(&buses).
		Exec(ctx, snap); err != nil || len(buses) == 0 {
		return nil, err
	}
	return &buses[0], nil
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

// checkRequests returns a validation error when a listen-only b must send the requests
// of cfg, or when a request is not a frame that b can send. It skips the disabled
// entries, and the checks against b when b is nil. It goes on past each error that
// keep, when not nil, keeps.
func checkRequests(cfg *ReadConfig, b *canbus.Bus, keep config.Keep) error {
	sends := lo.SomeBy(cfg.Entries, func(e ReadEntry) bool {
		return !e.Disabled && len(e.Requests) > 0
	})
	if sends && b != nil && b.ListenOnly {
		if err := pass(keep, validate.PathedError(validate.Errorf(
			"CAN bus %s is listen-only, so a read task cannot send requests on it",
			b.Name,
		), "device")); err != nil {
			return err
		}
	}
	for i, e := range cfg.Entries {
		if e.Disabled {
			continue
		}
		for j, r := range e.Requests {
			f, ok := r.Variant.(FrameRequest)
			if !ok {
				continue
			}
			for _, problem := range frameProblems(f, b) {
				if err := pass(keep, validate.PathedError(
					problem, "entries", strconv.Itoa(i), "requests", strconv.Itoa(j),
				)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// fdLengths are the lengths of a CAN FD frame with more data than a classic one.
var fdLengths = [...]int{12, 16, 20, 24, 32, 48, 64}

// frameProblems returns a validation error at the path of each value of f that keeps a
// bus from sending it. It skips the check against b when b is nil.
func frameProblems(f FrameRequest, b *canbus.Bus) []error {
	var problems []error
	addf := func(field, format string, args ...any) {
		problems = append(
			problems,
			validate.PathedError(validate.Errorf(format, args...), field),
		)
	}
	limit, kind := uint32(icd.MaxStandardCANID), "standard"
	if f.Extended {
		limit, kind = icd.MaxExtendedCANID, "extended"
	}
	if f.ID > limit {
		addf("id", "CAN ID 0x%X exceeds 0x%X, the maximum %s ID", f.ID, limit, kind)
	}
	if f.BitrateSwitched && !f.Fd {
		addf("bitrate_switched", "only a CAN FD frame can switch bitrates")
	}
	if f.Fd && b != nil && b.Fd == nil {
		addf(
			"fd",
			"the request is a CAN FD frame, but CAN bus %s has no CAN FD",
			b.Name,
		)
	}
	if n := len(f.Data); n > icd.MaxCANLength {
		i, ok := slices.BinarySearch(fdLengths[:], n)
		switch {
		case !f.Fd:
			addf("data", "a classic CAN frame holds at most %d bytes, not %d",
				icd.MaxCANLength, n)
		case i == len(fdLengths):
			addf("data", "a CAN FD frame holds at most %d bytes, not %d",
				fdLengths[i-1], n)
		case !ok:
			addf("data", "no CAN FD frame holds exactly %d bytes, so send %d",
				n, fdLengths[i])
		}
	}
	return problems
}

// checkSingleFrame returns a validation error when a message with id can cross the bus
// in more than one frame.
func checkSingleFrame(id icd.CANIdentifier, m bound) error {
	var kind string
	switch id.Transport.Variant.(type) {
	case icd.J1939Transport:
		kind = "a J1939 message"
	case icd.FastPacketTransport:
		kind = "an NMEA 2000 fast packet"
	default:
		return nil
	}
	return validate.PathedError(validate.Errorf(
		"message %s of ICD %s is %s, but a CAN write task sends only messages of one "+
			"frame",
		m.message.Name, m.icd.Name, kind,
	), m.path...)
}

// checkFD returns a validation error when id is a CAN FD frame and b has no CAN FD.
func checkFD(id icd.CANIdentifier, m bound, b *canbus.Bus) error {
	if b == nil || !id.Fd || b.Fd != nil {
		return nil
	}
	return validate.PathedError(validate.Errorf(
		"message %s of ICD %s is a CAN FD frame, but CAN bus %s has no CAN FD",
		m.message.Name, m.icd.Name, b.Name,
	), m.path...)
}
