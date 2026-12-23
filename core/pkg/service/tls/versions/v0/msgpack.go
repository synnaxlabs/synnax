// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the version 0 format of the TLS settings, which is the current
// format. The stored formats of other services embed it.
package v0

import (
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/validate"
	"github.com/vmihailenco/msgpack/v5"
	"github.com/vmihailenco/msgpack/v5/msgpcode"
)

var (
	_ msgpack.CustomEncoder = ServerTrust{}
	_ msgpack.CustomDecoder = (*ServerTrust)(nil)
)

// EncodeMsgpack implements msgpack.CustomEncoder. It writes the active variant's fields
// with its type under "type", the same shape as the JSON encoding.
func (u ServerTrust) EncodeMsgpack(enc *msgpack.Encoder) error {
	switch v := u.Variant.(type) {
	case nil:
		return enc.EncodeNil()
	case SystemRootsServerTrust:
		return enc.Encode(struct {
			Type ServerTrustType `msgpack:"type"`
		}{Type: SystemRootsServerTrustType})
	case CertificateAuthorityServerTrust:
		return enc.Encode(struct {
			Type ServerTrustType `msgpack:"type"`
			CertificateAuthorityServerTrust
		}{Type: CertificateAuthorityServerTrustType, CertificateAuthorityServerTrust: v})
	case ValidationDisabledServerTrust:
		return enc.Encode(struct {
			Type ServerTrustType `msgpack:"type"`
		}{Type: ValidationDisabledServerTrustType})
	default:
		return errors.Newf("ServerTrust: unknown variant %T", v)
	}
}

// DecodeMsgpack implements msgpack.CustomDecoder. A nil value clears the variant. It
// returns a validation error for an unknown type.
func (u *ServerTrust) DecodeMsgpack(dec *msgpack.Decoder) error {
	raw, err := dec.DecodeRaw()
	if err != nil {
		return err
	}
	if len(raw) == 1 && raw[0] == msgpcode.Nil {
		u.Variant = nil
		return nil
	}
	var disc struct {
		Type ServerTrustType `msgpack:"type"`
	}
	if err := msgpack.Unmarshal(raw, &disc); err != nil {
		return err
	}
	switch disc.Type {
	case SystemRootsServerTrustType:
		u.Variant = SystemRootsServerTrust{}
	case CertificateAuthorityServerTrustType:
		var v CertificateAuthorityServerTrust
		if err := msgpack.Unmarshal(raw, &v); err != nil {
			return err
		}
		u.Variant = v
	case ValidationDisabledServerTrustType:
		u.Variant = ValidationDisabledServerTrust{}
	default:
		return errors.Wrapf(
			validate.ErrValidation,
			"unknown server trust type %q",
			disc.Type,
		)
	}
	return nil
}

var (
	_ msgpack.CustomEncoder = Transport{}
	_ msgpack.CustomDecoder = (*Transport)(nil)
)

// EncodeMsgpack implements msgpack.CustomEncoder. It writes the active variant's fields
// with its type under "type", the same shape as the JSON encoding.
func (u Transport) EncodeMsgpack(enc *msgpack.Encoder) error {
	switch v := u.Variant.(type) {
	case nil:
		return enc.EncodeNil()
	case PlaintextTransport:
		return enc.Encode(struct {
			Type TransportType `msgpack:"type"`
		}{Type: PlaintextTransportType})
	case TLSTransport:
		return enc.Encode(struct {
			Type TransportType `msgpack:"type"`
			TLSTransport
		}{Type: TLSTransportType, TLSTransport: v})
	default:
		return errors.Newf("Transport: unknown variant %T", v)
	}
}

// DecodeMsgpack implements msgpack.CustomDecoder. A nil value clears the variant, and
// an omitted field takes its default, as in the JSON encoding. It returns a validation
// error for an unknown type.
func (u *Transport) DecodeMsgpack(dec *msgpack.Decoder) error {
	raw, err := dec.DecodeRaw()
	if err != nil {
		return err
	}
	if len(raw) == 1 && raw[0] == msgpcode.Nil {
		u.Variant = nil
		return nil
	}
	var disc struct {
		Type TransportType `msgpack:"type"`
	}
	if err := msgpack.Unmarshal(raw, &disc); err != nil {
		return err
	}
	switch disc.Type {
	case PlaintextTransportType:
		u.Variant = PlaintextTransport{}
	case TLSTransportType:
		var v TLSTransport
		v.SetDefaults()
		if err := msgpack.Unmarshal(raw, &v); err != nil {
			return err
		}
		u.Variant = v
	default:
		return errors.Wrapf(
			validate.ErrValidation,
			"unknown transport type %q",
			disc.Type,
		)
	}
	return nil
}
