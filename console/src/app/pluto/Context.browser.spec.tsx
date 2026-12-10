// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { act, fireEvent, render } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { Pluto } from "@/app/pluto";
import { Session } from "@/session";
import { createConsoleWrapper, type TestStore } from "@/testutil";

const Undo = ({ onRun }: { onRun: () => void }): null => {
  Shortcut.useCommand(Shortcut.UNDO_COMMAND, onRun);
  return null;
};

const renderContext = async (): Promise<{ onRun: () => void; store: TestStore }> => {
  const onRun = vi.fn();
  const { wrapper, store } = await createConsoleWrapper({ client: null });
  render(
    <Pluto.Context>
      <Undo onRun={onRun} />
    </Pluto.Context>,
    { wrapper },
  );
  return { onRun, store };
};

const setUndoKeys = (store: TestStore, keys: string[]): void => {
  act(() => {
    store.dispatch(Session.Shortcut.setKeys({ command: Shortcut.UNDO_COMMAND, keys }));
  });
};

// The context reads the OS of the host, so the keys have no Mod.
const press = (init: KeyboardEventInit): void => {
  act(() => {
    fireEvent.keyDown(document.body, init);
    fireEvent.keyUp(document.body, init);
  });
};

describe("Pluto.Context", () => {
  it("should run a command on the keys a person set for it", async () => {
    const { onRun, store } = await renderContext();
    setUndoKeys(store, ["Alt+F2"]);
    press({ key: "F2", code: "F2", altKey: true });
    expect(onRun).toHaveBeenCalledTimes(1);
  });

  it("should run no single key while single-key shortcuts are off", async () => {
    const { onRun, store } = await renderContext();
    setUndoKeys(store, ["R"]);
    press({ key: "r", code: "KeyR" });
    expect(onRun).toHaveBeenCalledTimes(1);
    act(() => {
      store.dispatch(Session.Shortcut.setSingleKeysDisabled(true));
    });
    press({ key: "r", code: "KeyR" });
    expect(onRun).toHaveBeenCalledTimes(1);
  });
});
