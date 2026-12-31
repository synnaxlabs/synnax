// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package testutil

import (
	"encoding/json/v2"

	"github.com/synnaxlabs/x/telem"
)

// DecodeJSON unmarshals each sample of the JSON series s into a T. It does not check
// the data type of s.
func DecodeJSON[T any](s telem.Series) ([]T, error) {
	samples := s.Unmarshal[[]byte]()
	data := make([]T, len(samples))
	for i, b := range samples {
		if err := json.Unmarshal(b, &data[i]); err != nil {
			return nil, err
		}
	}
	return data, nil
}
