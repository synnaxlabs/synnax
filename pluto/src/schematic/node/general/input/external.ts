// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";

import { colorFallbacks, InputForm } from "@/schematic/node/general/input/Form";
import { Preview, Symbol } from "@/schematic/node/general/input/Symbol";
import type { Spec } from "@/schematic/node/spec";

export const spec: Spec<"input", schematic.InputNodeConfig> = {
  key: "input",
  name: "Text input",
  Form: InputForm,
  Node: Symbol,
  Preview,
  zIndex: 4,
  colorFallbacks,
  needsPosition: true,
};
