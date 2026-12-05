// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package pb

import (
	"strings"
	"text/template"

	"github.com/synnaxlabs/oracle/plugin/go/internal/imports"
)

var templateFuncs = template.FuncMap{
	"join":    strings.Join,
	"lcFirst": lcFirst,
}

// lcFirst lowercases the first character of a string.
func lcFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// translatorFileTemplate generates a Go file with translator functions.
var translatorFileTemplate = template.Must(
	template.New("go-pb-translator").
		Funcs(templateFuncs).
		Parse(imports.Header + `
{{range .Translators}}

// {{.Name}}ToPB converts {{.GoTypeShort}} to {{.PBTypeShort}}.
func {{.Name}}ToPB(r {{.GoType}}) (*{{.PBType}}, error) {
{{- range .ErrorFields}}
{{- if .HasError}}
	{{lcFirst .GoName}}Val, err := {{.ForwardExpr}}
	if err != nil {
		return nil, err
	}
{{- end}}
{{- end}}
	pb := &{{.PBType}}{
{{- range .Fields}}
		{{.PBName}}: {{.ForwardExpr}},
{{- end}}
{{- range .ErrorFields}}
{{- if .HasError}}
		{{.PBName}}: {{lcFirst .GoName}}Val,
{{- else}}
		{{.PBName}}: {{.ForwardExpr}},
{{- end}}
{{- end}}
	}
{{- range .OptionalFields}}
{{- if .MapValueConversion}}
	if r.{{.GoName}} != nil {
		pb.{{.PBName}} = make({{.MapValueConversion.PBMapType}}, len(r.{{.GoName}}))
		for k, v := range r.{{.GoName}} {
{{- if .MapValueConversion.ForwardHasError}}
			converted, err := {{.MapValueConversion.ForwardValueExpr}}
			if err != nil {
				return nil, err
			}
			pb.{{.PBName}}[{{or .MapValueConversion.ForwardKeyExpr "k"}}] = converted
{{- else}}
			pb.{{.PBName}}[{{or .MapValueConversion.ForwardKeyExpr "k"}}] = {{.MapValueConversion.ForwardValueExpr}}
{{- end}}
		}
	}
{{- else if .NeedsPtrConversion}}
	if r.{{.GoName}} != nil {
{{- if .HasError}}
		v, err := {{.ForwardExpr}}
		if err != nil {
			return nil, err
		}
{{- else}}
		v := {{.ForwardExpr}}
{{- end}}
		pb.{{.PBName}} = {{if .PBIndirect}}&{{end}}v
	}
{{- else if .IsOptionalEnum}}
	if r.{{.GoName}} != nil {
		val, err := {{.ForwardExpr}}
		if err != nil {
			return nil, err
		}
		pb.{{.PBName}} = &val
	}
{{- else if .IsOptionalArrayWrapper}}
	if r.{{.GoName}} != nil {
{{- if .HasError}}
		vals, err := {{.ForwardExpr}}
		if err != nil {
			return nil, err
		}
		pb.{{.PBName}} = &{{.WrapperName}}{Values: vals}
{{- else}}
		pb.{{.PBName}} = &{{.WrapperName}}{Values: {{.ForwardExpr}}}
{{- end}}
	}
{{- else}}
	if r.{{.GoName}} != nil {
{{- if .HasError}}
		var err error
		pb.{{.PBName}}, err = {{.ForwardExpr}}
		if err != nil {
			return nil, err
		}
{{- else}}
		pb.{{.PBName}} = {{.ForwardExpr}}
{{- end}}
	}
{{- end}}
{{- end}}
	return pb, nil
}

// {{.Name}}FromPB converts {{.PBTypeShort}} to {{.GoTypeShort}}.
{{- if .Defaults}}
//
// A message that pb omits keeps its schema default. Proto cannot tell an omitted scalar
// from a zero one, so a scalar keeps the value that pb holds.
{{- end}}
func {{.Name}}FromPB(pb *{{.PBType}}) ({{.GoType}}, error) {
	var r {{.GoType}}
	if pb == nil {
		return r, nil
	}
{{- if .Defaults}}
	defaults.Prefill(&r)
{{- end}}
{{- $goType := .GoType}}
{{- $defaults := .Defaults}}
{{- $needsErr := false}}
{{- range .ErrorFields}}{{if .HasBackwardError}}{{$needsErr = true}}{{end}}{{end}}
{{- if $needsErr}}
	var err error
{{- end}}
{{- range .ErrorFields}}
{{- if and $defaults .IsMessage .HasBackwardError (not .BackwardCast)}}
	if pb.{{.PBName}} != nil {
		r.{{.GoName}}, err = {{.BackwardExpr}}
		if err != nil {
			return {{$goType}}{}, err
		}
	}
{{- else if .HasBackwardError}}
{{- if .BackwardCast}}
	parsed{{.GoName}}, err := {{.BackwardExpr}}
	if err != nil {
		return {{$goType}}{}, err
	}
	r.{{.GoName}} = {{.BackwardCast}}(parsed{{.GoName}})
{{- else}}
	r.{{.GoName}}, err = {{.BackwardExpr}}
	if err != nil {
		return {{$goType}}{}, err
	}
{{- end}}
{{- else}}
	r.{{.GoName}} = {{.BackwardExpr}}
{{- end}}
{{- end}}
{{- range .Fields}}
	r.{{.GoName}} = {{.BackwardExpr}}
{{- end}}
{{- range .OptionalFields}}
{{- if .MapValueConversion}}
	if pb.{{.PBName}} != nil {
		r.{{.GoName}} = make({{.MapValueConversion.GoMapType}}, len(pb.{{.PBName}}))
		for k, v := range pb.{{.PBName}} {
{{- if .MapValueConversion.BackwardKeyExpr}}
			key, err := {{.MapValueConversion.BackwardKeyExpr}}
			if err != nil {
				return {{$goType}}{}, err
			}
{{- end}}
{{- if .MapValueConversion.BackwardHasError}}
			converted, err := {{.MapValueConversion.BackwardValueExpr}}
			if err != nil {
				return {{$goType}}{}, err
			}
			r.{{.GoName}}[{{if .MapValueConversion.BackwardKeyExpr}}key{{else}}k{{end}}] = converted
{{- else}}
			r.{{.GoName}}[{{if .MapValueConversion.BackwardKeyExpr}}key{{else}}k{{end}}] = {{.MapValueConversion.BackwardValueExpr}}
{{- end}}
		}
	}
{{- else if .NeedsPtrConversion}}
	if pb.{{.PBName}} != nil {
{{- if .HasBackwardError}}
		v, err := {{.BackwardExpr}}
		if err != nil {
			return {{$goType}}{}, err
		}
{{- else}}
		v := {{.BackwardExpr}}
{{- end}}
{{- if .BackwardCast}}
		r.{{.GoName}} = new({{.BackwardCast}}(v))
{{- else}}
		r.{{.GoName}} = &v
{{- end}}
	}
{{- else if .IsOptionalArrayWrapper}}
	if pb.{{.PBName}} != nil {
{{- if .HasBackwardError}}
		vals, err := {{.BackwardExpr}}
		if err != nil {
			return {{$goType}}{}, err
		}
		r.{{.GoName}} = xpb.ListValues(vals)
{{- else}}
		r.{{.GoName}} = xpb.ListValues({{.BackwardExpr}})
{{- end}}
	}
{{- else}}
	if pb.{{.PBName}} != nil {
{{- if or .IsOptionalStruct .IsOptionalEnum}}
		val, err := {{.BackwardExpr}}
		if err != nil {
			return {{$goType}}{}, err
		}
{{- if .BackwardCast}}
		r.{{.GoName}} = {{.BackwardCast}}(&val)
{{- else}}
		r.{{.GoName}} = &val
{{- end}}
{{- else}}
		r.{{.GoName}} = {{.BackwardExpr}}
{{- end}}
	}
{{- end}}
{{- end}}
{{- if .Defaults}}
	defaults.FillGroups(&r)
{{- end}}
	return r, nil
}

// {{.SliceName}}ToPB converts a slice of {{.GoTypeShort}} to {{.PBTypeShort}}.
func {{.SliceName}}ToPB(rs []{{.GoType}}) ([]*{{.PBType}}, error) {
	result := make([]*{{.PBType}}, len(rs))
	for i := range rs {
		var err error
		result[i], err = {{.Name}}ToPB(rs[i])
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// {{.SliceName}}FromPB converts a slice of {{.PBTypeShort}} to {{.GoTypeShort}}.
func {{.SliceName}}FromPB(pbs []*{{.PBType}}) ([]{{.GoType}}, error) {
	result := make([]{{.GoType}}, len(pbs))
	for i, pb := range pbs {
		var err error
		result[i], err = {{.Name}}FromPB(pb)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}
{{- end}}
{{- range .UnionTranslators}}
{{- $ut := .}}

// {{.Name}}ToPB converts {{.GoTypeShort}} to {{.PBTypeShort}}.
func {{.Name}}ToPB(r {{.GoType}}) (*{{.PBType}}, error) {
	if r.Variant == nil {
		return nil, nil
	}
	pb := &{{.PBType}}{}
	switch v := r.Variant.(type) {
{{- range .Variants}}
	case {{.GoVariantType}}:
		inner, err := {{.PayloadToPB}}({{if .IsInline}}v{{else}}v.{{.PayloadGoField}}{{end}})
		if err != nil {
			return nil, err
		}
{{- range $ut.Bases}}
		pb.{{.PBGoName}}, err = {{.ToPB}}(v.{{.GoEmbed}})
		if err != nil {
			return nil, err
		}
{{- end}}
		pb.Variant = &{{.PBWrapper}}{{"{"}}{{.PBField}}: inner}
{{- end}}
	default:
		return nil, errors.Newf("{{.Name}}: unknown variant %T", r.Variant)
	}
	return pb, nil
}

// {{.Name}}FromPB converts {{.PBTypeShort}} to {{.GoTypeShort}}.
func {{.Name}}FromPB(pb *{{.PBType}}) ({{.GoType}}, error) {
	var r {{.GoType}}
	if pb == nil {
		return r, nil
	}
	switch v := pb.Variant.(type) {
{{- range .Variants}}
	case *{{.PBWrapper}}:
		inner, err := {{.PayloadFromPB}}(v.{{.PBField}})
		if err != nil {
			return r, err
		}
{{- if or $ut.Bases .IsInline}}
		m := {{if .IsInline}}inner{{else}}{{.GoVariantType}}{{"{"}}{{.PayloadGoField}}: inner}{{end}}
{{- range $ut.Bases}}
		if pb.{{.PBGoName}} != nil {
			m.{{.GoEmbed}}, err = {{.FromPB}}(pb.{{.PBGoName}})
			if err != nil {
				return r, err
			}
		}
{{- end}}
		r.Variant = m
{{- else}}
		r.Variant = {{.GoVariantType}}{{"{"}}{{.PayloadGoField}}: inner}
{{- end}}
{{- end}}
	default:
		return r, errors.Wrap(validate.ErrValidation, "{{.Name}}: no variant set")
	}
	return r, nil
}

// {{.SliceName}}ToPB converts a slice of {{.GoTypeShort}} to {{.PBTypeShort}}.
func {{.SliceName}}ToPB(rs []{{.GoType}}) ([]*{{.PBType}}, error) {
	result := make([]*{{.PBType}}, len(rs))
	for i := range rs {
		var err error
		result[i], err = {{.Name}}ToPB(rs[i])
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// {{.SliceName}}FromPB converts a slice of {{.PBTypeShort}} to {{.GoTypeShort}}.
func {{.SliceName}}FromPB(pbs []*{{.PBType}}) ([]{{.GoType}}, error) {
	result := make([]{{.GoType}}, len(pbs))
	for i, pb := range pbs {
		var err error
		result[i], err = {{.Name}}FromPB(pb)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}
{{- end}}
{{- if .NeedsRecordArrayHelpers}}

// recordsToPB converts a slice of opaque records to structpb structs.
func recordsToPB(rs []msgpack.EncodedJSON) ([]*structpb.Struct, error) {
	result := make([]*structpb.Struct, len(rs))
	for i := range rs {
		var err error
		result[i], err = structpb.NewStruct(rs[i])
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// recordsFromPB converts a slice of structpb structs to opaque records.
func recordsFromPB(pbs []*structpb.Struct) []msgpack.EncodedJSON {
	result := make([]msgpack.EncodedJSON, len(pbs))
	for i, pb := range pbs {
		result[i] = pb.AsMap()
	}
	return result
}
{{- end}}
{{- range .EnumTranslators}}

// {{.Name}}ToPB converts {{.GoType}} to {{.PBType}}.
func {{.Name}}ToPB(v {{.GoType}}) ({{.PBType}}, error) {
	switch v {
{{- range .Values}}
	case {{.GoValue}}:
		return {{.PBValue}}, nil
{{- end}}
	default:
		return 0, errors.Newf("unrecognized {{.GoType}} value: %v", v)
	}
}

// {{.Name}}FromPB converts {{.PBType}} to {{.GoType}}.
func {{.Name}}FromPB(v {{.PBType}}) ({{.GoType}}, error) {
	switch v {
{{- range .Values}}
	case {{.PBValue}}:
		return {{.GoValue}}, nil
{{- end}}
	default:
		return {{if .IsIntEnum}}0{{else}}{{.GoType}}(""){{end}}, errors.Newf("unrecognized {{.PBType}} value: %v", v)
	}
}
{{- end}}
{{- range .GenericTranslators}}

// {{.Name}}ToPB converts {{.GoTypeShort}} to {{.PBTypeShort}} using provided type
// converters.
func {{.Name}}ToPB{{if .TypeParams}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{$tp.Name}} {{$tp.Constraint}}{{end}}]{{end}}(
	r {{.GoType}},
{{- range .TypeParams}}
	translate{{.Name}} func({{.Name}}) (*anypb.Any, error),
{{- end}}
) (*{{.PBType}}, error) {
{{- range .TypeParamFields}}
	{{lcFirst .GoName}}Any, err := {{.ForwardExpr}}
	if err != nil {
		return nil, err
	}
{{- end}}
{{- range .ErrorFields}}
{{- if .HasError}}
	{{lcFirst .GoName}}Val, err := {{.ForwardExpr}}
	if err != nil {
		return nil, err
	}
{{- end}}
{{- end}}
	pb := &{{.PBType}}{
{{- range .Fields}}
		{{.PBName}}: {{.ForwardExpr}},
{{- end}}
{{- range .TypeParamFields}}
		{{.PBName}}: {{lcFirst .GoName}}Any,
{{- end}}
{{- range .ErrorFields}}
{{- if .HasError}}
		{{.PBName}}: {{lcFirst .GoName}}Val,
{{- else}}
		{{.PBName}}: {{.ForwardExpr}},
{{- end}}
{{- end}}
	}
{{- range .OptionalFields}}
{{- if .MapValueConversion}}
	if r.{{.GoName}} != nil {
		pb.{{.PBName}} = make({{.MapValueConversion.PBMapType}}, len(r.{{.GoName}}))
		for k, v := range r.{{.GoName}} {
{{- if .MapValueConversion.ForwardHasError}}
			converted, err := {{.MapValueConversion.ForwardValueExpr}}
			if err != nil {
				return nil, err
			}
			pb.{{.PBName}}[{{or .MapValueConversion.ForwardKeyExpr "k"}}] = converted
{{- else}}
			pb.{{.PBName}}[{{or .MapValueConversion.ForwardKeyExpr "k"}}] = {{.MapValueConversion.ForwardValueExpr}}
{{- end}}
		}
	}
{{- else if .NeedsPtrConversion}}
	if r.{{.GoName}} != nil {
{{- if .HasError}}
		v, err := {{.ForwardExpr}}
		if err != nil {
			return nil, err
		}
{{- else}}
		v := {{.ForwardExpr}}
{{- end}}
		pb.{{.PBName}} = {{if .PBIndirect}}&{{end}}v
	}
{{- else if .IsOptionalEnum}}
	if r.{{.GoName}} != nil {
		val, err := {{.ForwardExpr}}
		if err != nil {
			return nil, err
		}
		pb.{{.PBName}} = &val
	}
{{- else if .IsOptionalArrayWrapper}}
	if r.{{.GoName}} != nil {
{{- if .HasError}}
		vals, err := {{.ForwardExpr}}
		if err != nil {
			return nil, err
		}
		pb.{{.PBName}} = &{{.WrapperName}}{Values: vals}
{{- else}}
		pb.{{.PBName}} = &{{.WrapperName}}{Values: {{.ForwardExpr}}}
{{- end}}
	}
{{- else}}
	if r.{{.GoName}} != nil {
{{- if .HasError}}
		var err error
		pb.{{.PBName}}, err = {{.ForwardExpr}}
		if err != nil {
			return nil, err
		}
{{- else}}
		pb.{{.PBName}} = {{.ForwardExpr}}
{{- end}}
	}
{{- end}}
{{- end}}
	return pb, nil
}

// {{.Name}}FromPB converts {{.PBTypeShort}} to {{.GoTypeShort}} using provided type
// converters.
func {{.Name}}FromPB{{if .TypeParams}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{$tp.Name}} {{$tp.Constraint}}{{end}}]{{end}}(
	pb *{{.PBType}},
{{- range .TypeParams}}
	translate{{.Name}} func(*anypb.Any) ({{.Name}}, error),
{{- end}}
) ({{.GoType}}, error) {
	var r {{.GoType}}
	if pb == nil {
		return r, nil
	}
{{- $goType := .GoType}}
{{- $needsErr := false}}
{{- range .TypeParamFields}}{{$needsErr = true}}{{end}}
{{- range .ErrorFields}}{{if .HasBackwardError}}{{$needsErr = true}}{{end}}{{end}}
{{- if $needsErr}}
	var err error
{{- end}}
{{- range .TypeParamFields}}
	r.{{.GoName}}, err = {{.BackwardExpr}}
	if err != nil {
		return {{$goType}}{}, err
	}
{{- end}}
{{- range .ErrorFields}}
{{- if .HasBackwardError}}
{{- if .BackwardCast}}
	parsed{{.GoName}}, err := {{.BackwardExpr}}
	if err != nil {
		return {{$goType}}{}, err
	}
	r.{{.GoName}} = {{.BackwardCast}}(parsed{{.GoName}})
{{- else}}
	r.{{.GoName}}, err = {{.BackwardExpr}}
	if err != nil {
		return {{$goType}}{}, err
	}
{{- end}}
{{- else}}
	r.{{.GoName}} = {{.BackwardExpr}}
{{- end}}
{{- end}}
{{- range .Fields}}
	r.{{.GoName}} = {{.BackwardExpr}}
{{- end}}
{{- range .OptionalFields}}
{{- if .MapValueConversion}}
	if pb.{{.PBName}} != nil {
		r.{{.GoName}} = make({{.MapValueConversion.GoMapType}}, len(pb.{{.PBName}}))
		for k, v := range pb.{{.PBName}} {
{{- if .MapValueConversion.BackwardKeyExpr}}
			key, err := {{.MapValueConversion.BackwardKeyExpr}}
			if err != nil {
				return {{$goType}}{}, err
			}
{{- end}}
{{- if .MapValueConversion.BackwardHasError}}
			converted, err := {{.MapValueConversion.BackwardValueExpr}}
			if err != nil {
				return {{$goType}}{}, err
			}
			r.{{.GoName}}[{{if .MapValueConversion.BackwardKeyExpr}}key{{else}}k{{end}}] = converted
{{- else}}
			r.{{.GoName}}[{{if .MapValueConversion.BackwardKeyExpr}}key{{else}}k{{end}}] = {{.MapValueConversion.BackwardValueExpr}}
{{- end}}
		}
	}
{{- else if .NeedsPtrConversion}}
	if pb.{{.PBName}} != nil {
{{- if .HasBackwardError}}
		v, err := {{.BackwardExpr}}
		if err != nil {
			return {{$goType}}{}, err
		}
{{- else}}
		v := {{.BackwardExpr}}
{{- end}}
{{- if .BackwardCast}}
		r.{{.GoName}} = new({{.BackwardCast}}(v))
{{- else}}
		r.{{.GoName}} = &v
{{- end}}
	}
{{- else if .IsOptionalArrayWrapper}}
	if pb.{{.PBName}} != nil {
{{- if .HasBackwardError}}
		vals, err := {{.BackwardExpr}}
		if err != nil {
			return {{$goType}}{}, err
		}
		r.{{.GoName}} = xpb.ListValues(vals)
{{- else}}
		r.{{.GoName}} = xpb.ListValues({{.BackwardExpr}})
{{- end}}
	}
{{- else}}
	if pb.{{.PBName}} != nil {
{{- if or .IsOptionalStruct .IsOptionalEnum}}
		val, err := {{.BackwardExpr}}
		if err != nil {
			return {{$goType}}{}, err
		}
{{- if .BackwardCast}}
		r.{{.GoName}} = {{.BackwardCast}}(&val)
{{- else}}
		r.{{.GoName}} = &val
{{- end}}
{{- else}}
		r.{{.GoName}} = {{.BackwardExpr}}
{{- end}}
	}
{{- end}}
{{- end}}
	return r, nil
}

// {{.SliceName}}ToPB converts a slice of {{.GoTypeShort}} to {{.PBTypeShort}}.
func {{.SliceName}}ToPB{{if .TypeParams}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{$tp.Name}} {{$tp.Constraint}}{{end}}]{{end}}(
	rs []{{.GoType}},
{{- range .TypeParams}}
	translate{{.Name}} func({{.Name}}) (*anypb.Any, error),
{{- end}}
) ([]*{{.PBType}}, error) {
	result := make([]*{{.PBType}}, len(rs))
	for i := range rs {
		var err error
		result[i], err = {{.Name}}ToPB(rs[i]{{range .TypeParams}}, translate{{.Name}}{{end}})
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

// {{.SliceName}}FromPB converts a slice of {{.PBTypeShort}} to {{.GoTypeShort}}.
func {{.SliceName}}FromPB{{if .TypeParams}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{$tp.Name}} {{$tp.Constraint}}{{end}}]{{end}}(
	pbs []*{{.PBType}},
{{- range .TypeParams}}
	translate{{.Name}} func(*anypb.Any) ({{.Name}}, error),
{{- end}}
) ([]{{.GoType}}, error) {
	result := make([]{{.GoType}}, len(pbs))
	for i, pb := range pbs {
		var err error
		result[i], err = {{.Name}}FromPB(pb{{range .TypeParams}}, translate{{.Name}}{{end}})
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}
{{- end}}
{{- range .DelegationTranslators}}

// {{.Name}}ToPB delegates to the underlying type's translator.
func {{.Name}}ToPB{{if .TypeParams}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{$tp.Name}} {{$tp.Constraint}}{{end}}]{{end}}(
	r {{.GoType}},
{{- range .TypeParams}}
	translate{{.Name}} func({{.Name}}) (*anypb.Any, error),
{{- end}}
) (*{{.UnderlyingPBType}}, error) {
	return {{.UnderlyingTranslatorPrefix}}{{.UnderlyingName}}ToPB({{.UnderlyingGoType}}(r){{range .TypeParams}}, translate{{.Name}}{{end}})
}

// {{.Name}}FromPB delegates to the underlying type's translator.
func {{.Name}}FromPB{{if .TypeParams}}[{{range $i, $tp := .TypeParams}}{{if $i}}, {{end}}{{$tp.Name}} {{$tp.Constraint}}{{end}}]{{end}}(
	pb *{{.UnderlyingPBType}},
{{- range .TypeParams}}
	translate{{.Name}} func(*anypb.Any) ({{.Name}}, error),
{{- end}}
) ({{.GoType}}, error) {
	result, err := {{.UnderlyingTranslatorPrefix}}{{.UnderlyingName}}FromPB(pb{{range .TypeParams}}, translate{{.Name}}{{end}})
	return {{.GoType}}(result), err
}
{{- end}}
`),
)
