// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Panel } from "@/platform/panel";
import { Session } from "@/session";

const NAMES: Record<Session.Nav.Page, string> = {
  settings: "Settings",
  library: "Library",
};

/**
 * Returns a function that opens the tab of a page in a draft of the user, or selects it
 * when a draft holds it. The tab shows the given section, at the item with the given
 * key, else the section the window showed last.
 */
export const useOpen = (
  page: Session.Nav.Page,
  section?: string,
  item?: string,
): (() => void) => {
  const openTab = Panel.useOpenTab();
  const dispatch = Session.useDispatch();
  const getShowsSection = Session.Nav.useGetShowsSection(page);
  return () => {
    const changesSection = section != null && !getShowsSection(section, item);
    if (section != null) dispatch(Session.Nav.selectSection({ page, section, item }));
    openTab(
      { variant: "view", type: page },
      { singleton: true, draft: { name: NAMES[page] } },
    );
    // The new section already changed the page, so the tab needs no flash.
    if (changesSection) dispatch(Session.Panel.endFlash({}));
  };
};
