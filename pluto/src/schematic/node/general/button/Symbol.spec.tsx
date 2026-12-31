// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType, schematic } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { id } from "@synnaxlabs/x";
import { waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { renderNode } from "@/schematic/node/fieldtest";
import { Button } from "@/schematic/node/general/button";
import { TelemTest } from "@/telem/testutil";
import { createAsyncSynnaxWrapper } from "@/testutil";
import { button } from "@/vis/button/aether";
import { Problem } from "@/vis/problem";
import { canvasTest } from "@/vis/render/testutil";

const client = createTestClient();

const Reports = (): ReactElement => (
  <output data-testid="deleted">
    {[...Problem.useReports()]
      .filter(([, { deleted }]) => deleted.length > 0)
      .map(([key, { name }]) => `${key}: ${name}`)
      .join()}
  </output>
);

describe("Button.Symbol", () => {
  it("should show a badge for its deleted channel, and report it by its text", async () => {
    const { key } = await client.channels.create({
      name: `abort_${id.create()}`,
      dataType: DataType.UINT8,
      virtual: true,
    });
    await client.channels.delete(key);
    const Synnax = await createAsyncSynnaxWrapper({
      client,
      additionalRegistry: button.REGISTRY,
      telemFactories: [TelemTest.createChannels().factory],
      renderContext: canvasTest.record(),
    });
    const Wrapper = ({ children }: PropsWithChildren): ReactElement => (
      <Synnax>
        <Problem.Provider visible editable={false}>
          {children}
          <Reports />
        </Problem.Provider>
      </Synnax>
    );
    const { getByTestId, queryByRole } = renderNode(
      Wrapper,
      <Button.spec.Node
        nodeKey="n1"
        name="N1"
        selected={false}
        onNameChange={() => {}}
        onConfigChange={() => {}}
        config={schematic.buttonNodeConfigZ.parse({
          variant: "button",
          commandChannel: key,
          label: { text: "Abort" },
        })}
      />,
    );
    await waitFor(() => expect(getByTestId("deleted").textContent).toBe("n1: Abort"), {
      timeout: 5000,
    });
    expect(queryByRole("img", { name: "Deleted channel" })).not.toBeNull();
    expect(queryByRole("img", { name: "No channel set" })).toBeNull();
  });
});
