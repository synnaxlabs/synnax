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
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";

import { Core } from "@/core";
import { Native } from "@/native";
import { Panel } from "@/panel";
import { Window } from "@/window";

/** A browser has no Core to show, so its address names the condition to pretend. */
const pretend = (): Native.Bridge => {
  const name = new URLSearchParams(window.location.search).get("condition");
  const { data } = Core.conditionZ.safeParse(name);
  return Native.pretend(Native.pretendSnapshot(data));
};

const root = document.getElementById("root");
if (root == null) throw new Error("the page has no root");

// The native side opens each surface at its own fragment.
const Surface = window.location.hash === "#panel" ? Panel : Window;

createRoot(root).render(
  <StrictMode>
    <Theming.Provider>
      <Native.Provider bridge={isTauri() ? Native.tauri() : pretend()}>
        <Surface />
      </Native.Provider>
    </Theming.Provider>
  </StrictMode>,
);
