// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package calculation

import (
	"encoding/json/v2"

	"github.com/synnaxlabs/synnax/pkg/service/calculation"
	"github.com/synnaxlabs/x/errors"
)

const expressionChangedType = "sy.calculation.expression_changed"

// expressionChanged is the wire form of a calculation.ExpressionChangedError.
type expressionChanged struct {
	Key        calculation.Key `json:"key"`
	Expression string          `json:"expression"`
}

func encode(_ *errors.Codec, err error) (errors.Payload, bool) {
	changed, ok := errors.AsType[calculation.ExpressionChangedError](err)
	if !ok {
		return errors.Payload{}, false
	}
	data, mErr := json.Marshal(expressionChanged(changed))
	if mErr != nil {
		panic(errors.Wrap(mErr, "encode a changed expression"))
	}
	return errors.Payload{Type: expressionChangedType, Data: string(data)}, true
}

func decode(_ *errors.Codec, p errors.Payload) (error, bool) {
	if p.Type != expressionChangedType {
		return nil, false
	}
	var changed expressionChanged
	if err := json.Unmarshal([]byte(p.Data), &changed); err != nil {
		return errors.Wrap(err, "decode a changed expression"), true
	}
	return calculation.ExpressionChangedError(changed), true
}

// ErrorProvider encodes and decodes calculation.ExpressionChangedError, with its key
// and expression, for an errors.Codec.
func ErrorProvider() errors.Provider {
	return errors.Provider{Encode: encode, Decode: decode}
}
