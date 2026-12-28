// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package configs

import (
	"alamos"
	"errors"
)

type Config struct {
	// Name is the name of the thing.
	//
	// [REQUIRED]
	Name string
	// Size is the size of the thing.
	//
	// [OPTIONAL] - Defaults to 10.
	Size int
	// Instrumentation is used for logging.
	//
	// [OPTIONAL]
	alamos.Instrumentation
	Missing string // want "field Missing of config Config must end its doc comment with a blank // line and a \\[REQUIRED\\] or \\[OPTIONAL\\] line"
	// NoMarker has a doc comment but no marker.
	NoMarker string // want "field NoMarker of config Config must end"
	// NoBlank has a marker but no blank line before it.
	// [REQUIRED]
	NoBlank string // want "field NoBlank of config Config must end"
	// Wrapped has a marker line that wraps onto a second line.
	//
	// [OPTIONAL] - Defaults to a long value that does not fit on the line of the
	// marker.
	Wrapped string
	// MarkerFirst has its marker before the last paragraph of its comment.
	//
	// [OPTIONAL]
	//
	// More text.
	MarkerFirst string // want "field MarkerFirst of config Config must end"
	// MidMarker has a marker line in its last paragraph after other text.
	//
	// More text.
	// [OPTIONAL]
	MidMarker string // want "field MidMarker of config Config must end"
	// Embedded has no marker.
	*Embedded // want "field Embedded of config Config must end"
	// A, B share a marker.
	//
	// [REQUIRED]
	A, B string
	// C has no marker.
	C, d string // want "field C of config Config must end"
	unexported string
	_          struct{}
}

type Embedded struct{}

func (c Config) Override(other Config) Config { return c }

func (c Config) Validate() error { return errors.New("invalid") }

type PointerConfig struct {
	Field string // want "field Field of config PointerConfig must end"
}

func (c *PointerConfig) Override(other PointerConfig) PointerConfig { return *c }

func (c *PointerConfig) Validate() error { return nil }

type GenericConfig[T any] struct {
	Value T // want "field Value of config GenericConfig must end"
}

func (c GenericConfig[T]) Override(other GenericConfig[T]) GenericConfig[T] { return c }

func (c GenericConfig[T]) Validate() error { return nil }

type NoValidate struct {
	Field string
}

func (c NoValidate) Override(other NoValidate) NoValidate { return c }

type OtherOverride struct {
	Field string
}

func (c OtherOverride) Override(other Config) OtherOverride { return c }

func (c OtherOverride) Validate() error { return nil }

type ValidateBool struct {
	Field string
}

func (c ValidateBool) Override(other ValidateBool) ValidateBool { return c }

func (c ValidateBool) Validate() bool { return true }

type Plain struct {
	Field string
}

type Alias = Config

type AliasStruct = struct {
	Field string
}

type Gen[T any] struct{}

type Gen2[T, U any] struct{}

type Gen3[T any] struct{}

type EmbedConfig struct {
	alamos.Instrumentation // want "field Instrumentation of config EmbedConfig must end"
	Gen[int]         // want "field Gen of config EmbedConfig must end"
	*Gen2[int, bool] // want "field Gen2 of config EmbedConfig must end"
	// Gen3 has a marker.
	//
	// [OPTIONAL]
	Gen3[string]
}

func (c EmbedConfig) Override(other EmbedConfig) EmbedConfig { return c }

func (c EmbedConfig) Validate() error { return nil }
