// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { icd } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { Tree } from "@synnaxlabs/lyra/tree";
import type { deep, http } from "@synnaxlabs/x";
import type { ReactNode } from "react";

import { Server } from "@/feature/http/server";
import { ICD } from "@/platform/icd";
import { Task } from "@/platform/task";

export interface EndpointLabelProps {
  /** The ICD of the endpoint. Absent while the endpoint has none. */
  icdKey?: icd.Key;
  /** The write of the request message of the endpoint, whose bindings fill its path. */
  request?: icd.WriteMessage;
}

// The API-docs convention: each method gets its own hue.
const METHOD_COLORS: Partial<Record<http.Method, string>> = {
  GET: "var(--pluto-secondary-z)",
  POST: "var(--pluto-warning-z)",
  PUT: "var(--pluto-primary-z)",
  PATCH: "var(--pluto-success-z)",
};

/** @returns the path of an endpoint, or a stand-in for an empty one. */
export const endpointName = (path: string): string =>
  path === "" ? "New endpoint" : path;

/**
 * Names an endpoint by the address of its request: the method, and the path of its
 * request message, which an enclosing ICD.WithFormats opens, with each path parameter
 * filled from the bindings of the endpoint, else from its default. A path parameter
 * with neither stays as {name}. An empty path reads as a new endpoint.
 */
export const EndpointLabel = ({ icdKey, request }: EndpointLabelProps) => {
  const message = ICD.useMessage(icdKey ?? "", request?.message ?? "");
  const { method, path } = Server.requestOf(message ?? undefined, request?.bindings);
  return (
    <Task.Views.ItemLabel
      kind={method}
      kindColor={METHOD_COLORS[method]}
      color={path === "" ? 8 : 10}
    >
      {endpointName(path)}
    </Task.Views.ItemLabel>
  );
};

export interface EndpointItemProps
  extends Tree.ItemRenderProps<string>, EndpointLabelProps {
  /** The endpoint's form path. */
  path: deep.Path<{ disabled: boolean }>;
  /** Marks before the checkbox, such as a problem with the message. */
  children?: ReactNode;
}

/** An endpoint in the tree of a task, with the checkbox that switches it on and off. */
export const EndpointItem = ({
  path,
  icdKey,
  request,
  children,
  ...props
}: EndpointItemProps) => {
  const disabled = Form.useFieldValue(path.disabled, { optional: true });
  if (disabled == null) return null;
  return (
    <Task.Views.TreeGroupItem
      {...props}
      label={<EndpointLabel icdKey={icdKey} request={request} />}
      off={disabled}
    >
      {children}
      <Task.EnabledCheckbox path={path.disabled} />
    </Task.Views.TreeGroupItem>
  );
};
