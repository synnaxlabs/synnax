// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ClipboardEventHandler, ReactElement } from "react";
import { useRef } from "react";
import { describe, expect, it, vi } from "vitest";
import { page, userEvent } from "vitest/browser";

import { clipboard } from "@/clipboard";
import { renderThemed } from "@/styletest";

const MIME = "web application/synnax-spec+json";
const PAYLOAD = '{"key":"a"}';

interface GridProps {
  onCopy: (isCutting: boolean) => void;
  onPaste: (payload: string) => void;
}

// A surface that holds no text field, and a menu item for each command beside it.
const Grid = ({ onCopy, onPaste }: GridProps): ReactElement => {
  const container = useRef<HTMLDivElement>(null);
  const { copy, cut, paste, remember, isCutting } = clipboard.useTriggers({
    mime: MIME,
    container,
  });
  const handleCopy: ClipboardEventHandler = (e) => {
    e.preventDefault();
    e.clipboardData.setData(MIME, PAYLOAD);
    remember(PAYLOAD);
    onCopy(isCutting());
  };
  return (
    <>
      <div
        ref={container}
        tabIndex={-1}
        onCopy={handleCopy}
        onPaste={(e) => onPaste(e.clipboardData.getData(MIME))}
      >
        Cell
      </div>
      <p>Elsewhere</p>
      <button onClick={copy}>Copy</button>
      <button onClick={cut}>Cut</button>
      <button onClick={paste}>Paste</button>
    </>
  );
};

const press = async (name: string) =>
  await userEvent.click(page.getByRole("button", { name }));

describe("clipboard.useTriggers", () => {
  const setup = async () => {
    const onCopy = vi.fn();
    const onPaste = vi.fn();
    await renderThemed(<Grid onCopy={onCopy} onPaste={onPaste} />);
    return { onCopy, onPaste };
  };

  it("should send a copy to an element that holds no caret", async () => {
    const { onCopy } = await setup();
    await press("Copy");
    expect(onCopy).toHaveBeenCalledExactlyOnceWith(false);
  });

  it("should copy the element and not the text selected elsewhere", async () => {
    const { onCopy } = await setup();
    await userEvent.tripleClick(page.getByText("Elsewhere"));
    expect(window.getSelection()?.toString()).toContain("Elsewhere");
    await press("Copy");
    expect(onCopy).toHaveBeenCalledOnce();
    expect(window.getSelection()?.toString()).toBe("");
  });

  it("should tell a cut from a copy", async () => {
    const { onCopy } = await setup();
    await press("Cut");
    expect(onCopy).toHaveBeenCalledExactlyOnceWith(true);
  });

  it("should paste what the element last copied", async () => {
    const { onPaste } = await setup();
    await press("Copy");
    await press("Paste");
    expect(onPaste).toHaveBeenCalledExactlyOnceWith(PAYLOAD);
  });
});
