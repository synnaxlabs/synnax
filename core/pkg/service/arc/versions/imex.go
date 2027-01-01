// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package versions

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"uuid"

	"github.com/synnaxlabs/synnax/pkg/service/arc/versions/legacy"
	v3 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v3"
	v4 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v4"
	v5 "github.com/synnaxlabs/synnax/pkg/service/arc/versions/v5"
	channel "github.com/synnaxlabs/synnax/pkg/service/channel/versions/v3"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
	"github.com/synnaxlabs/x/encoding/msgpack"
)

// PathVersion is the first version of an Arc file whose text reads a channel in a
// folder by its path. In an older file, a bare name reads a channel in any folder.
const PathVersion = v5.Version

// FileType returns the type header of a file that holds an Arc of type t.
func FileType(t Type) string { return v4.FileType(t) }

// DefinitionOf returns the name of the generated schema of the Arc in a file whose type
// header is fileType. It is "" for a header that no export writes.
func DefinitionOf(fileType string) string {
	t, ok := v4.TypeFromFileType(fileType)
	if !ok {
		return ""
	}
	return Definition + "." + string(t)
}

// DecodeImExEnvelope materializes env's body as a current-version Arc, keyless and
// named after the envelope. An unknown version is a path-scoped validation error.
func DecodeImExEnvelope(
	ctx context.Context,
	env imex.Envelope,
) (Arc, error) {
	var (
		a   Arc
		err error
	)
	if env.Version > legacy.LastVersion {
		var typed imex.Envelope
		if typed, err = withVariantType(env); err == nil {
			a, err = autoDecodeEnvelope(ctx, typed)
		}
	} else {
		var doc legacy.Document
		if doc, err = decodeConsole(ctx, env); err == nil {
			a, err = liftFirst(
				ctx,
				v3.Arc{Mode: v3.Mode(doc.Mode), Graph: doc.Graph, Text: doc.Text},
			)
		}
	}
	if err != nil {
		return Arc{}, err
	}
	// A file written before Arc reserved the word struct can use it as a name.
	if env.Version < v5.Version {
		a = v5.HoldStructs(a)
	}
	a = RewriteText(a)
	// An older file can break a line anywhere. In a newer file, a line end has a
	// meaning that this rewrite would lose.
	if env.Version < v5.Version {
		a = v5.LineArc(a)
	}
	b := a.Base()
	// Importing always materializes a new resource, so any key on the wire is dropped
	// and the importer mints a fresh one.
	b.Key = uuid.Nil()
	// The header is the resolved name: the body's name when present, or the file-name
	// fallback the imex service applies. Console-era decodes drop it, so it is stamped
	// here for every path.
	b.Name = env.Name
	a.SetBase(b)
	return a, nil
}

// RewriteText returns a with its text and its function bodies in the form of the
// current language, as DecodeImExEnvelope returns them for a file at Latest.
func RewriteText(a Arc) Arc {
	// Before the paren rule, a space could stand before a paren.
	a = v5.TouchArc(a)
	// Before a variable declared a body, a top-level body had a name.
	a = v5.BodyVariableArc(a)
	// Before the rule, a variable could stand below another line.
	return v5.HoistArc(a)
}

// DecodeUnits returns the units that the file env names. A file from an older version
// names none.
func DecodeUnits(env imex.Envelope) ([]channel.FileUnit, error) {
	if env.Version <= legacy.LastVersion {
		return nil, nil
	}
	file, err := env.Decode[v5.FileUnits]()
	return file.Units, err
}

// withVariantType replaces the file type in env's body with the Arc type it names, or
// with automation when it names none, and removes the units, which DecodeUnits reads.
func withVariantType(env imex.Envelope) (imex.Envelope, error) {
	t, ok := v4.TypeFromFileType(env.Type)
	if !ok {
		t = TypeAutomation
	}
	body, err := env.Decode[map[string]jsontext.Value]()
	if err != nil {
		return imex.Envelope{}, err
	}
	delete(body, "units")
	if body["type"], err = json.Marshal(t); err != nil {
		return imex.Envelope{}, err
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return imex.Envelope{}, err
	}
	var typed imex.Envelope
	if err := imex.Codec.Decode(raw, &typed); err != nil {
		return imex.Envelope{}, err
	}
	typed.Type = env.Type
	return typed, nil
}

func decodeConsole(ctx context.Context, env imex.Envelope) (legacy.Document, error) {
	body, err := env.Decode[msgpack.EncodedJSON]()
	if err != nil {
		return legacy.Document{}, err
	}
	if err := imex.RequireFields(body, "an Arc", "graph"); err != nil {
		return legacy.Document{}, err
	}
	if !isConsoleState(body) {
		// The export taken from an Arc that was not open: the typed Arc the Console
		// retrieved from the Core, spread into the file.
		e, err := env.Decode[legacy.Export]()
		if err != nil {
			return legacy.Document{}, err
		}
		return legacy.MigrateExport(ctx, e)
	}
	// "0.0.0".."2.0.0" Console states embed the graph inline. Nothing newer exists: the
	// shipped Console never wrote a later state format.
	return legacy.MigrateData(body)
}

// isConsoleState reports whether body is a Console editor state rather than a typed Arc
// from the Core. Every released Console state carries graph.props; neither server
// payload does. The version header cannot decide it: Arcs stored before 0.54 carried a
// "0.0.0" version, so their exports look version-stamped too.
func isConsoleState(body msgpack.EncodedJSON) bool {
	g, ok := body["graph"].(map[string]any)
	if !ok {
		return false
	}
	_, ok = g["props"]
	return ok
}
