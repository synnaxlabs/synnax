// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { renderThemed } from "@synnaxlabs/lyra/styletest";
import { clickInPage } from "@synnaxlabs/lyra/testutil";
import { type CrudeDataType, DataType } from "@synnaxlabs/x";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import type { RenderResult } from "vitest-browser-react";

import { Telem } from "@/telem";

describe("SelectDataType", () => {
  const onChange = vi.fn();

  const SelectWrapper = (props: {
    hideVariableDensity?: boolean;
    hideDataTypes?: CrudeDataType[];
  }) => {
    const [value, setValue] = useState("");
    const handleChange = (key: string) => {
      setValue(key);
      onChange(key);
    };
    return <Telem.SelectDataType value={value} onChange={handleChange} {...props} />;
  };

  const text = (c: RenderResult, value: string) => c.getByText(value, { exact: true });

  it("should render a selection trigger", async () => {
    const c = await renderThemed(<SelectWrapper />);
    await expect.element(text(c, "Data type")).toBeInTheDocument();
  });

  it("should display data types when opened", async () => {
    const c = await renderThemed(<SelectWrapper />);
    await clickInPage(text(c, "Data type"));
    await expect.element(text(c, "float64")).toBeInTheDocument();
    await expect.element(text(c, "int32")).toBeInTheDocument();
    await expect.element(text(c, "Timestamp")).toBeInTheDocument();
  });

  it("should hide a data type given by its name", async () => {
    const c = await renderThemed(<SelectWrapper hideDataTypes={["int32"]} />);
    await clickInPage(text(c, "Data type"));
    await expect.element(text(c, "float64")).toBeInTheDocument();
    await expect.element(text(c, "int32")).not.toBeInTheDocument();
  });

  it("should ignore a hidden data type that does not exist", async () => {
    const c = await renderThemed(<SelectWrapper hideDataTypes={["unknown"]} />);
    await clickInPage(text(c, "Data type"));
    await expect.element(text(c, "int32")).toBeInTheDocument();
  });

  it("should display the boolean data type as Boolean", async () => {
    const c = await renderThemed(<SelectWrapper />);
    await clickInPage(text(c, "Data type"));
    await expect.element(text(c, "Boolean")).toBeInTheDocument();
    await expect.element(text(c, "boolean")).not.toBeInTheDocument();
  });

  it("should display UUID and JSON in all caps", async () => {
    const c = await renderThemed(<SelectWrapper />);
    await clickInPage(text(c, "Data type"));
    await expect.element(text(c, "UUID")).toBeInTheDocument();
    await expect.element(text(c, "JSON")).toBeInTheDocument();
  });

  it("should call onChange when a data type is selected", async () => {
    onChange.mockClear();
    const c = await renderThemed(<SelectWrapper />);
    await clickInPage(text(c, "Data type"));
    await clickInPage(text(c, "float32"));
    expect(onChange).toHaveBeenCalledWith("float32");
  });

  it("should hide variable density types when hideVariableDensity is true", async () => {
    const c = await renderThemed(<SelectWrapper hideVariableDensity />);
    await clickInPage(text(c, "Data type"));
    await expect.element(text(c, "float64")).toBeInTheDocument();
    await expect.element(text(c, "String")).not.toBeInTheDocument();
    await expect.element(text(c, "JSON")).not.toBeInTheDocument();
  });

  it("should show a hidden data type that is selected", async () => {
    const c = await renderThemed(
      <Telem.SelectDataType value="video" onChange={onChange} />,
    );
    await expect.element(text(c, "Video")).toBeInTheDocument();
  });

  it("should hide video by default", async () => {
    const c = await renderThemed(<SelectWrapper />);
    await clickInPage(text(c, "Data type"));
    await expect.element(text(c, "float64")).toBeInTheDocument();
    await expect.element(text(c, "Video")).not.toBeInTheDocument();
  });

  it("should hide specific data types when hideDataTypes is provided", async () => {
    const c = await renderThemed(
      <SelectWrapper hideDataTypes={[DataType.FLOAT32, DataType.INT64]} />,
    );
    await clickInPage(text(c, "Data type"));
    await expect.element(text(c, "float64")).toBeInTheDocument();
    await expect.element(text(c, "float32")).not.toBeInTheDocument();
    await expect.element(text(c, "int64")).not.toBeInTheDocument();
  });
});
