// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package plugin provides the interface and types for Oracle code generation plugins.
package plugin

import (
	"bytes"
	"text/template"

	"github.com/samber/lo"
	"github.com/synnaxlabs/oracle/domain/omit"
	"github.com/synnaxlabs/oracle/paths"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/oracle/versions"
)

// Plugin is the interface that code generators must implement.
type Plugin interface {
	Name() string
	Domains() []string
	Requires() []string
	Generate(req *Request) (*Response, error)
}

// Request contains all data needed for code generation.
type Request struct {
	// Resolutions holds the resolved type table from Oracle schema files.
	Resolutions *resolution.Table
	// RepoRoot is the absolute path to the repository root directory.
	RepoRoot string
	// Versions resolves the explicitly managed version chains under
	// schemas/<domain>/versions/. Nil when the repository declares none.
	Versions *versions.Resolver
}

// OmitFields returns a copy of r whose struct types drop the fields carrying a
// field-level omit in any of langs.
func (r *Request) OmitFields(langs ...string) *Request {
	stripped := *r
	stripped.Resolutions = omit.Fields(r.Resolutions, langs...)
	return &stripped
}

// ValidateOutputPath validates that the output path is within the repository.
func (r *Request) ValidateOutputPath(path string) error {
	return paths.ValidateOutput(path, r.RepoRoot)
}

// Response contains the generated files from a plugin.
type Response struct {
	// Files holds the list of generated files.
	Files []File
	// Deletions holds repo-relative paths of files to remove: previously generated
	// files the plugin no longer produces for the current schema.
	Deletions []string
}

// File represents a single generated file.
type File struct {
	// Path is the output file path relative to the repository root.
	Path string
	// Content is the generated file content.
	Content []byte
}

// Render executes t with data and returns the output, the content of a generated file.
func Render(t *template.Template, data any) ([]byte, error) {
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Registry holds registered plugins.
type Registry struct{ plugins map[string]Plugin }

// NewRegistry creates a new empty plugin registry.
func NewRegistry() *Registry {
	return &Registry{plugins: make(map[string]Plugin)}
}

// Register adds a plugin to the registry. Returns an error if a plugin with the same
// name is already registered.
func (r *Registry) Register(p Plugin) error {
	name := p.Name()
	if _, exists := r.plugins[name]; exists {
		return &duplicatePluginError{Name: name}
	}
	r.plugins[name] = p
	return nil
}

// Get retrieves a plugin by name, or nil if not found.
func (r *Registry) Get(name string) Plugin { return r.plugins[name] }

// All returns all registered plugins.
func (r *Registry) All() []Plugin {
	return lo.MapToSlice(r.plugins, func(_ string, p Plugin) Plugin { return p })
}

type duplicatePluginError struct {
	// Name is the duplicate plugin name.
	Name string
}

func (e *duplicatePluginError) Error() string { return "duplicate plugin: " + e.Name }
