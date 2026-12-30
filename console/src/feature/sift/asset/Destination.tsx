// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { sift } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { useAsyncEffect } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Select } from "@synnaxlabs/lyra/select";
import { Status } from "@synnaxlabs/lyra/status";
import { Synnax } from "@synnaxlabs/pluto";
import { type deep, unique } from "@synnaxlabs/x";
import { type RefObject, useRef, useState } from "react";

import { list, type ListResult } from "@/feature/sift/asset/list";
import { Environment } from "@/feature/sift/environment";
import { Modals } from "@/platform/modals";

export interface DestinationProps extends Omit<
  Form.FieldProps<string>,
  "children" | "label" | "required"
> {
  /** The path of the Sift environment whose assets the field lists. */
  environmentPath: deep.Target<sift.environment.Key | undefined>;
}

/**
 * Picks the Sift environment, and an asset from the ones the environment can see. A
 * new asset needs the explicit "Create asset" action. The asset starts at the asset of
 * the environment's newest upload, and starts there again when this user picks another
 * environment. A pick by another client of the same form does not move the asset.
 */
export const Destination = ({ environmentPath, ...rest }: DestinationProps) => {
  const picked = useRef(false);
  return (
    <>
      <Environment.Select
        onChange={(_, { set }) => {
          picked.current = true;
          set(rest.path, "");
        }}
      />
      <Field {...rest} environmentPath={environmentPath} picked={picked} />
    </>
  );
};

interface FieldProps extends DestinationProps {
  /** True from this user's pick of an environment until the field lists its assets. */
  picked: RefObject<boolean>;
}

// The upload form holds an empty key until the user picks an environment.
const present = (key: string | undefined): key is string => key != null && key !== "";

type ListState = "listing" | "failed" | "listed";

const EMPTY_CONTENT: Record<ListState, string> = {
  listing: "Listing assets",
  failed: "Failed to list assets",
  listed: "No assets in Sift",
};

const Field = ({ environmentPath, picked, ...rest }: FieldProps) => {
  const client = Synnax.use();
  const handleError = Status.useErrorHandler();
  const environmentKey = Form.useFieldValue(environmentPath);
  const { get, set, mode } = Form.useContext();
  const [assets, setAssets] = useState<string[]>([]);
  const [listState, setListState] = useState<ListState>("listing");
  const listed = useRef(false);
  const rename = Modals.useRename();
  useAsyncEffect(
    async (signal) => {
      setAssets([]);
      setListState("listing");
      if (client == null || !present(environmentKey) || mode === "preview") return;
      handleError(async () => {
        let res: ListResult;
        try {
          res = await list(client, environmentKey);
        } catch (e) {
          // A failure after the user moved to another environment or closed the form is
          // stale.
          if (signal.aborted) return;
          setListState("failed");
          handleError(e, "Failed to list Sift assets");
          return;
        }
        if (signal.aborted) return;
        setAssets(res.assets);
        setListState("listed");
        const fill = !listed.current || picked.current;
        listed.current = true;
        picked.current = false;
        if (fill && get<string>(rest.path).value === "") set(rest.path, res.last);
      }, "Failed to list Sift assets");
    },
    [client, environmentKey, mode],
  );
  return (
    <Form.Field<string> {...rest} label="Asset">
      {({ value, onChange, preview }) => (
        <Flex.Box x gap="small" grow>
          <Select.Simple<string>
            value={value}
            onChange={onChange}
            preview={preview}
            resourceName="asset"
            emptyContent={
              listState === "listed" && assets.length > 0
                ? "No matching assets"
                : EMPTY_CONTENT[listState]
            }
            disabled={!present(environmentKey)}
            grow
          >
            {unique
              .unique([...assets, value])
              .filter((a) => a !== "")
              .map((a) => (
                <Select.Item key={a} itemKey={a}>
                  {a}
                </Select.Item>
              ))}
          </Select.Simple>
          {preview !== true && (
            <Button.Button
              variant="outlined"
              disabled={!present(environmentKey)}
              onClick={() =>
                handleError(async () => {
                  const name = await rename({
                    title: "Create asset",
                    label: "Asset name",
                    action: "Create",
                    icon: <Icon.Logo.Sift />,
                  });
                  if (name == null) return;
                  const trimmed = name.trim();
                  if (trimmed !== "") onChange(trimmed);
                }, "Failed to name the new asset")
              }
            >
              <Icon.Add />
              Create asset
            </Button.Button>
          )}
        </Flex.Box>
      )}
    </Form.Field>
  );
};
