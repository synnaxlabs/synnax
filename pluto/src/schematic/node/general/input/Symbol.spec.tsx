// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import type { Component } from "@synnaxlabs/lyra/component";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";

import { readoutTag, renderNode } from "@/schematic/node/fieldtest";
import { Input } from "@/schematic/node/general/input";
import { telemTest } from "@/telem/aether/testutil";
import { createSynnaxWrapper } from "@/testutil";
import { input } from "@/vis/input/aether";
import { canvasTest } from "@/vis/render/testutil";
import { stalenessTest } from "@/vis/staleness/aether/testutil";
import { stringValue } from "@/vis/stringValue/aether";

const NODE_KEY = "i1";

const Wrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: { ...stringValue.REGISTRY, ...input.REGISTRY },
  telemFactories: [new telemTest.TestFactory()],
  controlled: true,
  renderContext: canvasTest.record(),
});

const createNode = (size?: Component.Size): ReactElement => (
  <Input.spec.Node
    nodeKey={NODE_KEY}
    selected={false}
    name=""
    onNameChange={vi.fn()}
    onConfigChange={vi.fn()}
    config={schematic.inputNodeConfigZ.parse({
      variant: "input",
      stateChannel: 7,
      size,
    })}
  />
);

describe("Input.Symbol", () => {
  it("should size the readout from the field's size", async () => {
    expect(await readoutTag(Wrapper, createNode("medium"))).toBe("P");
    expect(await readoutTag(Wrapper, createNode("large"))).toBe("H4");
  });

  it("should show dashes while no command is known", () => {
    const { getByRole } = renderNode(Wrapper, createNode());
    expect(getByRole("textbox")).toHaveProperty("placeholder", "--");
  });
});

const StaleWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: {
    ...input.REGISTRY,
    ...stalenessTest.createRegistry(
      stringValue.StringValue.TYPE,
      stringValue.StringValue.z,
    ),
  },
  telemFactories: [new telemTest.TestFactory()],
  controlled: true,
  renderContext: canvasTest.record(),
});

describe("Input.Symbol staleness", () => {
  it("should show the stale indicator beside its body without a name", async () => {
    const { findByRole } = renderNode(StaleWrapper, createNode());
    const indicator = await findByRole("img", { name: "Stale" });
    expect(
      indicator.closest(".pluto-drag-handle > .pluto-node-indicator"),
    ).not.toBeNull();
  });
});
