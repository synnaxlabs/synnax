// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package validate checks values against rules and collects each failure as an error at
// the path of the field. Configuration and schema types use it in their Validate
// methods.
package validate

import (
	"fmt"
	stdmath "math"
	"reflect"
	"strconv"
	"unicode/utf8"

	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/math"
	"github.com/synnaxlabs/x/override"
	"github.com/synnaxlabs/x/set"
	"github.com/synnaxlabs/x/types"
)

// Validator collects validation errors.
type Validator struct{ errs []error }

// New returns a Validator with no errors.
func New() *Validator { return &Validator{} }

// Error returns the accumulated validation errors.
func (v *Validator) Error() error { return errors.Join(v.errs...) }

// Exec runs a function and adds any error it returns to the accumulated errors.
func (v *Validator) Exec(fn func() error) {
	if err := fn(); err != nil {
		v.errs = append(v.errs, err)
	}
}

// ruleError is a validation failure. It matches ErrValidation without adding the text
// of ErrValidation to its message.
type ruleError struct{ error }

func (e ruleError) Unwrap() error { return e.error }

func (ruleError) Is(target error) bool { return target == ErrValidation }

// Errorf returns a validation error whose message is the formatted text alone.
func Errorf(format string, args ...any) error {
	return ruleError{errors.Newf(format, args...)}
}

// causedError is an error with its own message over a cause that errors.As reaches and
// errors.Is does not, so no sentinel of the cause decides how a codec encodes it.
type causedError struct {
	msg   string
	cause error
}

func (e causedError) Error() string { return e.msg }

func (e causedError) As(target any) bool { return errors.As(e.cause, target) }

// WithCause returns a validation error whose message is the formatted text alone.
// errors.As finds cause through it, and errors.Is does not.
func WithCause(cause error, format string, args ...any) error {
	return ruleError{causedError{msg: fmt.Sprintf(format, args...), cause: cause}}
}

// Ternary adds the error with the given message to the validator if the condition is
// true.
func (v *Validator) Ternary(path string, cond bool, msg string) bool {
	if cond {
		v.errs = append(v.errs, PathedError(ruleError{errors.New(msg)}, path))
	}
	return len(v.errs) > 0
}

func (v *Validator) Ternaryf(field string, cond bool, format string, args ...any) bool {
	if cond {
		err := PathedError(ruleError{errors.Newf(format, args...)}, field)
		v.errs = append(v.errs, err)
	}
	return len(v.errs) > 0
}

// linkedError is a failure of a rule that also reads other fields.
type linkedError struct {
	error
	fields []string
}

func (e linkedError) Unwrap() error { return e.error }

// TernaryLinked is Ternary for a rule that compares field with linked, the names of
// other fields of the same object. LinkedFields reads them from the error.
func (v *Validator) TernaryLinked(
	field string,
	cond bool,
	msg string,
	linked ...string,
) bool {
	if cond {
		err := ruleError{linkedError{error: errors.New(msg), fields: linked}}
		v.errs = append(v.errs, PathedError(err, field))
	}
	return len(v.errs) > 0
}

// LinkedFields returns the names that TernaryLinked took for err, or nil for any other
// error. Each names a field of the object that holds the field at the path of err. An
// error that a codec decoded has none.
func LinkedFields(err error) []string {
	linked, _ := errors.AsType[linkedError](err)
	return linked.fields
}

// NotNil returns true and attaches an error to v if the value is nil.
func (v *Validator) NotNil(field string, value any) bool {
	isNil := value == nil
	if !isNil {
		rv := reflect.ValueOf(value)
		switch rv.Kind() {
		case reflect.Chan, reflect.Func, reflect.Interface,
			reflect.Map, reflect.Pointer, reflect.Slice:
			isNil = rv.IsNil()
		}
	}
	return v.Ternary(field, isNil, "must be non-nil")
}

// Positive returns true and attaches an error to v if the value is not greater than
// zero or is not finite.
func (v *Validator) Positive[T types.Numeric](field string, value T) bool {
	return v.Ternary(field, !math.Finite(value) || value <= 0, "must be positive")
}

// InBounds returns true and attaches an error to v if the value is outside the
// half-open interval [lower, upper) or is not finite.
func (v *Validator) InBounds[T types.Numeric](
	field string,
	value, lower, upper T,
) bool {
	return v.Ternaryf(
		field,
		!math.Finite(value) || value < lower || value >= upper,
		"must be in bounds [%v, %v)",
		lower,
		upper,
	)
}

// GreaterThan returns true and attaches an error to v if the value is not greater than
// the threshold or is not finite.
func (v *Validator) GreaterThan[T types.Numeric](
	field string,
	value T,
	threshold T,
) bool {
	return v.Ternaryf(
		field,
		!math.Finite(value) || value <= threshold,
		"must be greater than %v",
		threshold,
	)
}

// GreaterThanEq returns true and attaches an error to v if the value is less than the
// threshold or is not finite.
func (v *Validator) GreaterThanEq[T types.Numeric](
	field string,
	value T,
	threshold T,
) bool {
	return v.Ternaryf(
		field,
		!math.Finite(value) || value < threshold,
		"must be greater than or equal to %v",
		threshold,
	)
}

// LessThanEq returns true and attaches an error to v if the value is greater than the
// threshold or is not finite.
func (v *Validator) LessThanEq[T types.Numeric](
	field string,
	value T,
	threshold T,
) bool {
	return v.Ternaryf(
		field,
		!math.Finite(value) || value > threshold,
		"must be less than or equal to %v",
		threshold,
	)
}

// Finite returns true and attaches an error to v if the value is NaN or infinite.
func (v *Validator) Finite[T types.Numeric](field string, value T) bool {
	return v.Ternary(field, !math.Finite(value), "must be finite")
}

// NonZero returns true and attaches an error to v if the value is zero.
func (v *Validator) NonZero[T comparable](field string, value T) bool {
	var zero T
	return v.Ternary(field, value == zero, "must be non-zero")
}

// NonZeroable returns true and attaches an error to v if the value reports itself as
// zero.
func (v *Validator) NonZeroable(field string, value override.Zeroable) bool {
	return v.Ternary(field, value.IsZero(), "must be non-zero")
}

// NotEmptySlice returns true and attaches an error to v if the slice is empty.
func (v *Validator) NotEmptySlice[T any](field string, value []T) bool {
	return v.Ternary(field, len(value) == 0, "must be non-empty")
}

// MinItems returns true and attaches an error to v if the slice has fewer than minLen
// items.
func (v *Validator) MinItems[T any](field string, value []T, minLen int) bool {
	return v.Ternaryf(
		field, len(value) < minLen, "must hold at least %d items", minLen,
	)
}

// NotEmptyString returns true and attaches an error to v if the string is empty.
func (v *Validator) NotEmptyString[T ~string](field string, value T) bool {
	return v.Ternary(field, value == "", "required")
}

// MinLength returns true and attaches an error to v if the string has fewer than minLen
// Unicode code points.
func (v *Validator) MinLength[T ~string](field string, value T, minLen int) bool {
	return v.Ternaryf(
		field,
		utf8.RuneCountInString(string(value)) < minLen,
		"must be at least %d characters long",
		minLen,
	)
}

// MaxLength returns true and attaches an error to v if the string has more than maxLen
// Unicode code points.
func (v *Validator) MaxLength[T ~string](field string, value T, maxLen int) bool {
	// A value within the cap formats no message, so a valid write allocates nothing.
	if utf8.RuneCountInString(string(value)) <= maxLen {
		return len(v.errs) > 0
	}
	return v.Ternaryf(field, true, "must be at most %d characters long", maxLen)
}

// MinBytes returns true and attaches an error to v if value holds fewer than minLen
// bytes.
func (v *Validator) MinBytes[T ~[]byte](field string, value T, minLen int) bool {
	return v.Ternaryf(
		field,
		len(value) < minLen,
		"must be at least %d bytes long",
		minLen,
	)
}

// MaxBytes returns true and attaches an error to v if the UTF-8 encoding of the string
// holds more than maxLen bytes.
func (v *Validator) MaxBytes[T ~string](field string, value T, maxLen int) bool {
	return v.Ternaryf(
		field,
		len(value) > maxLen,
		"must be at most %d bytes long",
		maxLen,
	)
}

// Unique attaches an error to v at field.i.key for each item i of the n items whose key
// an earlier item holds, and returns true if it attached any. keyOf returns the key of
// item i, which must be comparable.
func (v *Validator) Unique(field, key string, n int, keyOf func(i int) any) bool {
	seen := make(set.Set[any], n)
	for i := range n {
		k := keyOf(i)
		if seen.Contains(k) {
			v.errs = append(v.errs, PathedError(
				ruleError{errors.New("must be unique")},
				field,
				strconv.Itoa(i),
				key,
			))
			continue
		}
		seen.Add(k)
	}
	return len(v.errs) > 0
}

// Increasing attaches an error to v at field.i.key, or at field.i when key is empty,
// for each item i after the first of the n items that does not strictly increase on
// item i-1, and returns true if it attached any. increases(i) reports whether item i
// increases on item i-1.
func (v *Validator) Increasing(
	field, key string, n int, increases func(i int) bool,
) bool {
	attached := false
	for i := 1; i < n; i++ {
		if increases(i) {
			continue
		}
		path := []string{field, strconv.Itoa(i)}
		if key != "" {
			path = append(path, key)
		}
		v.errs = append(v.errs, PathedError(
			ruleError{errors.New("must be greater than the item before it")},
			path...,
		))
		attached = true
	}
	return attached
}

// MaxSamplesPerRead returns true and attaches msg to v at field if one read holds more
// than limit samples. A read holds floor(sampleRate / streamRate) samples of each of
// the n items that counted reports, or of one item when none counts. A nil counted
// counts every item. It attaches nothing while streamRate is not positive.
func (v *Validator) MaxSamplesPerRead(
	field string,
	sampleRate, streamRate float64,
	n int,
	counted func(i int) bool,
	limit int64,
	msg string,
) bool {
	if streamRate <= 0 {
		return false
	}
	items := 0
	for i := range n {
		if counted == nil || counted(i) {
			items++
		}
	}
	samples := stdmath.Floor(sampleRate/streamRate) * float64(max(items, 1))
	return v.Ternary(field, !(samples <= float64(limit)), msg)
}

// MultipleOf returns true and attaches an error to v if the integer value is not a
// whole multiple of step. step must be positive.
func (v *Validator) MultipleOf[T types.Integer](field string, value, step T) bool {
	return v.Ternaryf(field, value%step != 0, "must be a multiple of %v", step)
}
