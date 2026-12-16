// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/code/Editor.css";

import { type channel, DataType } from "@synnaxlabs/client";
import { createTestClient } from "@synnaxlabs/client/testutil";
import { Haul } from "@synnaxlabs/lyra/haul";
import { id } from "@synnaxlabs/x";
import { fireEvent } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";
import { page } from "vitest/browser";
import { render } from "vitest-browser-react";

import { Channel } from "@/channel";
import { Code } from "@/code";
import { createSynnaxWrapper } from "@/testutil";

// Monaco loads its whole runtime on the first editor of the page.
const MONACO_TIMEOUT = 60_000;

const CODE = "f()";

describe("Code editor channel drops", () => {
  const setUp = async () => {
    const client = createTestClient();
    const [first, second] = await client.channels.create([
      { name: `drop_${id.create()}`, dataType: DataType.FLOAT32, virtual: true },
      { name: `drop_${id.create()}`, dataType: DataType.FLOAT32, virtual: true },
    ]);
    let editor: Code.Monaco.editor.IStandaloneCodeEditor | undefined;
    const extensions: Code.EditorExtension[] = [
      (e) => {
        editor = e;
        return { dispose: () => {} };
      },
    ];
    let dragged: Haul.Item[] = [];
    const Source = (): ReactElement => {
      const { startDrag } = Haul.useDrag({ type: "source", key: "source" });
      return (
        <button
          aria-label="Source"
          onDragStart={(event) => startDrag({ event, items: dragged, preview: null })}
        />
      );
    };
    const Wrapper = createSynnaxWrapper({ client });
    await render(
      <Haul.Provider>
        <Wrapper>
          <Code.Provider>
            <Code.Editor
              language="plaintext"
              initialValue={CODE}
              extensions={extensions}
              style={{ width: 600, height: 300 }}
            />
          </Code.Provider>
          <Source />
        </Wrapper>
      </Haul.Provider>,
    );
    await expect.poll(() => editor, { timeout: MONACO_TIMEOUT }).toBeDefined();
    if (editor == null) throw new Error("editor was not created");
    const ed = editor;
    const box = ed.getContainerDomNode().closest<HTMLElement>(".pluto-editor");
    if (box == null) throw new Error("editor box not found");
    const drag = (items: Haul.Item[]): void => {
      dragged = items;
      fireEvent.dragStart(page.getByRole("button", { name: "Source" }).element(), {
        dataTransfer: new DataTransfer(),
      });
    };
    // Drops one pixel into the character at column, so the pointer is on its left half.
    const drop = (column: number): void => {
      const at = ed.getScrolledVisiblePosition({ lineNumber: 1, column });
      if (at == null) throw new Error("column is not visible");
      const rect = ed.getDomNode()?.getBoundingClientRect();
      if (rect == null) throw new Error("editor has no DOM node");
      const lines = ed.getDomNode()?.querySelector(".view-lines");
      if (lines == null) throw new Error("editor shows no lines");
      fireEvent.drop(lines, {
        dataTransfer: new DataTransfer(),
        clientX: rect.left + at.left + 1,
        clientY: rect.top + at.top + at.height / 2,
      });
    };
    return { editor: ed, box, first, second, drag, drop };
  };

  const keys = (...chs: channel.Channel[]): Haul.Item[] =>
    chs.map((ch) => Channel.createHaulItem(ch.key));

  it("should highlight the editor while a channel drags", async () => {
    const { box, first, drag } = await setUp();
    expect(box).not.toHaveAttribute("data-droppable");
    drag(keys(first));
    await expect.element(box).toHaveAttribute("data-droppable");
  });

  it("should not highlight the editor for a drag of something else", async () => {
    const { box, drag } = await setUp();
    drag([{ key: "other", type: "other" }]);
    await expect.element(box).not.toHaveAttribute("data-droppable");
  });

  it("should insert a channel's name at the drop, not at the caret", async () => {
    const { editor, first, drag, drop } = await setUp();
    editor.setPosition({ lineNumber: 1, column: 1 });
    drag(keys(first));
    drop(3);
    await expect.poll(() => editor.getValue()).toBe(`f(${first.name})`);
    expect(editor.getPosition()?.column).toBe(3 + first.name.length);
  });

  it("should separate the names of several channels with commas", async () => {
    const { editor, first, second, drag, drop } = await setUp();
    drag(keys(first, second));
    drop(3);
    await expect.poll(() => editor.getValue()).toBe(`f(${first.name}, ${second.name})`);
  });
});
