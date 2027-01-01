// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { useNow, useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { useMemoDeepEqual } from "@synnaxlabs/lyra/memo";
import { TimeSpan, type TimeStamp } from "@synnaxlabs/x";
import { useEffect } from "react";

import { Action } from "@/action";
import { listEntries } from "@/menu/entries";
import { Native } from "@/native";

const nextSecond = (now: TimeStamp): TimeStamp => now.add(TimeSpan.SECOND);

/** What a click on the icon opens on macOS. The system draws it, so the page is empty. */
export const Menu = (): null => {
  const { showMenu, watchMenu } = Native.useBridge();
  const core = Native.useCore();
  const now = useNow(nextSecond);
  const entries = useMemoDeepEqual(listEntries(core, now));
  useEffect(() => showMenu(entries), [showMenu, entries]);
  const pickRef = useSyncedRef(Action.usePick());
  useEffect(() => watchMenu((key) => pickRef.current(key)), [watchMenu, pickRef]);
  Action.useFailureAlert();
  return null;
};
