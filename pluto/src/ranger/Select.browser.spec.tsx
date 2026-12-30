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
import type { FC, PropsWithChildren, ReactElement } from "react";
import { beforeAll, describe, expect, it, onTestFinished, vi } from "vitest";
import type { Locator } from "vitest/browser";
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

  it("should cut the name, and leave labels out, before it cuts the time", async () => {
    const labels = await client.labels.create(
      ["a", "b"].map((name) => ({
        name: `${name}-${id.create()}`,
        color: { type: "fixed" as const, value: "#3774D0" },
      })),
    );
    const start = new TimeStamp(new Date(2020, 11, 30, 18));
    const rng = await client.ranges.create({
      name: `soak-${id.create()}-of-the-oxidizer-tank`,
      timeRange: { start, end: start.add(TimeSpan.days(2)) },
    });
    await client.ranges.editLabels(rng.key, { added: labels.map(({ key }) => key) });
    onTestFinished(async () => {
      await client.ranges.delete(rng.key);
      await client.labels.delete(labels.map(({ key }) => key));
    });
    const Picker = ({ width }: { width: number }): ReactElement => (
      <div style={{ width }}>
        <Ranger.Select value={rng.key} onChange={vi.fn()} full="x" />
      </div>
    );
    const c = await render(<Picker width={320} />, { wrapper });
    await c.getByRole("button", { name: new RegExp(rng.name) }).click();
    await c.getByPlaceholder("Search ranges...").fill(rng.name);
    const option = c.getByRole("option", { name: new RegExp(rng.name) });
    const [name, time, label] = [
      option.getByText(rng.name),
      option.getByText(/^Dec 30, 2020 18:00:00/),
      option.getByText(labels[0].name),
    ];
    await expect.element(label).toBeInTheDocument();
    const boxOf = (l: Locator): DOMRect => l.element().getBoundingClientRect();
    const cut = (l: Locator): boolean =>
      l.element().scrollWidth > l.element().clientWidth;
    expect(boxOf(time).right).toBeLessThanOrEqual(boxOf(option).right);
    expect(cut(time)).toBe(false);
    expect(boxOf(name).width).toBeGreaterThan(0);
    expect(boxOf(label).top).toBeGreaterThan(boxOf(name).bottom);
  });
});
