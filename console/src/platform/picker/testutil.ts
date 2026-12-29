// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { strings } from "@synnaxlabs/x";
import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { plural } from "pluralize";

/**
 * Searches the open picker of a resource, such as "secret", and returns the option of
 * the entry with the name once the search answers. Until then the list shows its first
 * page, which empties while the search runs, so a click on a row found there can select
 * nothing. Options pinned outside the list, such as "No secret", do not count.
 */
export const findOption = async (
  resourceName: string,
  name: string,
  term: string = name,
): Promise<HTMLElement> => {
  const search = await screen.findByPlaceholderText(
    `Search ${plural(resourceName)}...`,
  );
  fireEvent.change(search, { target: { value: term } });
  const dialog = search.closest<HTMLElement>('[role="dialog"]');
  if (dialog == null) throw new Error("no dialog holds the search field");
  const matches = (option: HTMLElement, text: string) =>
    option.textContent?.toLowerCase().includes(text.toLowerCase()) === true;
  return await waitFor(() => {
    const list = within(dialog).getByRole("listbox", {
      name: `Options for ${strings.capitalize(resourceName)}`,
    });
    const options = within(list).queryAllByRole("option");
    const option = options.find((o) => matches(o, name));
    if (option == null || !options.every((o) => matches(o, term)))
      throw new Error(`the search for ${term} has not answered`);
    return option;
  });
};
