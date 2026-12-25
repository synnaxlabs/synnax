// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { log, ranger } from "@synnaxlabs/client";
import { createPanelProject, createTestClient } from "@synnaxlabs/client/testutil";
import { Drift } from "@synnaxlabs/drift";
import { Haul } from "@synnaxlabs/lyra/haul";
import { aether } from "@synnaxlabs/pluto/ether";
import { TimeSpan, TimeStamp, uuid } from "@synnaxlabs/x";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { act, fireEvent, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { userEvent } from "vitest/browser";
import * as z from "zod";

import { Log } from "@/feature/log";
import { ProbeMosaic, probeText } from "@/feature/panel/testutil";
import { Range } from "@/platform/range";
import { inPointer, POINTER_REGISTRY } from "@/platform/vis/testutil";
import { Session } from "@/session";
import {
  createConsoleWrapper,
  HaulProvider,
  resolveFocusedTab,
  withSelectedProject,
} from "@/testutil";

const client = createTestClient();

const stateZ = z.looseObject({});

// The real worker needs a canvas. The log renders its empty content without one.
class WorkerStub extends aether.Leaf<typeof stateZ> {
  static readonly TYPE = "log";
  override schema = stateZ;
}

const REGISTRY = { ...POINTER_REGISTRY, [WorkerStub.TYPE]: WorkerStub };

await Log.TABS[log.TYPE_RESOURCE_ID.type].Content.preload();

const Layout = inPointer(() => <ProbeMosaic types={["range"]} tabs={Log.TABS} />);

const RangeSource = ({ range }: { range: ranger.Payload }): ReactElement => {
  const { startDrag, onDragEnd } = Haul.useDrag({ type: "range_source" });
  return (
    <div
      draggable
      onDragStart={(event) =>
        startDrag({
          event,
          items: Range.createHaulItems(range),
          preview: <Haul.Preview name={range.name} />,
        })
      }
      onDragEnd={(event) => onDragEnd(event.nativeEvent)}
    >
      range source
    </div>
  );
};

const renderLogPanel = async () => {
  const project = await createPanelProject(client);
  const lg = await client.logs.create({ project, name: uniqueName("log") });
  const rng = await client.ranges.create({
    name: uniqueName("range"),
    timeRange: TimeStamp.now().spanRange(TimeSpan.seconds(10)),
  });
  const p = await client.panels.create({
    key: uuid.create(),
    name: uniqueName("panel"),
    project,
    root: {
      variant: "leaf",
      tabs: [
        { variant: "resource", key: uuid.create(), resource: log.resourceID(lg.key) },
      ],
    },
  });
  const { wrapper, store } = await createConsoleWrapper({
    client,
    additionalRegistry: REGISTRY,
    preloadedState: withSelectedProject(project, {
      [Session.Panel.SLICE_NAME]: {
        ...Session.Panel.ZERO_SLICE_STATE,
        windows: {
          [Drift.MAIN_WINDOW]: {
            ...Session.Panel.ZERO_WINDOW_STATE,
            selected: p.key,
          },
        },
      },
    }),
  });
  await act(async () => {
    render(
      <HaulProvider>
        <RangeSource range={rng.payload} />
        <Layout />
      </HaulProvider>,
      { wrapper },
    );
  });
  await screen.findByText("No channels configured");
  return { rng, store };
};

describe("Log tab content drop", () => {
  it("should open a range dropped on a log as a new tab", async () => {
    const { rng, store } = await renderLogPanel();
    await userEvent.dragAndDrop(
      screen.getByText("range source"),
      await screen.findByRole("log"),
    );
    expect(await screen.findByText(probeText(rng.key))).toBeTruthy();
    const tab = await resolveFocusedTab(store, client);
    expect(tab).toMatchObject({
      variant: "resource",
      resource: ranger.resourceID(rng.key),
    });
  });

  it("should show the drop highlight above a log while a range is over it", async () => {
    await renderLogPanel();
    const target = await screen.findByRole("log");
    fireEvent.dragStart(screen.getByText("range source"), {
      dataTransfer: new DataTransfer(),
    });
    fireEvent.dragEnter(target);
    fireEvent.dragOver(target, { screenX: 1, screenY: 1 });
    const content = target.closest(".pluto-panel-mosaic__content-drop");
    if (content == null) throw new Error("no tab content");
    await expect
      .poll(() => getComputedStyle(content, "::before").display)
      .toBe("block");
    const overlay = Number(getComputedStyle(content, "::before").zIndex);
    expect(overlay).toBeGreaterThan(Number(getComputedStyle(target).zIndex) || 0);
  });
});
