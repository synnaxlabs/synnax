// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import type { ReactElement } from "react";

import { SEARCH_LIST_ITEMS } from "@/app/search/items";
import { LinkedList } from "@/app/search/LinkedList";
import { Search } from "@/feature/search";
import type { Palette } from "@/platform/palette";
import { Session } from "@/session";

export const List = (props: Palette.ListProps<resource.Resource>): ReactElement =>
  Session.Linked.useOption() === "today" ? (
    <Search.List items={SEARCH_LIST_ITEMS} {...props} />
  ) : (
    <LinkedList {...props} />
  );
