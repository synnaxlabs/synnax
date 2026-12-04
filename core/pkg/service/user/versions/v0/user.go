// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v0 holds the frozen version 0 format of a user. Migrations read it to re-key
// stored users, re-encode them to Orc, and upgrade them to version 1.
package v0

import (
	"uuid"

	xmsgpack "github.com/synnaxlabs/x/encoding/msgpack"
	"github.com/vmihailenco/msgpack/v5"
)

// DecodeMsgpack implements msgpack.CustomDecoder, supporting both legacy uppercase
// MessagePack field names (e.g. "Key", "Username") and new lowercase field names for
// backward compatibility.
func (u *User) DecodeMsgpack(dec *msgpack.Decoder) error {
	type alias User
	raw, err := dec.DecodeRaw()
	if err != nil {
		return err
	}
	if err := xmsgpack.Unmarshal(raw, (*alias)(u)); err != nil {
		return err
	}
	keyIsNil := u.Key == uuid.Nil()
	usernameEmpty := len(u.Username) == 0
	if keyIsNil || usernameEmpty {
		var legacy struct {
			Username string
			Key      Key
		}
		if err := xmsgpack.Unmarshal(raw, &legacy); err != nil {
			return err
		}
		if keyIsNil {
			u.Key = legacy.Key
		}
		if usernameEmpty {
			u.Username = legacy.Username
		}
	}
	return nil
}
