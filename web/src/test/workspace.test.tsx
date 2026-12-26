// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { RoleBinding, Whoami } from "../api/types.js";

const session = vi.hoisted(() => ({ whoami: null as Whoami | null }));
vi.mock("../state/session.jsx", () => ({
  useSession: () => ({ whoami: session.whoami }),
}));

import { WorkspaceProvider, useWorkspace, workspaceOptions } from "../state/workspace.jsx";

const ACME_ID = "11111111-1111-7111-8111-111111111111";
const BETA_ID = "22222222-2222-7222-8222-222222222222";
const subject = { type: "user", id: "u-ada" };

function binding(workspace: string | undefined, workspaceId?: string): RoleBinding {
  return { scope: "workspace", workspace, workspaceId, role: { name: "author" }, subject };
}

function Probe() {
  const ws = useWorkspace();
  return (
    <div>
      <output data-testid="selected">{ws.selected}</output>
      <output data-testid="name">{ws.selectedName}</output>
      <output data-testid="options">{ws.workspaces.map((w) => `${w.id}:${w.name}`).join(",")}</output>
      <button type="button" onClick={() => ws.select(BETA_ID)}>
        beta by id
      </button>
      <button type="button" onClick={() => ws.select("acme")}>
        acme by name
      </button>
    </div>
  );
}

describe("workspace options", () => {
  afterEach(cleanup);
  beforeEach(() => {
    session.whoami = null;
  });

  it("derives UUID ids with display names and legacy fallbacks", () => {
    const options = workspaceOptions([
      binding("acme", ACME_ID),
      binding("acme", ACME_ID),
      binding("legacy"),
      binding(undefined, BETA_ID),
    ]);
    expect(options).toContainEqual({ id: ACME_ID, name: "acme" });
    expect(options).toContainEqual({ id: "legacy", name: "legacy" });
    expect(options).toContainEqual({ id: BETA_ID, name: BETA_ID });
    expect(options).toHaveLength(3);
  });

  it("ignores non-workspace scopes and empty values", () => {
    const options = workspaceOptions([
      binding("acme", ACME_ID),
      { ...binding("acme", BETA_ID), scope: "project" },
      binding("", ""),
    ]);
    expect(options).toEqual([{ id: ACME_ID, name: "acme" }]);
  });

  it("uses the UUID as selected while exposing display names", () => {
    session.whoami = {
      principal: { type: "user", id: "u-ada" },
      bindings: [binding("beta", BETA_ID), binding("acme", ACME_ID)],
    };
    render(
      <WorkspaceProvider>
        <Probe />
      </WorkspaceProvider>,
    );

    expect(screen.getByTestId("selected").textContent).toBe(ACME_ID);
    expect(screen.getByTestId("name").textContent).toBe("acme");
    expect(screen.getByTestId("options").textContent).toBe(`${ACME_ID}:acme,${BETA_ID}:beta`);

    fireEvent.click(screen.getByText("beta by id"));
    expect(screen.getByTestId("selected").textContent).toBe(BETA_ID);
    expect(screen.getByTestId("name").textContent).toBe("beta");

    fireEvent.click(screen.getByText("acme by name"));
    expect(screen.getByTestId("selected").textContent).toBe(ACME_ID);
    expect(screen.getByTestId("name").textContent).toBe("acme");
  });

  it("stays empty when no workspace bindings are visible", () => {
    session.whoami = { principal: { type: "user", id: "u-ada" }, bindings: [] };
    render(
      <WorkspaceProvider>
        <Probe />
      </WorkspaceProvider>,
    );
    expect(screen.getByTestId("selected").textContent).toBe("");
    expect(screen.getByTestId("name").textContent).toBe("");
    expect(screen.getByTestId("options").textContent).toBe("");
  });
});
