// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package v4 holds the frozen version 4 format of a stored Arc and the migrations that
// lift stored Arcs to it.
package v4

import (
	"strings"

	graph "github.com/synnaxlabs/arc/graph/versions/v1"
	"github.com/synnaxlabs/synnax/pkg/service/imex"
)

// fileTypePrefix precedes the Arc's type in the type header of its file.
const fileTypePrefix = "arc-"

// FileType returns the type header of a file that holds an Arc of type t.
func FileType(t Type) string { return fileTypePrefix + string(t) }

// TypeFromFileType returns the Arc type a file's type header names. ok is false for a
// header that names no Arc type, such as the "arc" header of files before v4.
func TypeFromFileType(header string) (t Type, ok bool) {
	name, ok := strings.CutPrefix(header, fileTypePrefix)
	if !ok || !Type(name).IsValid() {
		return "", false
	}
	return Type(name), true
}

// FileBody is the Arc's portable body. The text is the materialized source rather than
// the operation log that reconstructs it, and the derived program is left off for the
// importer to recompile.
type FileBody struct {
	// Name is the name of the Arc.
	Name string `json:"name"`
	// Type is the file's type header.
	Type string `json:"type"`
	// Source is the text or the graph.
	Source exportSource `json:"source"`
}

// exportSource is an Arc's source as a file carries it: the text as raw source, or the
// graph.
type exportSource struct {
	Mode  Mode         `json:"mode"`
	Graph *graph.Graph `json:"graph,omitempty"`
	Text  *exportText  `json:"text,omitempty"`
}

// exportText is an Arc's text as a file carries it. Raw is the field Import reads, and
// the writer seeds a fresh operation log from it.
type exportText struct {
	Raw string `json:"raw"`
}

var _ imex.BodyExporter = Arc{}

// ExportBody implements imex.BodyExporter.
func (a Arc) ExportBody() any { return a.FileBody() }

// FileBody returns the body of the file that holds a.
func (a Arc) FileBody() FileBody {
	b := a.Base()
	src := exportSource{Mode: b.Source.Mode()}
	switch v := b.Source.Variant.(type) {
	case TextSource:
		src.Text = &exportText{Raw: v.Text.Materialize().Raw}
	case GraphSource:
		src.Graph = &v.Graph
	}
	return FileBody{Name: b.Name, Type: FileType(a.Type()), Source: src}
}
