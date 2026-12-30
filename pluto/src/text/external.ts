// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

export * from "@/text/copy";
export * from "@/text/Editor";
export { ColorField, type FieldProps, SizeField, WeightField } from "@/text/Fields";
export * from "@/text/FormFields";
export * from "@/text/library";
export * from "@/text/LookFields";
export * from "@/text/Picker";
// TEMPORARY: goes when console/src/feature/table/Toolbar.tsx can change (SY-8728).
export { DocumentProvider as ProjectProvider } from "@/project/document";
export type { StyledConfig as Item } from "@/text/library";
export * from "@/text/Provider";
export * from "@/text/queries";
