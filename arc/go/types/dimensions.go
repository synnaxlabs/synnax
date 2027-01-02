// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package types

// Common dimensions.
var (
	// DimTime is the dimension of a time span, such as s.
	DimTime = Dimensions{Time: 1}
	// DimTemperature is the dimension of a temperature, such as K.
	DimTemperature = Dimensions{Temperature: 1}

	dimNone      = Dimensions{}
	dimAngle     = Dimensions{Angle: 1}
	dimFrequency = Dimensions{Time: -1}
	dimPressure  = Dimensions{Mass: 1, Length: -1, Time: -2}
)
