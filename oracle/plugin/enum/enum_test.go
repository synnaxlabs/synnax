// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

package enum_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/synnaxlabs/oracle/plugin/enum"
	"github.com/synnaxlabs/oracle/resolution"
)

var _ = Describe("CollectReferenced", func() {
	It("should return empty for structs without enum fields", func() {
		table := resolution.NewTable()
		structs := []resolution.Type{{
			Name:          "Test",
			QualifiedName: "test.Test",
			Form: resolution.StructForm{
				Fields: []resolution.Field{{
					Name: "value",
					Type: resolution.TypeRef{Name: "string"},
				}},
			},
		}}
		Expect(enum.CollectReferenced(structs, table)).To(BeEmpty())
	})

	It("should collect enums from struct fields", func() {
		table := resolution.NewTable()
		taskStateType := resolution.Type{
			Name:          "TaskState",
			Namespace:     "task",
			QualifiedName: "task.TaskState",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "active"}},
			},
		}
		Expect(table.Add(taskStateType)).To(Succeed())

		structs := []resolution.Type{{
			Name:          "Task",
			Namespace:     "task",
			QualifiedName: "task.Task",
			Form: resolution.StructForm{
				Fields: []resolution.Field{{
					Name: "state",
					Type: resolution.TypeRef{Name: "task.TaskState"},
				}},
			},
		}}
		result := enum.CollectReferenced(structs, table)
		Expect(result).To(HaveLen(1))
		Expect(result[0].Name).To(Equal("TaskState"))
	})

	It("should deduplicate enums by qualified name", func() {
		table := resolution.NewTable()
		taskStateType := resolution.Type{
			Name:          "TaskState",
			Namespace:     "task",
			QualifiedName: "task.TaskState",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "active"}},
			},
		}
		Expect(table.Add(taskStateType)).To(Succeed())

		structs := []resolution.Type{
			{
				Name:          "Task1",
				Namespace:     "task",
				QualifiedName: "task.Task1",
				Form: resolution.StructForm{
					Fields: []resolution.Field{{
						Name: "state",
						Type: resolution.TypeRef{Name: "task.TaskState"},
					}},
				},
			},
			{
				Name:          "Task2",
				Namespace:     "task",
				QualifiedName: "task.Task2",
				Form: resolution.StructForm{
					Fields: []resolution.Field{{
						Name: "state",
						Type: resolution.TypeRef{Name: "task.TaskState"},
					}},
				},
			},
		}
		Expect(enum.CollectReferenced(structs, table)).To(HaveLen(1))
	})

	It("should only collect same-namespace enums", func() {
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "TaskState",
			Namespace:     "task",
			FilePath:      "schemas/task.oracle",
			QualifiedName: "task.TaskState",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "active"}},
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name:          "DataType",
			Namespace:     "telem",
			FilePath:      "schemas/telem.oracle",
			QualifiedName: "telem.DataType",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "float32"}},
			},
		})).To(Succeed())

		structs := []resolution.Type{{
			Name:          "Record",
			Namespace:     "test",
			FilePath:      "schemas/test.oracle",
			QualifiedName: "test.Record",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "state", Type: resolution.TypeRef{Name: "task.TaskState"}},
					{
						Name: "dataType",
						Type: resolution.TypeRef{Name: "telem.DataType"},
					},
				},
			},
		}}
		Expect(enum.CollectReferenced(structs, table)).To(BeEmpty())
	})

	It("should collect same-namespace enums and exclude cross-namespace enums", func() {
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "TaskState",
			Namespace:     "task",
			FilePath:      "schemas/task.oracle",
			QualifiedName: "task.TaskState",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "active"}},
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name:          "DataType",
			Namespace:     "telem",
			FilePath:      "schemas/telem.oracle",
			QualifiedName: "telem.DataType",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "float32"}},
			},
		})).To(Succeed())

		structs := []resolution.Type{{
			Name:          "Record",
			Namespace:     "task",
			FilePath:      "schemas/task.oracle",
			QualifiedName: "task.Record",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "state", Type: resolution.TypeRef{Name: "task.TaskState"}},
					{
						Name: "dataType",
						Type: resolution.TypeRef{Name: "telem.DataType"},
					},
				},
			},
		}}
		result := enum.CollectReferenced(structs, table)
		Expect(result).To(HaveLen(1))
		Expect(result[0].Name).To(Equal("TaskState"))
	})

	It("should exclude an enum from another schema with the same file name", func() {
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Kind",
			Namespace:     "color",
			FilePath:      "schemas/x/color.oracle",
			QualifiedName: "color.Kind",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "solid"}},
			},
		})).To(Succeed())
		structs := []resolution.Type{{
			Name:          "Named",
			Namespace:     "color",
			FilePath:      "schemas/synnax/color.oracle",
			QualifiedName: "color.Named",
			Form: resolution.StructForm{
				Fields: []resolution.Field{
					{Name: "kind", Type: resolution.TypeRef{Name: "color.Kind"}},
				},
			},
		}}
		Expect(enum.CollectReferenced(structs, table)).To(BeEmpty())
	})

	It("should handle empty structs slice", func() {
		table := resolution.NewTable()
		Expect(enum.CollectReferenced(nil, table)).To(BeEmpty())
		Expect(enum.CollectReferenced([]resolution.Type{}, table)).To(BeEmpty())
	})
})

var _ = Describe("FindOutputPath", func() {
	It("should use enum's own output domain first", func() {
		e := resolution.Type{
			Name:      "TaskState",
			Namespace: "task",
			Form:      resolution.EnumForm{},
			Domains: map[string]resolution.Domain{
				"ts": {Expressions: []resolution.Expression{
					{
						Name: "output",
						Values: []resolution.ExpressionValue{
							{StringValue: "client/ts/enums"},
						},
					},
				}},
			},
		}
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Task",
			QualifiedName: "task.Task",
			Namespace:     "task",
			Form:          resolution.StructForm{},
			Domains: map[string]resolution.Domain{
				"ts": {Expressions: []resolution.Expression{
					{
						Name: "output",
						Values: []resolution.ExpressionValue{
							{StringValue: "client/ts/task"},
						},
					},
				}},
			},
		})).To(Succeed())
		Expect(enum.FindOutputPath(e, table, "ts")).To(Equal("client/ts/enums"))
	})

	It("should find output path from struct in same namespace", func() {
		e := resolution.Type{
			Name:      "TaskState",
			Namespace: "task",
			Form:      resolution.EnumForm{},
		}
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Task",
			QualifiedName: "task.Task",
			Namespace:     "task",
			Form:          resolution.StructForm{},
			Domains: map[string]resolution.Domain{
				"ts": {Expressions: []resolution.Expression{
					{
						Name: "output",
						Values: []resolution.ExpressionValue{
							{StringValue: "client/ts/task"},
						},
					},
				}},
			},
		})).To(Succeed())
		Expect(enum.FindOutputPath(e, table, "ts")).To(Equal("client/ts/task"))
	})

	It("should return empty for enum with no matching namespace", func() {
		e := resolution.Type{
			Name:      "TaskState",
			Namespace: "task",
			Form:      resolution.EnumForm{},
		}
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Other",
			QualifiedName: "other.Other",
			Namespace:     "other",
			Form:          resolution.StructForm{},
			Domains: map[string]resolution.Domain{
				"ts": {Expressions: []resolution.Expression{
					{
						Name: "output",
						Values: []resolution.ExpressionValue{
							{StringValue: "client/ts/other"},
						},
					},
				}},
			},
		})).To(Succeed())
		Expect(enum.FindOutputPath(e, table, "ts")).To(BeEmpty())
	})

	It("should return empty for struct without output domain", func() {
		e := resolution.Type{
			Name:      "TaskState",
			Namespace: "task",
			Form:      resolution.EnumForm{},
		}
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Task",
			QualifiedName: "task.Task",
			Namespace:     "task",
			Form:          resolution.StructForm{},
			Domains:       map[string]resolution.Domain{},
		})).To(Succeed())
		Expect(enum.FindOutputPath(e, table, "ts")).To(BeEmpty())
	})

	It("should work with different domain names", func() {
		e := resolution.Type{
			Name:      "State",
			Namespace: "test",
			Form:      resolution.EnumForm{},
		}
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Test",
			QualifiedName: "test.Test",
			Namespace:     "test",
			Form:          resolution.StructForm{},
			Domains: map[string]resolution.Domain{
				"go": {Expressions: []resolution.Expression{{
					Name:   "output",
					Values: []resolution.ExpressionValue{{StringValue: "core/test"}},
				}}},
				"py": {Expressions: []resolution.Expression{
					{
						Name: "output",
						Values: []resolution.ExpressionValue{
							{StringValue: "client/py/test"},
						},
					},
				}},
			},
		})).To(Succeed())
		Expect(enum.FindOutputPath(e, table, "go")).To(Equal("core/test"))
		Expect(enum.FindOutputPath(e, table, "py")).To(Equal("client/py/test"))
		Expect(enum.FindOutputPath(e, table, "ts")).To(BeEmpty())
	})
})

var _ = Describe("CollectWithOwnOutput", func() {
	It("should collect enums with their own output domain", func() {
		enums := []resolution.Type{
			{
				Name:          "Status",
				QualifiedName: "test.Status",
				Form:          resolution.EnumForm{},
				Domains: map[string]resolution.Domain{
					"ts": {Expressions: []resolution.Expression{
						{
							Name: "output",
							Values: []resolution.ExpressionValue{
								{StringValue: "client/ts/status"},
							},
						},
					}},
				},
			},
			{
				Name:          "State",
				QualifiedName: "test.State",
				Form:          resolution.EnumForm{},
				Domains:       map[string]resolution.Domain{},
			},
		}
		result := enum.CollectWithOwnOutput(enums, "ts")
		Expect(result).To(HaveLen(1))
		Expect(result[0].Name).To(Equal("Status"))
	})

	It("should exclude omitted enums", func() {
		enums := []resolution.Type{{
			Name:          "Status",
			QualifiedName: "test.Status",
			Form:          resolution.EnumForm{},
			Domains: map[string]resolution.Domain{
				"ts": {Expressions: []resolution.Expression{
					{
						Name: "output",
						Values: []resolution.ExpressionValue{
							{StringValue: "client/ts/status"},
						},
					},
					{Name: "omit"},
				}},
			},
		}}
		Expect(enum.CollectWithOwnOutput(enums, "ts")).To(BeEmpty())
	})

	It("should return empty for enums without matching domain", func() {
		enums := []resolution.Type{{
			Name:          "Status",
			QualifiedName: "test.Status",
			Form:          resolution.EnumForm{},
			Domains: map[string]resolution.Domain{
				"go": {Expressions: []resolution.Expression{{
					Name:   "output",
					Values: []resolution.ExpressionValue{{StringValue: "core/status"}},
				}}},
			},
		}}
		Expect(enum.CollectWithOwnOutput(enums, "ts")).To(BeEmpty())
	})
})

var _ = Describe("FindPBOutputPath", func() {
	It("should find pb path from struct in same namespace and file", func() {
		// File-level @pb and @go output propagate to every type declared in
		// the file, so the enum carries the same domains as the struct.
		fileDomains := map[string]resolution.Domain{
			"go": {Expressions: []resolution.Expression{{
				Name:   "output",
				Values: []resolution.ExpressionValue{{StringValue: "core/task"}},
			}}},
			"pb": {Expressions: []resolution.Expression{}},
		}
		e := resolution.Type{
			Name:      "Status",
			Namespace: "task",
			FilePath:  "schemas/task.oracle",
			Form:      resolution.EnumForm{},
			Domains:   fileDomains,
		}
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Task",
			QualifiedName: "task.Task",
			Namespace:     "task",
			FilePath:      "schemas/task.oracle",
			Form:          resolution.StructForm{},
			Domains:       fileDomains,
		})).To(Succeed())
		Expect(enum.FindPBOutputPath(e, table)).To(Equal("core/task/pb"))
	})

	It(
		"should return empty when the enum's own file lacks @pb even if a same-namespace struct has @pb",
		func() {
			// Regression: previously the routing would walk any struct sharing
			// the namespace and use that struct's pb path, leaking an enum from
			// a non-pb schema into another schema's pb output whenever the two
			// happened to share a namespace name.
			e := resolution.Type{
				Name:      "Level",
				Namespace: "text",
				FilePath:  "schemas/text.oracle",
				Form:      resolution.EnumForm{},
				Domains: map[string]resolution.Domain{
					"go": {Expressions: []resolution.Expression{
						{
							Name: "output",
							Values: []resolution.ExpressionValue{
								{StringValue: "x/go/text"},
							},
						},
					}},
				},
			}
			table := resolution.NewTable()
			Expect(table.Add(resolution.Type{
				Name:          "Text",
				QualifiedName: "text.Text",
				Namespace:     "text",
				FilePath:      "schemas/arc/text.oracle",
				Form:          resolution.StructForm{},
				Domains: map[string]resolution.Domain{
					"go": {Expressions: []resolution.Expression{
						{
							Name: "output",
							Values: []resolution.ExpressionValue{
								{StringValue: "arc/go/text"},
							},
						},
					}},
					"pb": {Expressions: []resolution.Expression{}},
				},
			})).To(Succeed())
			Expect(enum.FindPBOutputPath(e, table)).To(BeEmpty())
		},
	)

	It("should return empty when no struct has pb domain", func() {
		e := resolution.Type{
			Name:      "Status",
			Namespace: "task",
			Form:      resolution.EnumForm{},
		}
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Task",
			QualifiedName: "task.Task",
			Namespace:     "task",
			Form:          resolution.StructForm{},
			Domains: map[string]resolution.Domain{
				"go": {Expressions: []resolution.Expression{{
					Name:   "output",
					Values: []resolution.ExpressionValue{{StringValue: "core/task"}},
				}}},
			},
		})).To(Succeed())
		Expect(enum.FindPBOutputPath(e, table)).To(BeEmpty())
	})

	It("should return empty when no struct in namespace", func() {
		e := resolution.Type{
			Name:      "Status",
			Namespace: "orphan",
			Form:      resolution.EnumForm{},
		}
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Task",
			QualifiedName: "task.Task",
			Namespace:     "task",
			Form:          resolution.StructForm{},
			Domains: map[string]resolution.Domain{
				"pb": {Expressions: []resolution.Expression{}},
			},
		})).To(Succeed())
		Expect(enum.FindPBOutputPath(e, table)).To(BeEmpty())
	})
})

var _ = Describe("CollectNamespaceEnums", func() {
	It("should collect enums in the same namespace with matching output path", func() {
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Status",
			Namespace:     "task",
			QualifiedName: "task.Status",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "active"}},
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name:          "Task",
			QualifiedName: "task.Task",
			Namespace:     "task",
			Form:          resolution.StructForm{},
			Domains: map[string]resolution.Domain{
				"ts": {Expressions: []resolution.Expression{
					{
						Name: "output",
						Values: []resolution.ExpressionValue{
							{StringValue: "client/ts/task"},
						},
					},
				}},
			},
		})).To(Succeed())
		result := enum.CollectNamespaceEnums("task", "client/ts/task", table, "ts", nil)
		Expect(result).To(HaveLen(1))
		Expect(result[0].Name).To(Equal("Status"))
	})

	It("should exclude enums from different namespaces", func() {
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "OtherEnum",
			Namespace:     "other",
			QualifiedName: "other.OtherEnum",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "value"}},
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name:          "Task",
			QualifiedName: "task.Task",
			Namespace:     "task",
			Form:          resolution.StructForm{},
			Domains: map[string]resolution.Domain{
				"ts": {Expressions: []resolution.Expression{
					{
						Name: "output",
						Values: []resolution.ExpressionValue{
							{StringValue: "client/ts/task"},
						},
					},
				}},
			},
		})).To(Succeed())
		result := enum.CollectNamespaceEnums("task", "client/ts/task", table, "ts", nil)
		Expect(result).To(BeEmpty())
	})

	It("should exclude omitted enums", func() {
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Status",
			Namespace:     "task",
			QualifiedName: "task.Status",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "active"}},
			},
			Domains: map[string]resolution.Domain{
				"ts": {Expressions: []resolution.Expression{{Name: "omit"}}},
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name:          "Task",
			QualifiedName: "task.Task",
			Namespace:     "task",
			Form:          resolution.StructForm{},
			Domains: map[string]resolution.Domain{
				"ts": {Expressions: []resolution.Expression{
					{
						Name: "output",
						Values: []resolution.ExpressionValue{
							{StringValue: "client/ts/task"},
						},
					},
				}},
			},
		})).To(Succeed())
		result := enum.CollectNamespaceEnums("task", "client/ts/task", table, "ts", nil)
		Expect(result).To(BeEmpty())
	})

	It("should deduplicate by qualified name", func() {
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Status",
			Namespace:     "task",
			QualifiedName: "task.Status",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "active"}},
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name:          "Task",
			QualifiedName: "task.Task",
			Namespace:     "task",
			Form:          resolution.StructForm{},
			Domains: map[string]resolution.Domain{
				"ts": {Expressions: []resolution.Expression{
					{
						Name: "output",
						Values: []resolution.ExpressionValue{
							{StringValue: "client/ts/task"},
						},
					},
				}},
			},
		})).To(Succeed())
		result := enum.CollectNamespaceEnums("task", "client/ts/task", table, "ts", nil)
		Expect(result).To(HaveLen(1))
	})

	It("should use custom path function when provided", func() {
		// File-level @go and @pb propagate to every type in the file, so
		// the enum carries the same domains as the struct.
		fileDomains := map[string]resolution.Domain{
			"go": {Expressions: []resolution.Expression{{
				Name:   "output",
				Values: []resolution.ExpressionValue{{StringValue: "x/go/control"}},
			}}},
			"pb": {Expressions: []resolution.Expression{}},
		}
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Status",
			Namespace:     "control",
			QualifiedName: "control.Status",
			FilePath:      "schemas/control.oracle",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "active"}},
			},
			Domains: fileDomains,
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name:          "Subject",
			QualifiedName: "control.Subject",
			Namespace:     "control",
			FilePath:      "schemas/control.oracle",
			Form:          resolution.StructForm{},
			Domains:       fileDomains,
		})).To(Succeed())

		result := enum.CollectNamespaceEnums(
			"control",
			"x/go/control/pb",
			table,
			"pb",
			enum.FindPBOutputPath,
		)
		Expect(result).To(HaveLen(1))
		Expect(result[0].Name).To(Equal("Status"))
	})

	It("should not find enum with default path func when pb path differs", func() {
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Status",
			Namespace:     "control",
			QualifiedName: "control.Status",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "active"}},
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name:          "Subject",
			QualifiedName: "control.Subject",
			Namespace:     "control",
			Form:          resolution.StructForm{},
			Domains: map[string]resolution.Domain{
				"go": {Expressions: []resolution.Expression{{
					Name:   "output",
					Values: []resolution.ExpressionValue{{StringValue: "x/go/control"}},
				}}},
				"pb": {Expressions: []resolution.Expression{}},
			},
		})).To(Succeed())

		result := enum.CollectNamespaceEnums(
			"control",
			"x/go/control/pb",
			table,
			"pb",
			nil,
		)
		Expect(result).To(BeEmpty())
	})
})

var _ = Describe("CollectReferenced edge cases", func() {
	It("should collect enums from array type args", func() {
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Status",
			Namespace:     "test",
			QualifiedName: "test.Status",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "active"}},
			},
		})).To(Succeed())

		structs := []resolution.Type{{
			Name:          "Container",
			Namespace:     "test",
			QualifiedName: "test.Container",
			Form: resolution.StructForm{
				Fields: []resolution.Field{{
					Name: "statuses",
					Type: resolution.TypeRef{
						Name:     "Array",
						TypeArgs: []resolution.TypeRef{{Name: "test.Status"}},
					},
				}},
			},
		}}
		result := enum.CollectReferenced(structs, table)
		Expect(result).To(HaveLen(1))
		Expect(result[0].Name).To(Equal("Status"))
	})

	It("should collect enums from type param defaults", func() {
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Variant",
			Namespace:     "test",
			QualifiedName: "test.Variant",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "success"}},
			},
		})).To(Succeed())

		structs := []resolution.Type{{
			Name:          "Result",
			Namespace:     "test",
			QualifiedName: "test.Result",
			Form: resolution.StructForm{
				Fields: []resolution.Field{{
					Name: "variant",
					Type: resolution.TypeRef{
						TypeParam: &resolution.TypeParam{
							Name:    "V",
							Default: &resolution.TypeRef{Name: "test.Variant"},
						},
					},
				}},
			},
		}}
		result := enum.CollectReferenced(structs, table)
		Expect(result).To(HaveLen(1))
		Expect(result[0].Name).To(Equal("Variant"))
	})

	It("should collect enums through an alias", func() {
		table := resolution.NewTable()
		Expect(table.Add(resolution.Type{
			Name:          "Status",
			Namespace:     "test",
			QualifiedName: "test.Status",
			Form: resolution.EnumForm{
				Values: []resolution.EnumValue{{Name: "active"}},
			},
		})).To(Succeed())
		Expect(table.Add(resolution.Type{
			Name:          "State",
			Namespace:     "test",
			QualifiedName: "test.State",
			Form: resolution.AliasForm{
				Target: resolution.TypeRef{Name: "test.Status"},
			},
		})).To(Succeed())

		structs := []resolution.Type{{
			Name:          "Container",
			Namespace:     "test",
			QualifiedName: "test.Container",
			Form: resolution.StructForm{
				Fields: []resolution.Field{{
					Name: "state",
					Type: resolution.TypeRef{Name: "test.State"},
				}},
			},
		}}
		result := enum.CollectReferenced(structs, table)
		Expect(result).To(HaveLen(1))
		Expect(result[0].Name).To(Equal("Status"))
	})

	It("should skip non-struct types in input", func() {
		table := resolution.NewTable()
		types := []resolution.Type{{
			Name:          "NotAStruct",
			QualifiedName: "test.NotAStruct",
			Form:          resolution.EnumForm{},
		}}
		Expect(enum.CollectReferenced(types, table)).To(BeEmpty())
	})
})

var _ = Describe("CollectOutputEnums", func() {
	It("Should return each enum of the output from every namespace, once each", func() {
		table := resolution.NewTable()
		omitted := map[string]resolution.Domain{
			"ts": {Expressions: []resolution.Expression{{Name: "omit"}}},
		}
		for _, e := range []resolution.Type{
			{Name: "Shade", Namespace: "thing", QualifiedName: "thing.Shade"},
			{Name: "Mode", Namespace: "thing_api", QualifiedName: "thing_api.Mode"},
			{Name: "Other", Namespace: "other", QualifiedName: "other.Other"},
			{
				Name:          "Hidden",
				Namespace:     "thing",
				QualifiedName: "thing.Hidden",
				Domains:       omitted,
			},
		} {
			e.Form = resolution.EnumForm{Values: []resolution.EnumValue{{Name: "a"}}}
			Expect(table.Add(e)).To(Succeed())
		}
		outputs := map[string]string{
			"thing.Shade":    "client/ts/thing",
			"thing_api.Mode": "client/ts/thing",
			"other.Other":    "client/ts/other",
			"thing.Hidden":   "client/ts/thing",
		}
		outputOf := func(e resolution.Type, _ *resolution.Table) string {
			return outputs[e.QualifiedName]
		}
		Expect(enum.CollectOutputEnums("client/ts/thing", table, "ts", outputOf)).To(
			ConsistOf(
				HaveField("QualifiedName", "thing.Shade"),
				HaveField("QualifiedName", "thing_api.Mode"),
			),
		)
	})
})

var _ = Describe("PBValueName", func() {
	It("Should prefix the value with the enum name in screaming snake case", func() {
		Expect(enum.PBValueName("WriteFunction", "multiple")).
			To(Equal("WRITE_FUNCTION_MULTIPLE"))
	})

	It("Should escape a name that a Windows SDK macro holds", func() {
		Expect(enum.PBValueName("Parity", "none")).To(Equal("PARITY_NONE_VALUE"))
	})
})
