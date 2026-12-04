// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Triggers } from "@synnaxlabs/lyra/triggers";

import { Schematic } from "@/feature/schematic";
import { Session } from "@/session";

const PREVENT_DEFAULT_ON: Triggers.Trigger[] = [
  // The palette keys print where no active area runs them, such as under a modal.
  ["Control", "P"],
  ["Control", "Shift", "P"],
  ["Control", "MouseLeft"],
  // Browsers bind Ctrl+G to find next and Ctrl+Shift+G to find previous.
  Triggers.GROUP,
  Triggers.UNGROUP,
  // Chrome binds Cmd+Option+C to inspect elements.
  ...Object.values(Schematic.PROPERTIES_TRIGGERS),
];

// Browsers act on these before the page sees them, so no hint may advertise them.
const BROWSER_RESERVED: Triggers.Trigger[] = [
  ["Control", "T"],
  ["Control", "Shift", "T"],
  ["Control", "N"],
  ["Control", "Shift", "N"],
  ["Control", "W"],
  ["Control", "Shift", "W"],
  ["Control", "Tab"],
  ["Control", "Shift", "Tab"],
];

const createProviderProps = (
  engine: Session.Runtime.Engine,
): Triggers.ProviderProps => ({
  preventDefaultOn: PREVENT_DEFAULT_ON,
  preventDefaultOptions: { double: true },
  reserved: engine === "tauri" ? [] : BROWSER_RESERVED,
});

export const PROVIDER_PROPS = createProviderProps(Session.Runtime.ENGINE);

const ESCAPE_TRIGGERS: Triggers.Trigger[] = [Triggers.ESCAPE];

export const use = (): void => {
  const sessionDispatch = Session.useDispatch();
  const getIsOverlaid = Session.Panel.useGetIsOverlaid();
  Triggers.use({
    triggers: ESCAPE_TRIGGERS,
    double: true,
    callback: ({ stage }: Triggers.UseEvent) => {
      if (stage !== "start" || !getIsOverlaid()) return;
      sessionDispatch(Session.Panel.stopOverlaying({}));
    },
  });
};
