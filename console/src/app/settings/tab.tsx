// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Icon } from "@synnaxlabs/lyra/icon";

import { Page } from "@/platform/page";
import { Panel } from "@/platform/panel";

const TAB_TYPE = "settings";

const TAB = {
  title: "Settings",
  Icon: Icon.Settings,
  iconKey: "gear",
  Name: Panel.createStaticTabName({ name: "Settings", icon: <Icon.Settings /> }),
  Content: Panel.lazyComponent(() => import("@/app/settings/Settings"), "Settings"),
} satisfies Panel.Tab;

export const TABS = { [TAB_TYPE]: TAB } satisfies Panel.Tabs;

/** The key of the License section. */
export const LICENSE_SECTION = "license";

/** The key of the Core section. */
export const SERVICE_SECTION = "service";

/** The key of the Disk space section. */
export const DISK_SPACE_SECTION = "disk_space";

/** The key of the Keyboard shortcuts section. */
export const KEYBOARD_SECTION = "keyboard";

/** Returns a function that opens the Settings tab. See {@link Page.useOpen}. */
export const useOpen = (section?: string): (() => void) =>
  Page.useOpen(TAB_TYPE, section);
