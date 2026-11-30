// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package slave

import (
	"context"

	xmsgpack "github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"github.com/vmihailenco/msgpack/v5"
)

var (
	_ msgpack.CustomEncoder = Update{}
	_ msgpack.CustomDecoder = (*Update)(nil)
)

// EncodeMsgpack implements msgpack.CustomEncoder. It writes the active variant's fields
// with its group under "group", the same shape as the JSON encoding.
func (u Update) EncodeMsgpack(enc *msgpack.Encoder) error {
	switch v := u.Variant.(type) {
	case nil:
		return enc.EncodeNil()
	case IdentityUpdate:
		return enc.Encode(struct {
			Group UpdateType `msgpack:"group"`
			Identity
		}{Group: IdentityUpdateType, Identity: v.Identity})
	case ConfigurationUpdate:
		return enc.Encode(struct {
			Group UpdateType `msgpack:"group"`
			Configuration
		}{Group: ConfigurationUpdateType, Configuration: v.Configuration})
	default:
		return errors.Newf("Update: unknown variant %T", v)
	}
}

// DecodeMsgpack implements msgpack.CustomDecoder. It returns a validation error for a
// group no variant has.
func (u *Update) DecodeMsgpack(dec *msgpack.Decoder) error {
	raw, err := dec.DecodeRaw()
	if err != nil {
		return err
	}
	var disc struct {
		Group UpdateType `msgpack:"group"`
	}
	if err = xmsgpack.Unmarshal(raw, &disc); err != nil {
		return err
	}
	switch disc.Group {
	case IdentityUpdateType:
		var identity Identity
		if err = xmsgpack.Unmarshal(raw, &identity); err != nil {
			return err
		}
		u.Variant = IdentityUpdate{Identity: identity}
	case ConfigurationUpdateType:
		var configuration Configuration
		if err = xmsgpack.Unmarshal(raw, &configuration); err != nil {
			return err
		}
		u.Variant = ConfigurationUpdate{Configuration: configuration}
	default:
		return errors.Wrapf(
			validate.ErrValidation,
			"unknown update group %q",
			disc.Group,
		)
	}
	return nil
}

// ApplyUpdate replaces the field group that update carries on the slave stored under
// key and keeps the other group as stored. It applies the group as one set action per
// field, so subscribers to the action channel see the write. It returns an error
// wrapping query.ErrNotFound when no slave is stored under key, and a validation error
// when update is invalid.
func (w Writer) ApplyUpdate(ctx context.Context, key Key, update Update) error {
	acts, err := update.actions()
	if err != nil {
		return err
	}
	return w.Apply(ctx, key, acts...)
}

// optional returns the value p points to, or nil when p is nil, so a set action clears
// an absent field.
func optional[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// list returns s, or an empty slice when s is nil, so a set action never carries a null
// list.
func list[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// actions returns one set action for each field of the group that u replaces.
func (u Update) actions() ([]Action, error) {
	set := func(path string, value any) Action {
		return NewSetAction(SetPayload{Path: []string{path}, Value: value})
	}
	switch v := u.Variant.(type) {
	case IdentityUpdate:
		if err := v.Validate(); err != nil {
			return nil, err
		}
		return []Action{
			set("rack", v.Rack),
			set("serial", v.Serial),
			set("vendor_id", v.VendorID),
			set("product_code", v.ProductCode),
			set("revision", v.Revision),
			set("master", v.Master),
			set("pdos", v.PDOs),
			set("op_modes", list(v.OpModes)),
			set("switched_at", optional(v.SwitchedAt)),
		}, nil
	case ConfigurationUpdate:
		if err := v.Validate(); err != nil {
			return nil, err
		}
		return []Action{
			set("name", v.Name),
			set("identifier", v.Identifier),
			set("disabled", v.Disabled),
			set("op_mode", optional(v.OpMode)),
			set("startup_parameters", list(v.StartupParameters)),
			set("read_index", optional(v.ReadIndex)),
			set("write_state_index", optional(v.WriteStateIndex)),
			set("read_bindings", list(v.ReadBindings)),
			set("write_bindings", list(v.WriteBindings)),
		}, nil
	default:
		return nil, errors.Wrapf(
			validate.ErrValidation,
			"slave update has no field group",
		)
	}
}
