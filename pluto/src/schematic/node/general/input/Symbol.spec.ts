// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import type { Component } from "@synnaxlabs/lyra/component";
import { describe, expect, it } from "vitest";

import { Input } from "@/schematic/node/general/input";
import {
  createFieldWrapper,
  readoutTag,
  renderField,
} from "@/schematic/node/general/testutil";
import { input } from "@/vis/input/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { stringValue } from "@/vis/stringValue/aether";

const Wrapper = createFieldWrapper({ ...stringValue.REGISTRY, ...input.REGISTRY });

const configOf = (size?: Component.Size): schematic.InputNodeConfig =>
  schematic.inputNodeConfigZ.parse({ variant: "input", stateChannel: 7, size });

describe("Input.Symbol", () => {
  it("should size the readout from the field's size", async () => {
    expect(await readoutTag(Wrapper, Input.spec.Node, configOf("medium"))).toBe("P");
    expect(await readoutTag(Wrapper, Input.spec.Node, configOf("large"))).toBe("H4");
  });
});

const StaleWrapper = createFieldWrapper({
  ...input.REGISTRY,
  ...stalenessTest.createRegistry(
    stringValue.StringValue.TYPE,
    stringValue.StringValue.z,
  ),
});

describe("Input.Symbol staleness", () => {
  it("should show the stale indicator on the control chip", async () => {
    const { findByRole } = renderField(StaleWrapper, Input.spec.Node, configOf());
    const indicator = await findByRole("img", { name: "Stale" });
    expect(indicator.closest(".pluto-control-state")).not.toBeNull();
  });
});
