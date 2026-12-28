// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package recovery

import (
	"github.com/synnaxlabs/x/errors"
)

// ErrHeadsLost marks the ErrCorrupt of an Open on the pointer log of a root that
// holds a part or a segment file and no head or log of its database. Repair makes a
// new database in such a root and sets aside each segment file.
var ErrHeadsLost = errors.New("the heads and logs of the database are lost")

// ErrRecordRefused marks the error of an Open on the pointer log whose log holds a
// record that passes its checks and breaks a rule of the state. Repair skips such a
// record.
var ErrRecordRefused = errors.New("the log holds a record that breaks a rule")

// ErrIdentity is the refusal of an Open on the pointer log of a root whose newest
// head names a database other than the one that WithIdentity states, or names one
// when WithIdentity states none. The Open changed no file. A lost or restored
// record of the identity causes it, and so does an undo that left the files of the
// pointer log in place.
var ErrIdentity = errors.New("the root holds the files of another database")
