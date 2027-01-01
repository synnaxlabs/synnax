// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// Package imex generates the portable import/export machinery for any Oracle struct
// that declares the bare `@go imex` marker. Every versions/vK package gains a Version
// constant equal to K; the versions package root gains Latest, an autoDecodeEnvelope
// ladder that lifts server-era envelopes through the per-version Migrate<Type> steps,
// and liftFirst, which lifts the first exported shape through the same steps; the
// service package gains the Service.Export half of imex.ImportExporter, and
// Service.Lift, which brings a file of any version to the form that Export writes.
// Latest keeps the wire envelope version and the storage schema version a single
// sequence per resource, and the ladder extends itself on every version bump. Import
// stays hand-written: every resource parents and persists differently, and a decoder of
// shapes older than the first export builds the first exported shape and calls
// liftFirst, so a version bump never edits it. A resource whose file carries more than
// its record declares `@go imex hand` and gets all of this but Export and Lift, which
// it writes by hand. A resource whose record changes before it is encoded, such as a
// table that names the units of its numbers, declares `@go imex prepare`: Export calls
// prepareExport of its service. A type another resource exports declares
// `@go imex body` and gets an exported <Type>Ladder over body blobs instead of the
// envelope ladder, liftFirst, Export, and Lift. A field at any depth that declares
// `@go imex omit` stays in the Core: Export leaves it out, and a ladder names it in
// Omit.
package imex

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	"github.com/samber/lo"
	refdomain "github.com/synnaxlabs/oracle/domain/ref"
	"github.com/synnaxlabs/oracle/internal/casing"
	"github.com/synnaxlabs/oracle/plugin"
	"github.com/synnaxlabs/oracle/plugin/domain"
	"github.com/synnaxlabs/oracle/plugin/go/internal/naming"
	"github.com/synnaxlabs/oracle/plugin/go/internal/versioning"
	"github.com/synnaxlabs/oracle/plugin/gomod"
	"github.com/synnaxlabs/oracle/plugin/output"
	"github.com/synnaxlabs/oracle/plugin/resolver"
	"github.com/synnaxlabs/oracle/resolution"
	"github.com/synnaxlabs/oracle/versions"
	"github.com/synnaxlabs/x/errors"
	"github.com/synnaxlabs/x/set"
)

// Options configures the imex plugin output.
type Options struct {
	// FilenamePattern is the basename written for each output package.
	FilenamePattern string
	// RuntimeImportPath is the Go package supplying the Version type, Envelope, Ladder,
	// DecodeBlob, and NewErrUnsupportedVersion the generated files call. Its package
	// name must be imex — the templates qualify every call with that identifier.
	// Required.
	RuntimeImportPath string
	// ResourceImportPath is the Go package supplying the ID the generated Export takes.
	// Its package name must be resource. Required.
	ResourceImportPath string
}

// DefaultOptions returns the production defaults: imex.gen.go against the Core's imex
// service package.
func DefaultOptions() Options {
	return Options{
		FilenamePattern:    "imex.gen.go",
		RuntimeImportPath:  "github.com/synnaxlabs/synnax/pkg/service/imex",
		ResourceImportPath: "github.com/synnaxlabs/synnax/pkg/service/resource",
	}
}

// Plugin emits the generated imex version constants and Export methods.
type Plugin struct{ options Options }

// New constructs a Plugin with the given options.
func New(opts Options) *Plugin { return &Plugin{options: opts} }

func (*Plugin) Name() string       { return "go/imex" }
func (*Plugin) Domains() []string  { return []string{"go"} }
func (*Plugin) Requires() []string { return []string{"go/types"} }

// Generate emits imex machinery for every output package whose types declare @go imex:
// a Version constant in each versions/vK package the Core has exported, and Latest in
// the versions package root. A bare marker adds the autoDecodeEnvelope ladder,
// liftFirst, Service.Export, and Service.Lift; `@go imex prepare` adds a call of
// prepareExport to Service.Export; `@go imex hand` adds only the first two;
// `@go imex body` adds an exported <Type>Ladder per type instead. It deletes every imex
// file in a Go output package that this run does not emit, such as Version constants
// below the earliest exported version or all files of a type that dropped @go imex. It
// errors when a marked type has no version chain, when a bare marker shares its package
// with another marked type, when body types in one package come from different chains,
// when a version redeclares a type without its Migrate<Type> step, when an exported
// version's file marks no type @go imex, or when a version package does not parse.
//
// The emitted Export calls the service's NewRetrieve, MatchKeys, and Type, and parses
// id.Key as a UUID. The emitted Lift calls DecodeImExEnvelope of the versions package.
// A resource missing any of them, or keyed by something else, fails to compile.
func (p *Plugin) Generate(req *plugin.Request) (*plugin.Response, error) {
	// The templates qualify against these import paths; emitting without them
	// would produce files that do not compile.
	if p.options.RuntimeImportPath == "" {
		return nil, errors.New("go/imex requires Options.RuntimeImportPath")
	}
	if p.options.ResourceImportPath == "" {
		return nil, errors.New("go/imex requires Options.ResourceImportPath")
	}
	var (
		paths    []string
		packages = make(map[string][]target)
		targets  = refdomain.NewTargets(req.Resolutions)
	)
	for _, typ := range req.Resolutions.TypesWithDomain("go") {
		if !domain.HasExprFromType(typ, "go", "imex") {
			continue
		}
		outputPath := output.GetPath(typ, "go")
		if outputPath == "" {
			continue
		}
		t, err := newTarget(req, typ, targets)
		if err != nil {
			return nil, err
		}
		if prev := packages[outputPath]; len(prev) > 0 {
			if !prev[0].body || !t.body {
				return nil, errors.Newf(
					"duplicate @go imex declarations for %s: %s and %s",
					outputPath, prev[0].typ.QualifiedName, typ.QualifiedName,
				)
			}
			if prev[0].livePath != t.livePath {
				return nil, errors.Newf(
					"@go imex body types for %s span version chains %s and %s",
					outputPath, prev[0].livePath, t.livePath,
				)
			}
		} else {
			paths = append(paths, outputPath)
		}
		packages[outputPath] = append(packages[outputPath], t)
	}
	resp := &plugin.Response{}
	for _, outputPath := range paths {
		if err := p.generatePackage(
			req, resp, outputPath, packages[outputPath],
		); err != nil {
			return nil, err
		}
	}
	deletions, err := p.stale(req, resp.Files)
	if err != nil {
		return nil, err
	}
	resp.Deletions = deletions
	return resp, nil
}

// stale returns every path that could hold an imex file from an earlier run and holds
// none in this one.
func (p *Plugin) stale(req *plugin.Request, emitted []plugin.File) ([]string, error) {
	candidates := make(set.Set[string])
	for _, typ := range req.Resolutions.TypesWithDomain("go") {
		root := output.GetPath(typ, "go")
		if root == "" {
			continue
		}
		candidates.Add(path.Clean(root), path.Join(root, "versions"))
		versions, err := versioning.VersionDirs(req.RepoRoot, root)
		if err != nil {
			return nil, err
		}
		for _, k := range versions {
			candidates.Add(path.Clean(versioning.VersionedPath(root, k)))
		}
	}
	for _, f := range emitted {
		candidates.Remove(path.Dir(f.Path))
	}
	paths := slices.Sorted(maps.Keys(candidates))
	for i, dir := range paths {
		paths[i] = dir + "/" + p.options.FilenamePattern
	}
	return paths, nil
}

// target is one type that declares @go imex.
type target struct {
	typ    resolution.Type
	goName string
	// body is true for `@go imex body`: another resource exports the type.
	body bool
	// hand is true for `@go imex hand`: the service writes Export by hand.
	hand bool
	// prepare is true for `@go imex prepare`: Export calls prepareExport of the
	// service.
	prepare  bool
	livePath string
	current  int
	floor    int
	// exported holds the versions the Core has exported the type at, oldest first.
	exported []int
	// steps holds the exported versions whose package declares Migrate<Type>.
	steps set.Set[int]
	// decodes holds the steps that `@go migrate decodes` marks, which take the decode
	// options of an import.
	decodes set.Set[int]
	// omit holds the path of every field that an exported file leaves out.
	omit []string
	// links holds every field that an exported file keeps and that names a record.
	links []link
}

func newTarget(
	req *plugin.Request,
	typ resolution.Type,
	targets refdomain.Targets,
) (target, error) {
	livePath := strings.TrimSuffix(typ.FilePath, ".oracle")
	current, err := currentVersion(req, typ, livePath)
	if err != nil {
		return target{}, err
	}
	floor, err := firstImexVersion(req, livePath, typ.Name, current)
	if err != nil {
		return target{}, err
	}
	exported := exportedVersions(req, livePath, floor, current)
	steps, err := migrateSteps(req, typ, livePath, exported)
	if err != nil {
		return target{}, err
	}
	decodes, err := decodingSteps(req, typ, livePath, steps)
	if err != nil {
		return target{}, err
	}
	marker := domain.GetStringFromType(typ, "go", "imex")
	found, err := pathsOf(typ, req.Resolutions, targets)
	if err != nil {
		return target{}, err
	}
	omit, links := found.omit, found.links
	if marker == handMarker && len(omit) > 0 {
		return target{}, errors.Newf(
			"%s: @go imex omit at %s has no effect, since its Export is hand-written",
			typ.QualifiedName, omit[0],
		)
	}
	if marker != bodyMarker {
		places := referenceNames(typ, req.Resolutions)
		omit = lo.Uniq(append(places, omit...))
		links = slices.DeleteFunc(links, func(l link) bool {
			name, _, _ := strings.Cut(l.Path, ".")
			return slices.Contains(places, name)
		})
	}
	return target{
		typ:      typ,
		goName:   naming.GetGoName(typ),
		omit:     omit,
		links:    links,
		body:     marker == bodyMarker,
		hand:     marker == handMarker,
		prepare:  marker == prepareMarker,
		livePath: livePath,
		current:  current,
		floor:    floor,
		exported: exported,
		steps:    steps,
		decodes:  decodes,
	}, nil
}

// currentVersion returns the current version in the chain of livePath, the schema that
// declares typ. It returns an error when that schema has no chain or its chain ended.
func currentVersion(
	req *plugin.Request,
	typ resolution.Type,
	livePath string,
) (int, error) {
	var chains map[string]versions.Chain
	if req.Versions != nil {
		chains = req.Versions.Chains()
	}
	chain, ok := chains[livePath]
	if !ok {
		return 0, errors.Newf(
			"%s declares @go imex without a version chain", typ.QualifiedName,
		)
	}
	if ended, err := req.Versions.Ended(livePath); err != nil {
		return 0, err
	} else if ended {
		return 0, errors.Newf(
			"%s declares @go imex, but its version chain ended", typ.QualifiedName,
		)
	}
	return chain.Current(), nil
}

// decodingSteps returns the steps whose version declares typ with
// `@go migrate decodes`.
func decodingSteps(
	req *plugin.Request,
	typ resolution.Type,
	livePath string,
	steps set.Set[int],
) (set.Set[int], error) {
	decodes := make(set.Set[int])
	for k := range steps {
		surf, err := req.Versions.Surface(livePath, k)
		if err != nil {
			return nil, err
		}
		def, ok := surf[typ.Name]
		if ok && def.Version == k &&
			domain.GetStringFromType(def.Type, "go", "migrate") == decodesMarker {
			decodes.Add(k)
		}
	}
	return decodes, nil
}

// referenceNames returns the wire name of every field of typ that holds a Gorp
// reference to where the record sits, such as its group. An exported file keeps a
// reference of kind use, such as a channel. For a union, these are the fields of its
// variants.
func referenceNames(typ resolution.Type, table *resolution.Table) []string {
	var fields []resolution.Field
	if form, ok := typ.Form.(resolution.UnionForm); ok {
		for _, v := range form.Variants {
			for _, of := range resolver.VariantFields(form, v, "go", table) {
				fields = append(fields, of.Field)
			}
		}
	} else {
		fields = resolution.UnifiedFields(typ, table)
	}
	var (
		names []string
		seen  = make(set.Set[string])
	)
	for _, f := range fields {
		name := casing.FieldSnake(f.Name)
		used := domain.GetStringFromField(f, "ref", "kind") == "use"
		if refdomain.Declares(f) && !used && !seen.Contains(name) {
			seen.Add(name)
			names = append(names, name)
		}
	}
	return names
}

const (
	// bodyMarker is the @go imex argument that marks a type another resource exports.
	bodyMarker = "body"
	// handMarker is the @go imex argument that marks a type whose Export is
	// hand-written.
	handMarker = "hand"
	// prepareMarker is the @go imex argument that marks a type whose service changes
	// the record before Export encodes it.
	prepareMarker = "prepare"
	// decodesMarker is the @go migrate argument of a version whose step decodes an
	// opaque payload, so the ladder passes it the decode options of an import.
	decodesMarker = "decodes"
)

func (p *Plugin) generatePackage(
	req *plugin.Request,
	resp *plugin.Response,
	outputPath string,
	targets []target,
) error {
	exported := make(set.Set[int])
	for _, t := range targets {
		exported.Add(t.exported...)
	}
	versionNums := slices.Sorted(maps.Keys(exported))
	for _, k := range versionNums {
		if err := p.generateVersion(
			req,
			resp,
			outputPath,
			targets[0].livePath,
			k,
		); err != nil {
			return err
		}
	}
	imports := make([]string, 0, len(versionNums))
	for _, k := range versionNums {
		imports = append(imports, gomod.ResolveImportPath(
			versioning.VersionedPath(outputPath, k),
			req.RepoRoot,
			gomod.DefaultModulePrefix,
		))
	}
	var (
		buf bytes.Buffer
		err error
	)
	if targets[0].body {
		err = p.executeBody(&buf, targets, imports)
	} else {
		err = p.executeChain(&buf, targets[0], imports)
	}
	if err != nil {
		return err
	}
	resp.Files = append(resp.Files, plugin.File{
		Path:    outputPath + "/versions/" + p.options.FilenamePattern,
		Content: buf.Bytes(),
	})
	if targets[0].body || targets[0].hand {
		return nil
	}
	return p.generateExport(req, resp, outputPath, targets[0])
}

// generateVersion adds the file of version k of the chain at livePath to resp.
func (p *Plugin) generateVersion(
	req *plugin.Request,
	resp *plugin.Response,
	outputPath, livePath string,
	k int,
) error {
	dir := versioning.VersionedPath(outputPath, k)
	subject, err := versionSubject(req, livePath, k)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := versionTemplate.Execute(&buf, &versionData{
		Package: naming.DerivePackageName(dir),
		Subject: subject,
		Version: k,
		Runtime: p.options.RuntimeImportPath,
	}); err != nil {
		return err
	}
	resp.Files = append(resp.Files, plugin.File{
		Path:    dir + "/" + p.options.FilenamePattern,
		Content: buf.Bytes(),
	})
	return nil
}

// generateExport adds the file that exports the type of t to resp.
func (p *Plugin) generateExport(
	req *plugin.Request,
	resp *plugin.Response,
	outputPath string,
	t target,
) error {
	name, err := exportedName(t.typ, req.Resolutions)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := exportTemplate.Execute(&buf, &exportData{
		Package: naming.DerivePackageName(outputPath),
		Type:    t.goName,
		Name:    name,
		Versions: gomod.ResolveImportPath(
			outputPath+"/versions", req.RepoRoot, gomod.DefaultModulePrefix,
		),
		Gorp: gomod.ResolveImportPath(
			"gorp",
			req.RepoRoot,
			gomod.DefaultModulePrefix,
		),
		Runtime:  p.options.RuntimeImportPath,
		Resource: p.options.ResourceImportPath,
		Omit:     t.omit,
		Prepare:  t.prepare,
	}); err != nil {
		return err
	}
	resp.Files = append(resp.Files, plugin.File{
		Path:    outputPath + "/" + p.options.FilenamePattern,
		Content: buf.Bytes(),
	})
	return nil
}

// versionSubject names the @go imex shapes in version k of the chain at livePath. It
// reads only k's version file, so a later version or a live change leaves vK unchanged.
func versionSubject(
	req *plugin.Request,
	livePath string,
	k int,
) (string, error) {
	surf, err := req.Versions.Surface(livePath, k)
	if err != nil {
		return "", err
	}
	var names []string
	for _, def := range surf {
		if domain.HasExprFromType(def.Type, "go", "imex") {
			names = append(names, naming.GetGoName(def.Type))
		}
	}
	switch len(names) {
	case 0:
		return "", errors.Newf(
			"version %d of %s exports no @go imex type", k, livePath,
		)
	case 1:
		return "the " + names[0] + " shape", nil
	}
	return "the shapes", nil
}

func (p *Plugin) executeChain(buf *bytes.Buffer, t target, imports []string) error {
	return chainTemplate.Execute(buf, &chainData{
		Type:       t.goName,
		CurrentPkg: versioning.Dir(t.current),
		Arms:       chainArms(t, envelopeDecode, "env.DecodeOptions()..."),
		First:      firstLift(t),
		Links:      t.links,
		Imports:    imports,
		Runtime:    p.options.RuntimeImportPath,
	})
}

func (p *Plugin) executeBody(
	buf *bytes.Buffer,
	targets []target,
	imports []string,
) error {
	data := &bodyData{
		CurrentPkg: versioning.Dir(targets[0].current),
		Imports:    imports,
		Runtime:    p.options.RuntimeImportPath,
	}
	for _, t := range targets {
		data.Ladders = append(data.Ladders, ladderData{
			Type:     t.goName,
			Name:     t.typ.QualifiedName,
			FirstPkg: versioning.Dir(t.floor),
			Omit:     t.omit,
			Links:    t.links,
			Arms:     chainArms(t, blobDecode(t.typ.QualifiedName), "opts..."),
		})
	}
	return bodyTemplate.Execute(buf, data)
}

// exportedName returns the selector that reads the name of an exported typ held in v.
// A union reads it through the Base accessor of the one base its variants share.
func exportedName(typ resolution.Type, table *resolution.Table) (string, error) {
	form, ok := typ.Form.(resolution.UnionForm)
	if !ok {
		return "v.Name", nil
	}
	if _, ok := resolver.SharedBase(form, "go", table); !ok {
		return "", errors.Newf(
			"%s: an exported union needs one base that every variant inherits",
			typ.QualifiedName,
		)
	}
	return "v.Base().Name", nil
}

type exportData struct {
	Package string
	Type    string
	// Name is the selector that reads the exported entry's name.
	Name     string
	Versions string
	Gorp     string
	Runtime  string
	Resource string
	Omit     []string
	// Prepare is true when Export calls prepareExport.
	Prepare bool
}

var exportTemplate = template.Must(
	template.New("go-imex-export").Parse(`// Code generated by oracle. DO NOT EDIT.

package {{.Package}}

import (
	"context"
	"uuid"

	"{{.Gorp}}"
	"{{.Runtime}}"
	"{{.Resource}}"
	"{{.Versions}}"
)

// Export retrieves the {{.Type}} identified by id from snap and serializes it, stamping
// versions.Latest. It returns query.ErrNotFound if no {{.Type}} has id.Key.
func (s *Service) Export(
	ctx context.Context,
	snap gorp.Snapshot,
	id resource.ID,
) (imex.Envelope, error) {
	key, err := uuid.Parse(id.Key)
	if err != nil {
		return imex.Envelope{}, err
	}
	var v {{.Type}}
	if err = s.NewRetrieve().
		Where(MatchKeys(key)).
		Entry(&v).
		Exec(ctx, snap); err != nil {
		return imex.Envelope{}, err
	}
{{- if .Prepare}}
	if err = s.prepareExport(ctx, snap, &v); err != nil {
		return imex.Envelope{}, err
	}
{{- end}}
	return s.envelopeOf(v)
}

// Lift returns env, a file of any version, as Export writes it today. It reads no
// stored data.
func (s *Service) Lift(
	ctx context.Context,
	env imex.Envelope,
) (imex.Envelope, error) {
	v, err := versions.DecodeImExEnvelope(ctx, env)
	if err != nil {
		return imex.Envelope{}, err
	}
	return s.envelopeOf(v)
}

func (s *Service) envelopeOf(v {{.Type}}) (imex.Envelope, error) {
	env := imex.Envelope{
		Version: versions.Latest, Type: string(s.Type()), Name: {{.Name}},
	}
	if err := env.Encode(v{{range .Omit}}, {{printf "%q" .}}{{end}}); err != nil {
		return imex.Envelope{}, err
	}
	return env, nil
}
`),
)

type versionData struct {
	Package string
	// Subject names the shapes the package defines, e.g. "the Log shape".
	Subject string
	Version int
	Runtime string
}

var versionTemplate = template.Must(
	template.New("go-imex-version").Parse(`// Code generated by oracle. DO NOT EDIT.

package {{.Package}}

import "{{.Runtime}}"

// Version is the portable schema version of {{.Subject}} this package defines.
const Version imex.Version = {{.Version}}
`),
)

// firstImexVersion returns the earliest version at which the type  carried the @go imex
// marker, walking the resource's version chain newest-first. The walk ends at the first
// version whose file drops the marker or omits the type; marker history is contiguous.
// Versions below the floor predate Core export.
func firstImexVersion(
	req *plugin.Request,
	livePath, name string,
	current int,
) (int, error) {
	floor := current
	if req.Versions == nil {
		return floor, nil
	}
	chain, ok := req.Versions.Chains()[livePath]
	if !ok {
		return floor, nil
	}
	for _, k := range slices.Backward(chain.Numbers) {
		if k >= current {
			continue
		}
		surf, err := req.Versions.Surface(livePath, k)
		if err != nil {
			return 0, err
		}
		def, member := surf[name]
		if !member || !domain.HasExprFromType(def.Type, "go", "imex") {
			break
		}
		floor = k
	}
	return floor, nil
}

// exportedVersions returns the chain's declared versions in [floor, current]: the
// versions the Core has exported. Falls back to the bare current version when the
// resource has no chain.
func exportedVersions(req *plugin.Request, livePath string, floor, current int) []int {
	if req.Versions == nil {
		return []int{current}
	}
	chain, ok := req.Versions.Chains()[livePath]
	if !ok {
		return []int{current}
	}
	out := make([]int, 0, len(chain.Numbers))
	for _, k := range chain.Numbers {
		if k >= floor && k <= current {
			out = append(out, k)
		}
	}
	if len(out) == 0 {
		return []int{current}
	}
	return out
}

// decodeExpr returns the expression that decodes the stamped body as pkg.goName.
type decodeExpr func(pkg, goName string) string

// envelopeDecode decodes a resource's envelope.
func envelopeDecode(pkg, goName string) string {
	return fmt.Sprintf("env.Decode[%s.%s]()", pkg, goName)
}

// blobDecode decodes a body blob, naming it name in errors.
func blobDecode(name string) decodeExpr {
	return func(pkg, goName string) string {
		return fmt.Sprintf(
			"imex.DecodeBlob[%s.%s](data, %q, version, opts...)",
			pkg,
			goName,
			name,
		)
	}
}

// chainArms builds one ladder arm per exported version of t below current: each decodes
// the stamped vK shape and lifts it through every later bump's Migrate<Type> step, with
// opts passed to each decoding step. Alias-only bumps pass the value through unchanged.
func chainArms(t target, decode decodeExpr, opts string) []chainArm {
	nums, goName := t.exported, t.goName
	arms := make([]chainArm, 0, len(nums)-1)
	for i, k := range nums[:len(nums)-1] {
		var b strings.Builder
		cur := fmt.Sprintf("t%d", k)
		fmt.Fprintf(&b, "\t\t%s, err := %s\n", cur, decode(versioning.Dir(k), goName))
		fmt.Fprintf(&b, "\t\tif err != nil {\n\t\t\treturn %s{}, err\n\t\t}\n", goName)
		cur = writeSteps(&b, t, i, cur, "\t\t", opts)
		fmt.Fprintf(&b, "\t\treturn %s, nil", cur)
		arms = append(arms, chainArm{Pkg: versioning.Dir(k), Body: b.String()})
	}
	return arms
}

// firstLift builds liftFirst, which lifts the first exported shape through every later
// bump's Migrate<Type> step. It takes the decode options when a step decodes.
func firstLift(t target) liftData {
	var b strings.Builder
	in := fmt.Sprintf("t%d", t.floor)
	out := writeSteps(&b, t, 0, in, "\t", "opts...")
	fmt.Fprintf(&b, "\treturn %s, nil", out)
	param := fmt.Sprintf("%s %s.%s", in, versioning.Dir(t.floor), t.goName)
	decodes := len(t.decodes) > 0
	if decodes {
		param += ", opts ...json.Options"
	}
	return liftData{Param: param, Body: b.String(), Decodes: decodes}
}

// writeSteps writes, at indent, the Migrate<Type> calls that lift cur, the value at
// t.exported[i], to the current shape, with opts passed to each decoding step. It
// returns the variable holding the result.
func writeSteps(b *strings.Builder, t target, i int, cur, indent, opts string) string {
	for _, j := range t.exported[i+1:] {
		if !t.steps.Contains(j) {
			continue
		}
		next, args := fmt.Sprintf("t%d", j), cur
		if t.decodes.Contains(j) {
			args += ", " + opts
		}
		fmt.Fprintf(
			b, "%s%s, err := %s.Migrate%s(ctx, %s)\n",
			indent, next, versioning.Dir(j), t.goName, args,
		)
		fmt.Fprintf(
			b, "%sif err != nil {\n%s\treturn %s{}, err\n%s}\n",
			indent, indent, t.goName, indent,
		)
		cur = next
	}
	return cur
}

// migrateSteps returns the versions in exported, above the first, whose package
// declares Migrate<Type>. It errors when a version redeclares typ without that step,
// since the ladder would pass the old shape through unchanged. A version that only
// aliases typ keeps its shape and needs no step.
func migrateSteps(
	req *plugin.Request,
	typ resolution.Type,
	livePath string,
	exported []int,
) (set.Set[int], error) {
	var (
		goName     = naming.GetGoName(typ)
		outputPath = output.GetPath(typ, "go")
		steps      = make(set.Set[int])
	)
	for _, k := range exported[1:] {
		dir := versioning.VersionedPath(outputPath, k)
		hasStep, err := migrateStepExists(filepath.Join(req.RepoRoot, dir), goName)
		if err != nil {
			return nil, err
		}
		if hasStep {
			steps.Add(k)
			continue
		}
		surf, err := req.Versions.Surface(livePath, k)
		if err != nil {
			return nil, err
		}
		if def, ok := surf[typ.Name]; ok && def.Version == k {
			return nil, errors.Newf(
				"%s redeclares %s without the Migrate%s step its import ladder needs",
				dir, typ.QualifiedName, goName,
			)
		}
	}
	return steps, nil
}

// migrateStepExists reports whether the version package at dir declares the scaffolded
// per-bump lift Migrate<goName>. An unparsable file is an error: treating it as
// having no step would silently drop that bump from the ladder, so an envelope stamped
// below it would lift to the current shape without ever running the migration.
func migrateStepExists(dir, goName string) (bool, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	name := "Migrate" + goName
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") ||
			strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		file := filepath.Join(dir, e.Name())
		f, err := parser.ParseFile(fset, file, nil, parser.SkipObjectResolution)
		if err != nil {
			return false, errors.Wrapf(err, "parse %s", file)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil &&
				fn.Name.Name == name {
				return true, nil
			}
		}
	}
	return false, nil
}

type chainArm struct {
	Pkg  string
	Body string
}

type liftData struct {
	Param string
	Body  string
	// Decodes is true when liftFirst takes the decode options.
	Decodes bool
}

type chainData struct {
	Type       string
	CurrentPkg string
	Imports    []string
	Arms       []chainArm
	First      liftData
	Links      []link
	Runtime    string
}

// linksTemplate writes the elements of a []imex.Link literal.
const linksTemplate = `{{define "links"}}
{{- range .}}
{{- if .Union}}
	{
		Path:     {{printf "%q" .Path}},
		Type:     {{printf "%q" .Type}},
		Union:    {{printf "%q" .Union}},
		Variants: {{printf "%#v" .Variants}},
	},
{{- else}}
	{Path: {{printf "%q" .Path}}, Type: {{printf "%q" .Type}}},
{{- end}}
{{- end}}
{{- end}}`

var chainTemplate = template.Must(
	template.New("go-imex-chain").
		Parse(linksTemplate + `// Code generated by oracle. DO NOT EDIT.

package versions

import (
	"context"
{{- if .First.Decodes}}
	"encoding/json/v2"
{{- end}}

	"{{.Runtime}}"
{{- range .Imports}}
	"{{.}}"
{{- end}}
)

// Latest is the portable schema version stamped on exported {{.Type}} envelopes and the
// highest version import accepts. It equals the resource's current schema version.
const Latest = {{.CurrentPkg}}.Version

// Links are the fields of an exported {{.Type}} that name other records.
var Links = []imex.Link{
{{- template "links" .Links}}
}

// autoDecodeEnvelope decodes a server-exported envelope as its version's {{.Type}}
// shape and lifts it through the per-version migration chain to the current shape. A
// version the ladder does not cover is rejected with a path-scoped validation error.
func autoDecodeEnvelope(ctx context.Context, env imex.Envelope) ({{.Type}}, error) {
	switch env.Version {
{{- range .Arms}}
	case {{.Pkg}}.Version:
{{.Body}}
{{- end}}
	case {{.CurrentPkg}}.Version:
		return env.Decode[{{.Type}}]()
	}
	return {{.Type}}{}, imex.NewErrUnsupportedVersion(env.Type, env.Version, Latest)
}

// liftFirst lifts the first exported {{.Type}} shape to the current shape. A decoder
// of an older shape builds the first exported shape and enters the ladder here.
func liftFirst(ctx context.Context, {{.First.Param}}) ({{.Type}}, error) {
{{.First.Body}}
}
`),
)

type ladderData struct {
	Type     string
	Name     string
	FirstPkg string
	Omit     []string
	Links    []link
	Arms     []chainArm
}

type bodyData struct {
	CurrentPkg string
	Imports    []string
	Ladders    []ladderData
	Runtime    string
}

var bodyTemplate = template.Must(
	template.New("go-imex-body").
		Parse(linksTemplate + `// Code generated by oracle. DO NOT EDIT.

package versions

import (
	"context"
	"encoding/json/v2"

	"{{.Runtime}}"
	"github.com/synnaxlabs/x/encoding/msgpack"
{{- range .Imports}}
	"{{.}}"
{{- end}}
)

// Latest is the portable schema version stamped on exported bodies of every type in
// this package and the highest version import accepts. It equals the current schema
// version.
const Latest = {{.CurrentPkg}}.Version
{{range .Ladders}}
// {{.Type}}Ladder decodes {{.Type}} bodies stamped at any exported version and
// migrates them to the current shape.
var {{.Type}}Ladder = imex.Ladder[{{.Type}}]{
	First:  {{.FirstPkg}}.Version,
	Latest: Latest,
{{- if .Omit}}
	Omit:   []string{ {{- range $i, $p := .Omit}}{{if $i}}, {{end}}{{printf "%q" $p}}{{end -}} },
{{- end}}
{{- if .Links}}
	Links: []imex.Link{
{{- template "links" .Links}}
	},
{{- end}}
	Decode: decode{{.Type}},
}

func decode{{.Type}}(
	ctx context.Context,
	version imex.Version,
	data msgpack.EncodedJSON,
	opts ...json.Options,
) ({{.Type}}, error) {
	switch version {
{{- range .Arms}}
	case {{.Pkg}}.Version:
{{.Body}}
{{- end}}
	case {{$.CurrentPkg}}.Version:
		return imex.DecodeBlob[{{.Type}}](data, "{{.Name}}", version, opts...)
	}
	return {{.Type}}{}, imex.NewErrUnsupportedVersion("{{.Name}}", version, Latest)
}
{{end -}}
`),
)
