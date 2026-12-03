// @vitest-environment jsdom
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { DiffTable } from "../routes/Revisions.js";
import { diffRevisions } from "../lib/diff.js";
import { revision6, revision7 } from "../mocks/fixtures.js";

describe("DiffTable", () => {
  afterEach(cleanup);

  it("renders changed paths with before and after values", () => {
    const rows = diffRevisions(revision6, revision7);
    render(<DiffTable rows={rows} before={revision6} after={revision7} />);
    const instructionCell = screen.getByText("base.instructions.inline");
    expect(instructionCell.closest("tr")?.className).toBe("diff-changed");
    expect(screen.getByText("revision")).toBeTruthy();
    expect(screen.getByText("revisionHash")).toBeTruthy();
  });

  it("renders an empty state for identical revisions", () => {
    render(<DiffTable rows={[]} before={revision7} after={revision7} />);
    expect(screen.getByText("Identical content.")).toBeTruthy();
  });
});
