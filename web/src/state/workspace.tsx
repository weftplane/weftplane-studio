import { createContext, useContext, useMemo, useState, type ReactNode } from "react";
import type { RoleBinding } from "../api/types.js";
import { useSession } from "./session.jsx";

// Workspaces derive from the resolved role bindings in whoami — the server
// decides visibility; the picker renders the outcome. API routes key on the
// workspace UUID, while the picker displays the human name.
export interface WorkspaceOption {
  id: string;
  name: string;
}

interface WorkspaceState {
  workspaces: WorkspaceOption[];
  selected: string;
  selectedName: string;
  select: (id: string) => void;
}

const Ctx = createContext<WorkspaceState | null>(null);

let remembered = "";

export function workspaceOptions(bindings: readonly RoleBinding[] | undefined): WorkspaceOption[] {
  const byId = new Map<string, WorkspaceOption>();
  for (const b of bindings ?? []) {
    if (b.scope !== "workspace") continue;
    const id = b.workspaceId || b.workspace;
    if (!id) continue;
    const name = b.workspace || b.workspaceId || id;
    if (!byId.has(id)) byId.set(id, { id, name });
  }
  return [...byId.values()].sort((a, b) => a.name.localeCompare(b.name) || a.id.localeCompare(b.id));
}

export function WorkspaceProvider({ children }: { children: ReactNode }) {
  const { whoami } = useSession();
  const [picked, setPicked] = useState(remembered);

  const workspaces = useMemo(() => workspaceOptions(whoami?.bindings), [whoami]);

  const selected = workspaces.some((w) => w.id === picked) ? picked : (workspaces[0]?.id ?? "");
  const selectedName = workspaces.find((w) => w.id === selected)?.name ?? "";

  const value = useMemo<WorkspaceState>(
    () => ({
      workspaces,
      selected,
      selectedName,
      select: (id: string) => {
        const match = workspaces.find((w) => w.id === id) ?? workspaces.find((w) => w.name === id);
        const next = match?.id ?? id;
        remembered = next;
        setPicked(next);
      },
    }),
    [workspaces, selected, selectedName],
  );

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useWorkspace(): WorkspaceState {
  const v = useContext(Ctx);
  if (!v) throw new Error("useWorkspace outside WorkspaceProvider");
  return v;
}
