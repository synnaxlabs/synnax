// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { id, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { fireEvent } from "@testing-library/react";
import type { FC, PropsWithChildren } from "react";
import { beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";
import { render } from "vitest-browser-react";

import { Ranger } from "@/ranger";
import { createAsyncSynnaxWrapper } from "@/testutil";

const client = createTestClient();

describe("Ranger.Select", () => {
  let wrapper: FC<PropsWithChildren>;
  beforeAll(async () => {
    const Synnax = await createAsyncSynnaxWrapper({ client });
    // The Pluto provider mounts the drag layer outside the Synnax provider.
    wrapper = ({ children }) => (
      <Haul.Provider>
        <Synnax>{children}</Synnax>
      </Haul.Provider>
    );
  });

  it("should say that the Core deleted the range, and offer to clear it", async () => {
    const rng = await client.ranges.create({
      name: `deleted-${id.create()}`,
      timeRange: TimeStamp.now().spanRange(TimeSpan.HOUR),
    });
    await client.ranges.delete(rng.key);
    const onChange = vi.fn();
    const c = await render(
      <Ranger.Select value={rng.key} onChange={onChange} allowNone />,
      { wrapper },
    );
    // The clear button takes the place of the icon while the pointer is over the field.
    await c.getByText("Deleted range").hover();
    await c.getByRole("button", { name: /^Clear/ }).click();
    expect(onChange.mock.lastCall?.[0]).toBeNull();
  });

  it("should fill the drag preview with the named color of the range", async () => {
    const named = await client.colors.create({
      name: `drag-${id.create()}`,
      light: "#123456",
    });
    // A range far in the future is never among the running ranges of other specs.
    const start = TimeStamp.now().add(TimeSpan.days(18250));
    const rng = await client.ranges.create({
      name: `drag-${id.create()}`,
      timeRange: { start, end: start.add(TimeSpan.hours(1)) },
      color: { type: "named", key: named.key },
    });
    onTestFinished(async () => {
      await client.ranges.delete(rng.key);
      await client.colors.delete(named.key);
    });
    const c = await render(<Ranger.Select value={rng.key} onChange={vi.fn()} />, {
      wrapper,
    });
    const source = c.getByRole("button", { name: new RegExp(rng.name) });
    await expect.element(source).toBeInTheDocument();
    // The named colors can load after the range, so each try starts a new drag.
    await expect
      .poll(() => {
        // A browser builds a drag event with no DataTransfer unless one is given.
        const dataTransfer = new DataTransfer();
        fireEvent.dragStart(source.element(), { dataTransfer });
        const tile = document.querySelector<HTMLElement>(".lyra-haul-preview__tile");
        const background = tile?.style.background;
        fireEvent.dragEnd(source.element(), { dataTransfer });
        return background;
      })
      .toBe("rgb(18, 52, 86)");
  });
});
