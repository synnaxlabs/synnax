// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package channel defines the distribution layer channel and its key. It also assigns
// keys to new channels.
package channel

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/samber/lo"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/unit"
	"github.com/synnaxlabs/x/unsafe"
)

// LocalKey is the last 20 bits of a channel key. In a free key, and in a key of v0.62,
// it is the number of the channel on the node in the first 12 bits.
type LocalKey types.Uint20

// Key is a unique identifier for a channel in the Synnax database. Only a free key, or
// a key of v0.62, holds a node in its first 12 bits. The Leaseholder method of the
// channel service returns the node that leases a channel.
type Key uint32

// NewKey generates a new Key from the provided components.
func NewKey(nodeKey node.Key, localKey LocalKey) Key {
	// Node key is the first 12 bits,
	k1 := uint32(nodeKey) << 20
	// Local key is the last 20 bits
	k2 := uint32(localKey)
	return Key(k1 | k2)
}

// Lease returns the node in the first 12 bits of k: node.KeyFree for a free channel,
// and the node that leases a channel of v0.62. In another key it is no node.
func (k Key) Lease() node.Key { return node.Key(k >> 20) }

// LocalKey returns the local key for the Key.
func (k Key) LocalKey() LocalKey { return LocalKey(k & 0xFFFFF) }

// Free returns true when the channel is not leased to any node i.e. it is a non-leased
// virtual channel.
func (k Key) Free() bool { return k.Lease() == node.KeyFree }

// FreeKey asks a create for the key of a free channel. No channel has it.
const FreeKey = Key(uint32(node.KeyFree) << 20)

// Assigned reports whether k is the key of a channel, and not a request for one: 0 or
// FreeKey.
func (k Key) Assigned() bool { return k != 0 && k != FreeKey }

// String implements fmt.Stringer.
func (k Key) String() string { return strconv.FormatUint(uint64(k), 10) }

// Keys extends []Key with a few convenience methods.
type Keys []Key

// KeysFromUint32 reinterprets a slice of uint32 as Keys without a copy.
func KeysFromUint32(keys []uint32) Keys {
	return unsafe.ReinterpretSlice[uint32, Key](keys)
}

// Uint32 reinterprets the Keys as a slice of uint32 without a copy.
func (k Keys) Uint32() []uint32 { return unsafe.ReinterpretSlice[Key, uint32](k) }

// Contains returns true if the slice contains the given key, false otherwise.
func (k Keys) Contains(key Key) bool { return slices.Contains(k, key) }

// lookupScanLimit is the most comparisons for which a Lookup scans its keys instead of
// hashing them. A scan of a few keys costs less than a hash.
const lookupScanLimit = 1024

// Lookup reports whether a set of keys contains a key.
type Lookup struct {
	keys   Keys
	hashed set.Set[Key]
}

// Lookup returns a Lookup of k for a caller that calls Contains about n times. The
// caller must not change k while the Lookup is in use.
func (k Keys) Lookup(n int) Lookup {
	if len(k)*n <= lookupScanLimit {
		return Lookup{keys: k}
	}
	return Lookup{hashed: set.New(k...)}
}

// Contains reports whether l contains key.
func (l Lookup) Contains(key Key) bool {
	if l.hashed != nil {
		return l.hashed.Contains(key)
	}
	return l.keys.Contains(key)
}

// Unique removes duplicate keys from the slice and returns the result.
func (k Keys) Unique() Keys { return lo.Uniq(k) }

// Channel is the minimal, distribution-layer representation of a channel. It carries
// only the storage and routing metadata the distribution layer needs to route frames.
// The small fields sit beside the key, so that a record takes 48 bytes. An open copies
// the record of each of its channels several times.
type Channel struct {
	// RawKey is the key of the channel. In a create, 0 asks for a key and FreeKey asks
	// for the key of a free channel.
	RawKey Key
	// Unit is the key of the unit of new samples. Storage keeps it with the samples and
	// never reads its meaning.
	Unit uint16
	// Virtual is true if this channel does not persist data and is used only for
	// streaming.
	Virtual bool
	// Name is the human-readable channel name.
	Name string
	// DataType is the data type of samples stored in this channel.
	DataType telem.DataType
	// Units holds the text of each unit that the samples of the channel have, by its
	// key. It is nil for a channel that never had a unit, and no caller may change it.
	Units map[uint16]string
}

// FirstUnit returns the lowest key with text in units, the text of each unit of a
// channel by its key, or 0 for none. The first unit that a channel gets says what its
// numbers already were.
func FirstUnit[K ~uint16](units map[K]string) K {
	var (
		first K
		ok    bool
	)
	for key, text := range units {
		if text != "" && (!ok || key < first) {
			first, ok = key, true
		}
	}
	return first
}

// FindUnit returns the key of the unit that text names: the unit of new samples when
// that has the text, and otherwise the highest key that does. It returns false when the
// channel never had the unit.
func (c Channel) FindUnit(text string) (uint16, bool) {
	return FindUnit(c.Units, c.Unit, text)
}

// FindUnit does what Channel.FindUnit does for a channel with units, the text of each
// of its units by its key, whose new samples are in the unit with key now.
func FindUnit[K ~uint16](units map[K]string, now K, text string) (K, bool) {
	text = unit.Normalize(text)
	if text == "" {
		return 0, false
	}
	if units[now] == text {
		return now, true
	}
	var (
		found K
		ok    bool
	)
	for key, other := range units {
		if other == text && key >= found {
			found, ok = key, true
		}
	}
	return found, ok
}

// Key returns the key for the Channel.
func (c Channel) Key() Key { return c.RawKey }

// LeasedVirtual returns true if c is a virtual channel that a node leases. It has no
// storage, and the framer of its leaseholder writes it.
func (c Channel) LeasedVirtual() bool { return c.Virtual && !c.RawKey.Free() }

// String implements fmt.Stringer.
func (c Channel) String() string {
	if c.Name != "" {
		return fmt.Sprintf("[%s]<%d>", c.Name, c.Key())
	}
	return fmt.Sprintf("<%d>", c.Key())
}
