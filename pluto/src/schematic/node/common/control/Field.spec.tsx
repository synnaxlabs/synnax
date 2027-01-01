// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { render, renderHook } from "@testing-library/react";
import { ReactFlowProvider } from "@xyflow/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { Lens } from "@/schematic/lens";
import { fakeRest, settleAfter } from "@/schematic/lens/testutil";
import { Control } from "@/schematic/node/common/control";
import { telemTest } from "@/telem/aether/testutil";
import { createSynnaxWrapper } from "@/testutil";

const Wrapper = createSynnaxWrapper({
  client: null,
  controlled: true,
  telemFactories: [new telemTest.TestFactory()],
});

const LIVE: Control.Readback = { stale: false, received: true, wait: "idle" };

describe("Control.Field", () => {
  const Field = (readback: Partial<Control.Readback>): ReactElement => {
    const props = {
      nodeKey: "node",
      name: "SP-1",
      selected: false,
      onNameChange: () => {},
      onConfigChange: () => {},
      config: schematic.inputNodeConfigZ.parse({ variant: "input", stateChannel: 8 }),
    };
    const field = Control.useField(props, Control.useCommand(props), {
      ...LIVE,
      ...readback,
    });
    return (
      <Control.Field {...props} {...field}>
        <div />
      </Control.Field>
    );
  };

  it.each<[string, Partial<Control.Readback>, string[]]>([
    ["a fresh reading", {}, []],
    ["a stale reading", { stale: true }, ["Stale"]],
    ["a state channel that has sent nothing", { received: false }, ["Unknown"]],
    ["a value that it has no name for", { unmatched: true }, ["Unknown"]],
    ["a value that its device has yet to report", { wait: "waiting" }, []],
    ["a value that its device did not report", { wait: "unapplied" }, ["Not applied"]],
  ])("should show the badges of %s", (_, readback, badges) => {
    const { queryAllByRole } = render(
      <Wrapper>
        <ReactFlowProvider>
          <Field {...readback} />
        </ReactFlowProvider>
      </Wrapper>,
    );
    const shown = queryAllByRole("img", { name: /Stale|Unknown|Not applied/ });
    expect(shown.map((el) => el.getAttribute("aria-label"))).toEqual(badges);
  });
});

describe("Control.useCommand and Control.useField", () => {
  fakeRest();

  const renderField = async (
    config: Partial<schematic.InputNodeConfig>,
    readback: Partial<Control.Readback> = {},
    lens: Lens.Key = "all",
  ) => {
    const props = {
      nodeKey: "node",
      name: "SP-1",
      config: schematic.inputNodeConfigZ.parse({ variant: "input", ...config }),
    };
    const { result } = renderHook(
      () => {
        const command = Control.useCommand(props);
        Control.useField(props, command, { ...LIVE, ...readback });
        return { command, faded: Lens.useFaded("node") };
      },
      {
        wrapper: ({ children }: PropsWithChildren): ReactElement => (
          <Wrapper>
            <Lens.Provider lens={lens}>{children}</Lens.Provider>
          </Wrapper>
        ),
      },
    );
    await settleAfter(() => {});
    return result.current;
  };

  it("should command its command channel", async () => {
    const { command } = await renderField({ commandChannel: 7, stateChannel: 8 });
    expect(command.channels).toEqual([7]);
    expect(command.disabled).toBe(false);
  });

  it("should command nothing while disabled", async () => {
    const { command } = await renderField({ commandChannel: 7, disabled: true });
    expect(command.channels).toEqual([]);
    expect(command.disabled).toBe(true);
  });

  it.each([
    ["keep a field that commands", { commandChannel: 7 }, false],
    ["keep a field that reads", { stateChannel: 8, disabled: true }, false],
    ["fade a disabled field", { commandChannel: 7, disabled: true }, true],
    ["fade a field with no channel", {}, true],
  ])("should %s under the controls lens", async (_, config, faded) => {
    expect((await renderField(config, {}, "controls")).faded).toBe(faded);
  });

  it.each([
    ["fade a fresh reading", {}, true],
    ["keep a stale reading", { stale: true }, false],
    ["keep a field that waits for its first sample", { received: false }, false],
    ["keep a value that it has no name for", { unmatched: true }, false],
    ["keep a reading that is off nominal", { offNominal: true }, false],
  ])("should %s under the active lens", async (_, readback, faded) => {
    const { faded: result } = await renderField(
      { stateChannel: 8 },
      readback,
      "active",
    );
    expect(result).toBe(faded);
  });
});
