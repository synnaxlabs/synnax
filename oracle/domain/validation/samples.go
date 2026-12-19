// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package validation

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/x/errors"
)

// MaxSamplesPerReadRule is the name of the rule that SamplesPerRead holds.
const MaxSamplesPerReadRule = "max_samples_per_read"

// SamplesPerRead is the rule that a struct sets with `@validate max_samples_per_read
// <max> <sample rate> <stream rate> <items> [if|unless <flag>]`. One read holds
// floor(sample rate / stream rate) samples of each counted item, and of one item when
// none counts. The total must be at most Max. The rule holds no bound while the stream
// rate is not positive, and its error is on the sample rate field.
type SamplesPerRead struct {
	// Max is the most samples that one read may hold.
	Max int64
	// SampleRate and StreamRate are the names of the two rate fields.
	SampleRate, StreamRate string
	// Items is the name of the list field whose items the rule counts.
	Items string
	// Flag is the name of the bool field of an item that decides if the item counts, or
	// empty when every item counts.
	Flag string
	// Counted is the value of Flag that counts an item.
	Counted bool
}

// Message returns the error message of the rule, the same in every language.
func (s SamplesPerRead) Message() string {
	items := words(s.Items)
	if s.Flag != "" {
		if s.Counted {
			items = words(s.Flag) + " " + items
		} else {
			items += " that are not " + words(s.Flag)
		}
	}
	return fmt.Sprintf(
		"must be at most %s times the %s, divided by the number of %s, or by 1 "+
			"when there are none",
		groupDigits(s.Max), words(s.StreamRate), items,
	)
}

func words(name string) string { return strings.ReplaceAll(name, "_", " ") }

// groupDigits writes n with a comma between each group of three digits.
func groupDigits(n int64) string {
	digits := strconv.FormatInt(n, 10)
	var b strings.Builder
	for i, d := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	return b.String()
}

// ParseSamplesPerRead returns the max_samples_per_read rule of domains, or nil when
// domains set none. It returns an error when the rule is malformed.
func ParseSamplesPerRead(
	domains map[string]resolution.Domain,
) (*SamplesPerRead, error) {
	expr, ok := domains["validate"].Expressions.Find(MaxSamplesPerReadRule)
	if !ok {
		return nil, nil
	}
	const usage = "must be max_samples_per_read <max> <sample rate> <stream rate> " +
		"<items> [if|unless <flag>]"
	v := expr.Values
	if len(v) != 4 && len(v) != 6 {
		return nil, errors.New(usage)
	}
	if v[0].Kind != resolution.ValueKindInt || v[0].IntValue <= 0 {
		return nil, errors.New("its max must be a positive integer")
	}
	for _, name := range v[1:] {
		if name.Kind != resolution.ValueKindIdent {
			return nil, errors.New(usage)
		}
	}
	rule := &SamplesPerRead{
		Max:        v[0].IntValue,
		SampleRate: v[1].IdentValue,
		StreamRate: v[2].IdentValue,
		Items:      v[3].IdentValue,
	}
	if len(v) == 4 {
		return rule, nil
	}
	switch v[4].IdentValue {
	case "if":
		rule.Counted = true
	case "unless":
	default:
		return nil, errors.New(usage)
	}
	rule.Flag = v[5].IdentValue
	return rule, nil
}

// SamplesPerReadOf returns the max_samples_per_read rule of t, or nil when t sets none
// or sets a malformed one, which the analyzer rejects.
func SamplesPerReadOf(t resolution.Type) *SamplesPerRead {
	rule, err := ParseSamplesPerRead(t.Domains)
	if err != nil {
		return nil
	}
	return rule
}
