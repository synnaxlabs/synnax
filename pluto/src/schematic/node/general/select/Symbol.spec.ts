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

import { Select } from "@/schematic/node/general/select";
import {
  createFieldWrapper,
  readoutTag,
  renderField,
} from "@/schematic/node/general/testutil";
import { setpoint } from "@/vis/setpoint/aether";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { stateIndicator } from "@/vis/stateIndicator/aether";

const Wrapper = createFieldWrapper({
  ...stateIndicator.REGISTRY,
  ...setpoint.REGISTRY,
});

const configOf = (size?: Component.Size): schematic.SelectNodeConfig =>
  schematic.selectNodeConfigZ.parse({ variant: "select", stateChannel: 7, size });

describe("Select.Symbol", () => {
  it("should size the readout from the field's size", async () => {
    expect(await readoutTag(Wrapper, Select.spec.Node, configOf("medium"))).toBe("P");
    expect(await readoutTag(Wrapper, Select.spec.Node, configOf("large"))).toBe("H4");
  });
});

const StaleWrapper = createFieldWrapper({
  ...setpoint.REGISTRY,
  ...stalenessTest.createRegistry(
    stateIndicator.StateIndicator.TYPE,
    stateIndicator.stateZ,
  ),
});

describe("Select.Symbol staleness", () => {
  it("should show the stale indicator on the control chip", async () => {
    const { findByRole } = renderField(StaleWrapper, Select.spec.Node, configOf());
    const indicator = await findByRole("img", { name: "Stale" });
    expect(indicator.closest(".pluto-control-state")).not.toBeNull();
  });
});
