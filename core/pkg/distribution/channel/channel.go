// Copyright 2026 Synnax Labs, Inc.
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
	"github.com/synnaxlabs/cesium"
	"github.com/synnaxlabs/synnax/pkg/distribution/node"
	"github.com/synnaxlabs/x/control"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	"github.com/synnaxlabs/x/types"
	"github.com/synnaxlabs/x/unsafe"
)

// LocalKey is a 20-bit unsigned integer representing the locally-unique portion of a
// channel key within a node. Combined with a [node.Key] to form the global channel Key.
type LocalKey types.Uint20

// Key is a unique identifier for a channel in the Synnax database. Composed of a
// node key (first 12 bits) and a local key (last 20 bits), enabling distributed
// assignment while maintaining global uniqueness.
type Key uint32

// NewKey generates a new Key from the provided components.
func NewKey(nodeKey node.Key, localKey LocalKey) Key {
	// Node key is the first 12 bits,
	k1 := uint32(nodeKey) << 20
	// Local key is the last 20 bits
	k2 := uint32(localKey)
	return Key(k1 | k2)
}

// Lease returns the key of the node that leases the channel.
func (k Key) Lease() node.Key { return node.Key(k >> 20) }

// LocalKey returns the local key for the Key.
func (k Key) LocalKey() LocalKey { return LocalKey(k & 0xFFFFF) }

// Free returns true when the channel is not leased to any node i.e. it is a non-leased
// virtual channel.
func (k Key) Free() bool { return k.Lease() == node.KeyFree }

// String implements fmt.Stringer.
func (k Key) String() string { return strconv.FormatUint(uint64(k), 10) }

// Keys extends []Key with a few convenience methods.
type Keys []Key

// KeysFromChannels returns a slice of Keys from a slice of Channel(s).
func KeysFromChannels(channels []Channel) Keys {
	return lo.Map(channels, func(ch Channel, _ int) Key { return ch.Key() })
}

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
// only the storage and routing metadata the distribution layer needs to allocate local
// keys, create storage, and route frames.
type Channel struct {
	// Name is the human-readable channel name.
	Name string
	// Leaseholder is the node that holds the lease for this channel and is authorized
	// to accept writes.
	Leaseholder node.Key
	// DataType is the data type of samples stored in this channel.
	DataType telem.DataType
	// IsIndex is true if this channel is an index channel.
	IsIndex bool
	// LocalKey is the locally-unique portion of this channel's key.
	LocalKey LocalKey
	// LocalIndex is the local key of the channel used to index this channel's values.
	LocalIndex LocalKey
	// Virtual is true if this channel does not persist data and is used only for
	// streaming.
	Virtual bool
	// Concurrency sets the policy for concurrent writes to the channel's data. Only
	// virtual channels can have a policy of shared concurrency.
	Concurrency control.Concurrency
}

// Key returns the key for the Channel.
func (c Channel) Key() Key { return NewKey(c.Leaseholder, c.LocalKey) }

// LeasedVirtual returns true if c is a virtual channel that a node leases. It has no
// storage, and the framer of its leaseholder writes it.
func (c Channel) LeasedVirtual() bool { return c.Virtual && !c.Leaseholder.Free() }

// Index returns the key for the Channel's index channel.
func (c Channel) Index() Key {
	if c.LocalIndex == 0 {
		return 0
	}
	return NewKey(c.Leaseholder, c.LocalIndex)
}

// Lease returns the key of the node that leases the channel.
func (c Channel) Lease() node.Key { return c.Leaseholder }

// String implements fmt.Stringer.
func (c Channel) String() string {
	if c.Name != "" {
		return fmt.Sprintf("[%s]<%d>", c.Name, c.Key())
	}
	return fmt.Sprintf("<%d>", c.Key())
}

// ToStorage returns the storage representation of each channel that has a storage
// channel. Free and virtual channels have none, so ToStorage leaves them out.
func ToStorage(channels []Channel) []cesium.Channel {
	stored := make([]cesium.Channel, 0, len(channels))
	for _, c := range channels {
		if c.Key().Free() || c.Virtual {
			continue
		}
		stored = append(stored, cesium.Channel{
			Key:         cesium.ChannelKey(c.Key()),
			IsIndex:     c.IsIndex,
			DataType:    c.DataType,
			Index:       cesium.ChannelKey(c.Index()),
			Concurrency: cesium.Concurrency(c.Concurrency),
		})
	}
	return stored
}

// StampedIndexes returns the index of each stored data channel in channels that has
// one, keyed by the data channel. Free and virtual channels are left out. A writer of
// channels that auto indexes stamps these indexes, and adds each one that it does not
// write to its keys.
func StampedIndexes(channels []Channel) map[Key]Key {
	indexes := make(map[Key]Key, len(channels))
	for _, ch := range channels {
		if ch.Key().Free() || ch.Virtual || ch.IsIndex || ch.Index() == 0 {
			continue
		}
		indexes[ch.Key()] = ch.Index()
	}
	return indexes
}
