// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { group } from "@synnaxlabs/client";
import { REQUEST_SIZE_LIMIT } from "@synnaxlabs/freighter";
import { uniqueName } from "@synnaxlabs/x/testutil";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it, onTestFinished, vi } from "vitest";

import { Schematic } from "@/feature/schematic";
import {
  client,
  createLegacySymbolFile,
  symbolNames,
} from "@/feature/schematic/testutil";
import { Notifications } from "@/platform/notifications";
import {
  createConsoleWrapper,
  fakePickedFile,
  installPortalRoot,
  interceptFilePicker,
} from "@/testutil";

const Picker = ({ group }: { group: group.Key }): ReactElement => {
  const pick = Schematic.Symbol.useImport();
  return (
    <>
      <button onClick={() => pick(group)}>Pick symbols</button>
      <Notifications.Feed notifications={[]} />
    </>
  );
};

const symbolFile = (name: string, size: number): File => {
  const json = createLegacySymbolFile(name);
  const pad = size - new TextEncoder().encode(json).byteLength;
  return fakePickedFile(`${name}.json`, json + " ".repeat(pad));
};

describe("Schematic.Symbol.useImport", () => {
  installPortalRoot();

  it.each(["client", "proxy"])(
    "should report a file the %s refuses and import its sibling at the limit",
    async (source) => {
      const group = await client.groups.create({
        scope: "schematic_symbol",
        name: uniqueName("symbols"),
      });
      const picker = interceptFilePicker();
      const { wrapper } = await createConsoleWrapper({ client });
      render(<Picker group={group.key} />, { wrapper });
      const kept = uniqueName("kept");
      const refused = uniqueName("refused");
      const uploads: string[] = [];
      const send = globalThis.fetch.bind(globalThis);
      const spy = vi
        .spyOn(globalThis, "fetch")
        .mockImplementation(async (input, init) => {
          const url = String(input instanceof Request ? input.url : input);
          if (url.includes("/imex/import")) {
            const reject = url.includes(refused);
            uploads.push(reject ? refused : kept);
            if (reject && source === "proxy")
              return new Response(null, { status: 413 });
          }
          return await send(input, init);
        });
      onTestFinished(() => spy.mockRestore());
      fireEvent.click(screen.getByText("Pick symbols"));
      await waitFor(() => expect(picker.lastInput()).toBeDefined());
      picker.selectFiles([
        symbolFile(
          refused,
          source === "client" ? REQUEST_SIZE_LIMIT + 1 : REQUEST_SIZE_LIMIT / 2,
        ),
        symbolFile(kept, REQUEST_SIZE_LIMIT),
      ]);
      await screen.findByText("Failed to import");
      await screen.findByText("Imported symbol");
      expect(await symbolNames(group.key)).toEqual([kept]);
      expect(uploads.sort()).toEqual(
        source === "client" ? [kept] : [kept, refused].sort(),
      );
      screen.getByText(`${refused}.json`);
      screen.getByText("The file is larger than the Core takes.");
      expect(screen.queryByText(/freighter|cannot reach|load failed/i)).toBeNull();
      expect(screen.queryByRole("button", { name: /try again/i })).toBeNull();
    },
  );
});
