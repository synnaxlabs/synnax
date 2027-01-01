// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@synnaxlabs/lyra/dist/base.css";
import "@/main.css";

import { Theming } from "@synnaxlabs/lyra/theming";
import { isTauri } from "@tauri-apps/api/core";
import { type ReactElement, StrictMode } from "react";
import { createRoot } from "react-dom/client";

import { Menu } from "@/menu";
import { Native } from "@/native";
import { Panel } from "@/panel";
import { Window } from "@/window";

const openBridge = async (): Promise<Native.Bridge> => {
  if (!import.meta.env.DEV || isTauri()) return Native.tauri();
  const { pretendPage } = await import("@/native/testutil");
  return pretendPage(new URLSearchParams(window.location.search));
};

const root = document.getElementById("root");
if (root == null) throw new Error("the page has no root");

// The native side opens each surface at its own fragment.
const SURFACES: Record<string, () => ReactElement | null> = {
  "#menu": Menu,
  "#panel": Panel,
};

const Surface = SURFACES[window.location.hash] ?? Window;

createRoot(root).render(
  <StrictMode>
    <Theming.Provider>
      <Native.Provider bridge={await openBridge()}>
        <Surface />
      </Native.Provider>
    </Theming.Provider>
  </StrictMode>,
);
