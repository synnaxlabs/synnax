// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package testutil provides Gomega matchers and helpers for series and frames in specs.
package testutil

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/onsi/gomega/types"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/telem"
	xtypes "github.com/synnaxlabs/x/types"
)

// writtenExcluded holds the fields that storage can change in a written series.
var writtenExcluded = []string{"TimeRange", "Alignment", "Clock", "Unit"}

type seriesMatcher struct {
	excludedFields set.Set[string]
	expected       telem.Series
}

// MatchSeries returns a Gomega matcher that compares two Series for equality.
// Two series are considered equal if they have the same:
// - DataType
// - TimeRange
// - Data contents
// - Alignment and AlignmentMultiple
// - Clock
// - Unit.
func MatchSeries(expected telem.Series) types.GomegaMatcher {
	return newSeriesMatcher(expected)
}

// newSeriesMatcher returns a matcher that skips the excluded fields: "DataType",
// "TimeRange", "Alignment", "Clock", "Unit", or "Data".
func newSeriesMatcher(expected telem.Series, excluded ...string) *seriesMatcher {
	return &seriesMatcher{expected: expected, excludedFields: set.New(excluded...)}
}

// MatchWrittenSeries returns a Gomega matcher that compares two Series for equality,
// but excludes TimeRange, Alignment, Clock, and Unit. This is useful when comparing
// Series that have been written to and read from storage, where these fields might
// differ but the actual data remains the same.
func MatchWrittenSeries(expected telem.Series) types.GomegaMatcher {
	return newSeriesMatcher(expected, writtenExcluded...)
}

// MatchSeriesData returns a matcher that compares the data type and data contents of
// two Series, ignoring TimeRange, Alignment, Clock, and Unit.
func MatchSeriesData(expected telem.Series) types.GomegaMatcher {
	return newSeriesMatcher(expected, writtenExcluded...)
}

// MatchSeriesDataV is a generic variant of MatchSeriesData that creates a Series from
// the provided sample data and returns a matcher. This is a convenience function for
// testing when you want to directly provide data values instead of constructing a
// Series first.
func MatchSeriesDataV[T telem.Sample](data ...T) types.GomegaMatcher {
	return MatchSeriesData(telem.NewSeriesV(data...))
}

func (m *seriesMatcher) Match(actual any) (success bool, err error) {
	actualSeries, ok := actual.(telem.Series)
	if !ok {
		return false, errors.Newf(
			"MatchSeries matcher expects a Series but got %K",
			actual,
		)
	}
	return m.matches(actualSeries), nil
}

func (m *seriesMatcher) matches(actual telem.Series) bool {
	if !m.excludedFields.Contains("DataType") &&
		actual.DataType != m.expected.DataType {
		return false
	}
	if !m.excludedFields.Contains("TimeRange") &&
		actual.TimeRange != m.expected.TimeRange {
		return false
	}
	if !m.excludedFields.Contains("Alignment") &&
		(actual.Alignment != m.expected.Alignment ||
			actual.Multiple() != m.expected.Multiple()) {
		return false
	}
	if !m.excludedFields.Contains("Clock") && actual.Clock != m.expected.Clock {
		return false
	}
	if !m.excludedFields.Contains("Unit") && actual.Unit != m.expected.Unit {
		return false
	}
	return m.excludedFields.Contains("Data") ||
		bytes.Equal(actual.Data, m.expected.Data)
}

func (m *seriesMatcher) FailureMessage(actual any) string {
	actualSeries, ok := actual.(telem.Series)
	if !ok {
		return fmt.Sprintf("Expected Series but got %K", actual)
	}
	var (
		differences    []string
		dataTypesEqual = actualSeries.DataType == m.expected.DataType
	)
	if !m.excludedFields.Contains("DataType") && !dataTypesEqual {
		differences = append(differences, fmt.Sprintf(
			"DataType:\n\tExpected: %v\n\tActual: %v",
			m.expected.DataType,
			actualSeries.DataType,
		))
	}
	if !m.excludedFields.Contains("TimeRange") &&
		actualSeries.TimeRange != m.expected.TimeRange {
		differences = append(differences, fmt.Sprintf(
			"TimeRange:\n\tExpected: %s\n\tActual: %s",
			m.expected.TimeRange,
			actualSeries.TimeRange,
		))
	}
	if !m.excludedFields.Contains("Alignment") &&
		actualSeries.Alignment != m.expected.Alignment {
		differences = append(differences, fmt.Sprintf(
			"Alignment:\n\tExpected: %v\n\tActual: %v",
			m.expected.Alignment,
			actualSeries.Alignment,
		))
	}
	if !m.excludedFields.Contains("Alignment") &&
		actualSeries.Multiple() != m.expected.Multiple() {
		differences = append(differences, fmt.Sprintf(
			"AlignmentMultiple:\n\tExpected: %d\n\tActual: %d",
			m.expected.Multiple(),
			actualSeries.Multiple(),
		))
	}
	if !m.excludedFields.Contains("Clock") &&
		actualSeries.Clock != m.expected.Clock {
		differences = append(differences, fmt.Sprintf(
			"Clock:\n\tExpected: %d\n\tActual: %d",
			m.expected.Clock,
			actualSeries.Clock,
		))
	}
	if !m.excludedFields.Contains("Unit") && actualSeries.Unit != m.expected.Unit {
		differences = append(differences, fmt.Sprintf(
			"Unit:\n\tExpected: %d\n\tActual: %d",
			m.expected.Unit,
			actualSeries.Unit,
		))
	}
	if dataTypesEqual && !m.excludedFields.Contains("Data") &&
		!bytes.Equal(actualSeries.Data, m.expected.Data) {
		differences = append(differences, fmt.Sprintf(
			"Data:\n\tExpected: %v\n\tActual: %v",
			m.expected.DataString(),
			actualSeries.DataString(),
		))
	}
	return "Series did not match:\n" + formatDifferences(differences)
}

func (m *seriesMatcher) NegatedFailureMessage(actual any) string {
	return fmt.Sprintf("Expected series not to match:\n\tActual: %v\n\tExpected: %v",
		actual, m.expected)
}

func formatDifferences(differences []string) string {
	var result strings.Builder
	for i, diff := range differences {
		if i > 0 {
			result.WriteString("\n")
		}
		result.WriteString(diff)
	}
	return result.String()
}

type frameMatcher[K xtypes.SizedNumeric] struct {
	expected telem.Frame[K]
	excluded []string
}

// MatchFrame returns a Gomega matcher that compares two Frame objects for equality.
// The matcher verifies that both frames have the same number of series and that each
// series matches its corresponding one in the expected frame. K must be a numeric type.
func MatchFrame[K xtypes.SizedNumeric](expected telem.Frame[K]) types.GomegaMatcher {
	return &frameMatcher[K]{expected: expected}
}

// MatchWrittenFrame is MatchFrame with each series compared as MatchWrittenSeries does.
func MatchWrittenFrame[K xtypes.SizedNumeric](
	expected telem.Frame[K],
) types.GomegaMatcher {
	return &frameMatcher[K]{expected: expected, excluded: writtenExcluded}
}

func (m *frameMatcher[K]) Match(actual any) (success bool, err error) {
	actualFrame, ok := actual.(telem.Frame[K])
	if !ok {
		return false, errors.Newf(
			"MatchFrame matcher expects a Frame but got %K",
			actual,
		)
	}
	if actualFrame.Count() != m.expected.Count() {
		return false, nil
	}
	for k := range actualFrame.Keys() {
		decodedSeries := actualFrame.Get(k)
		originalSeries := m.expected.Get(k)
		if len(decodedSeries.Series) != len(originalSeries.Series) {
			return false, nil
		}
		for i, s := range decodedSeries.Series {
			if !newSeriesMatcher(originalSeries.Series[i], m.excluded...).
				matches(s) {
				return false, nil
			}
		}
	}
	return true, nil
}

func (m *frameMatcher[K]) FailureMessage(actual any) string {
	actualFrame, ok := actual.(telem.Frame[K])
	if !ok {
		return fmt.Sprintf("Expected Frame but got %K", actual)
	}
	if actualFrame.Count() != m.expected.Count() {
		return fmt.Sprintf("Frames have different counts: expected %d, got %d",
			m.expected.Count(), actualFrame.Count())
	}
	for k := range actualFrame.Keys() {
		decodedSeries := actualFrame.Get(k)
		originalSeries := m.expected.Get(k)
		for i, s := range decodedSeries.Series {
			sm := newSeriesMatcher(originalSeries.Series[i], m.excluded...)
			if !sm.matches(s) {
				return sm.FailureMessage(s)
			}
		}
	}
	return "Frames match"
}

func (m *frameMatcher[K]) NegatedFailureMessage(actual any) string {
	actualFrame, ok := actual.(telem.Frame[K])
	if !ok {
		return fmt.Sprintf("Expected Frame but got %K", actual)
	}
	if actualFrame.Count() != m.expected.Count() {
		return fmt.Sprintf(
			"Frames have different number of series: expected %d, got %d",
			m.expected.Count(),
			actualFrame.Count(),
		)
	}
	for k := range actualFrame.Keys() {
		decodedSeries := actualFrame.Get(k)
		originalSeries := m.expected.Get(k)
		for i, s := range decodedSeries.Series {
			sm := newSeriesMatcher(originalSeries.Series[i], m.excluded...)
			if sm.matches(s) {
				return fmt.Sprintf("Frames match for key %v", k)
			}
		}
	}
	return "Frames do not match"
}
