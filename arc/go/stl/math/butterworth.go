// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package math

import (
	"math"
	"math/cmplx"
)

// maxFilterOrder is the highest order of a filter. Accuracy does not set it: at order
// 16 the output is still exact to 11 digits. But each order makes the output overshoot
// a step more and settle later, and at order 8 the overshoot is 16%.
const maxFilterOrder = 8

// mode is the part of a filter that one pole of its upper half plane sets, together
// with the conjugate of that pole.
type mode struct {
	pole complex128
	// weight is the factor of the state in the output.
	weight complex128
	// state is how far the mode is from rest at the last input. It is 0 at rest.
	state complex128
	// decay is the factor of the state, and drive the factor of the change of the
	// input, over the current step.
	decay, drive complex128
}

// prepare sets the factors of the mode for a step, in radians at the cutoff.
func (m *mode) prepare(step float64) {
	// decay - 1 loses its digits for a small step, so it comes first.
	grow := math.Expm1(real(m.pole) * step)
	sin, cos := math.Sincos(imag(m.pole) * step / 2)
	change := complex(grow-2*(1+grow)*sin*sin, 2*(1+grow)*sin*cos)
	m.decay = 1 + change
	// The pole is on the unit circle, so its conjugate is its inverse.
	m.drive = change * complex(real(m.pole)/step, -imag(m.pole)/step)
}

// butterworth is a low-pass or high-pass Butterworth filter of an order above 1. Each
// output is exact for an input that changes in a straight line from sample to sample,
// so a step can have any length.
type butterworth struct {
	order int64
	// step is the time step that the modes are ready for, in radians at the cutoff.
	step float64
	// input is the last input.
	input float64
	all   [(maxFilterOrder + 1) / 2]mode
}

func (b *butterworth) modes() []mode { return b.all[:(b.order+1)/2] }

// start puts the filter at rest at the input x, and returns the output.
func (b *butterworth) start(x float64, order int64, high bool) float64 {
	*b = butterworth{order: order, input: x}
	pole := func(k int64) complex128 {
		return cmplx.Rect(1, math.Pi*float64(2*k+order+1)/float64(2*order))
	}
	modes := b.modes()
	for i := range modes {
		k := int64(i)
		p := pole(k)
		// The weight is the residue of the filter at the pole, divided by the pole.
		weight := 1 / p
		for j := range order {
			if j != k {
				weight /= p - pole(j)
			}
			if high {
				weight *= p
			}
		}
		// The real pole of an odd order has no conjugate.
		if 2*k+1 != order {
			weight *= 2
		}
		modes[i] = mode{pole: p, weight: weight}
	}
	if high {
		return 0
	}
	return x
}

// next folds x, sampled dt seconds after the last sample, into the filter at the cutoff
// fc, and returns the output.
func (b *butterworth) next(x, fc, dt float64, high bool) float64 {
	modes := b.modes()
	// The bounds only keep an extreme cutoff from giving NaN.
	step := min(max(2*math.Pi*fc*dt, 1e-300), 1e300)
	if step != b.step {
		b.step = step
		for i := range modes {
			modes[i].prepare(step)
		}
	}
	change := x - b.input
	b.input = x
	out := x
	if high {
		out = 0
	}
	for i := range modes {
		m := &modes[i]
		m.state = m.decay*m.state +
			complex(change*real(m.drive), change*imag(m.drive))
		// A constant input would leave the state subnormal, which is slow on x86.
		if math.Abs(real(m.state))+math.Abs(imag(m.state)) < 1e-200 {
			m.state = 0
		}
		out += real(m.weight)*real(m.state) - imag(m.weight)*imag(m.state)
	}
	return out
}
