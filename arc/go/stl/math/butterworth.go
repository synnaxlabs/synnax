// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package math

import "math"

// maxFilterOrder is the highest order of a filter. Accuracy does not set it: at order
// 16 the output is still exact to 13 digits. But each order makes the output overshoot
// a step more and settle later, and at order 8 the overshoot is 16%.
const maxFilterOrder = 8

// onePole is a first-order section.
type onePole struct {
	// low is the low-pass output, and high is the input minus low.
	low, high float64
}

// next folds x into the section with the warped step g, and returns the high-pass or
// the low-pass output.
func (p *onePole) next(x, g float64, high bool) float64 {
	p.low = (p.low + g*(p.high+x)) / (1 + g)
	p.high = x - p.low
	if high {
		return p.high
	}
	return p.low
}

// twoPole is a second-order section in state-variable form. It keeps its outputs and
// not products with a step, so each step can have its own length.
type twoPole struct {
	low, band, high float64
	// damping is the inverse of the quality factor.
	damping float64
	// gain is 1 / (1 + g*(g + damping)) for the current warped step g.
	gain float64
}

func (p *twoPole) next(x, g float64, high bool) float64 {
	band := p.band + g*p.high
	low := p.low + g*p.band
	p.band = p.gain * (band + g*(x-low))
	p.low = low + g*p.band
	p.high = x - p.damping*p.band - p.low
	if high {
		return p.high
	}
	return p.low
}

// butterworth is a low-pass or high-pass Butterworth filter of an order above 1. It
// integrates each step with the trapezoidal rule. No step length can make it unstable.
type butterworth struct {
	order int64
	// step is the product of the cutoff and the time step that g and the gains are for.
	step float64
	// g is the warped step, tan(pi * step).
	g float64
	// one is in use for an odd order.
	one onePole
	two [maxFilterOrder / 2]twoPole
}

func (b *butterworth) sections() []twoPole { return b.two[:b.order/2] }

// start puts the filter at rest at the input x, and returns the output.
func (b *butterworth) start(x float64, order int64, high bool) float64 {
	*b = butterworth{order: order}
	if order%2 == 1 {
		b.one.low = x
		if high {
			x = 0
		}
	}
	two := b.sections()
	for i := range two {
		// The most damped section is first, which keeps the values between the sections
		// small.
		angle := math.Pi * float64(2*(len(two)-i)-1) / float64(2*order)
		two[i] = twoPole{low: x, damping: 2 * math.Sin(angle)}
		if high {
			x = 0
		}
	}
	return x
}

// next folds x, sampled dt seconds after the last sample, into the filter at the cutoff
// fc, and returns the output. A cutoff near the Nyquist frequency of the step moves
// down to nyquistRatio of its rate.
func (b *butterworth) next(x, fc, dt float64, high bool) float64 {
	two := b.sections()
	if step := min(fc*dt, nyquistRatio); step != b.step {
		b.step, b.g = step, math.Tan(math.Pi*step)
		for i := range two {
			two[i].gain = 1 / (1 + b.g*(b.g+two[i].damping))
		}
	}
	if b.order%2 == 1 {
		x = b.one.next(x, b.g, high)
	}
	for i := range two {
		x = two[i].next(x, b.g, high)
	}
	return x
}
