// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Icon } from "@synnaxlabs/lyra/icon";
import type { FC } from "react";

/** A section of a page. The section list shows it by its icon and name. */
export interface Section {
  key: string;
  name: string;
  icon: Icon.ReactElement;
  Content: FC;
  /** What a user can do on the whole section, at the end of its title line. */
  Actions?: FC;
  /** Whether the content takes all the room of the page. Defaults to false. */
  fills?: boolean;
  /** Reports whether the user can use the section. The page hides it when false. */
  useVisible?: () => boolean;
}

/** A named run of sections in the section list, such as Console. */
export interface Group {
  key: string;
  name: string;
  sections: Section[];
}
