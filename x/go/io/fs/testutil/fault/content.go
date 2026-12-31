// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package fault

import (
	"bytes"
	"slices"
)

var zeros [blockSize]byte

// content is the bytes of a file, in blocks. Contents share blocks: a copy of a content
// copies only its list of blocks. A shared block never changes, so a write replaces
// each shared block that it touches, and changes in place each block that only c holds.
// A nil block holds zeros. The last block holds zeros past size.
type content struct {
	blocks []*[blockSize]byte
	// owned is true at each block that only c holds. It can be shorter than blocks.
	owned []bool
	size  int64
}

// clone returns a content with the bytes of c. It shares the blocks of c.
func (c *content) clone() content {
	clear(c.owned)
	return content{blocks: slices.Clone(c.blocks), size: c.size}
}

// owns reports whether only c holds block b.
func (c *content) owns(b int64) bool { return b < int64(len(c.owned)) && c.owned[b] }

// setOwned records whether only c holds block b.
func (c *content) setOwned(b int64, owned bool) {
	if n := int(b) + 1; n > len(c.owned) {
		if !owned {
			return
		}
		c.owned = append(c.owned, make([]bool, n-len(c.owned))...)
	}
	c.owned[b] = owned
}

// readAt copies the bytes of c from off into p, up to the end of c, and returns their
// number.
func (c *content) readAt(p []byte, off int64) int {
	n := int(max(min(int64(len(p)), c.size-off), 0))
	for i := 0; i < n; {
		at := off + int64(i)
		b, in := at/blockSize, int(at%blockSize)
		end := i + min(n-i, blockSize-in)
		if block := c.blocks[b]; block != nil {
			copy(p[i:end], block[in:])
		} else {
			clear(p[i:end])
		}
		i = end
	}
	return n
}

// writeAt puts p in c at off. off+len(p) must not pass the size of c.
func (c *content) writeAt(p []byte, off int64) {
	for i := 0; i < len(p); {
		at := off + int64(i)
		b, in := at/blockSize, int(at%blockSize)
		end := i + min(len(p)-i, blockSize-in)
		c.put(b, in, p[i:end])
		i = end
	}
}

// put writes p in block b of c at the offset in. It replaces a shared block with a new
// block that holds p and the bytes of the old block around it. Zeros leave a nil block
// nil.
func (c *content) put(b int64, in int, p []byte) {
	if c.owns(b) {
		copy(c.blocks[b][in:], p)
		return
	}
	old := c.blocks[b]
	if old == nil && bytes.Equal(p, zeros[:len(p)]) {
		return
	}
	block := new([blockSize]byte)
	if old != nil {
		*block = *old
	}
	copy(block[in:], p)
	c.blocks[b] = block
	c.setOwned(b, true)
}

// resize sets the size of c. New bytes are zeros.
func (c *content) resize(size int64) {
	count := int((size + blockSize - 1) / blockSize)
	if size < c.size {
		c.blocks = slices.Delete(c.blocks, count, len(c.blocks))
		c.owned = c.owned[:min(len(c.owned), count)]
		c.zeroTail(size)
	} else {
		c.blocks = append(c.blocks, make([]*[blockSize]byte, count-len(c.blocks))...)
	}
	c.size = size
}

// zeroTail makes the bytes of the last block of c past size zero. size must fall in
// that block.
func (c *content) zeroTail(size int64) {
	in, last := int(size%blockSize), len(c.blocks)-1
	if in == 0 || c.blocks[last] == nil ||
		bytes.Equal(c.blocks[last][in:], zeros[in:]) {
		return
	}
	if c.owns(int64(last)) {
		clear(c.blocks[last][in:])
		return
	}
	block := new([blockSize]byte)
	copy(block[:in], c.blocks[last][:in])
	c.blocks[last] = block
	c.setOwned(int64(last), true)
}

// take puts block b of from in c, which must hold block b. Past the end of from, the
// block holds zeros.
func (c *content) take(from *content, b int64) {
	var block *[blockSize]byte
	if b < int64(len(from.blocks)) {
		block = from.blocks[b]
		from.setOwned(b, false)
	}
	c.blocks[b] = block
	c.setOwned(b, false)
	if b == int64(len(c.blocks))-1 {
		c.zeroTail(c.size)
	}
}

// takeRange puts the bytes of from in the range start, end in c. The range must fall in
// one block, and in both contents.
func (c *content) takeRange(from *content, start, end int64) {
	switch end - start {
	case 0:
	case blockSize:
		c.take(from, start/blockSize)
	default:
		var p [blockSize]byte
		n := from.readAt(p[:end-start], start)
		c.put(start/blockSize, int(start%blockSize), p[:n])
	}
}

// sameBlock reports whether block b holds the same bytes in c and in other, which must
// both hold it.
func (c *content) sameBlock(other *content, b int64) bool {
	x, y := c.blocks[b], other.blocks[b]
	switch {
	case x == y:
		return true
	case x == nil:
		return *y == zeros
	case y == nil:
		return *x == zeros
	default:
		return *x == *y
	}
}
