import { createContext, useContext, useMemo, useState, type ReactNode } from "react";
import { useSession } from "./session.jsx";

// Workspaces derive from the resolved role bindings in whoami — the server
// decides visibility; the picker renders the outcome.
interface WorkspaceState {
  workspaces: string[];
  selected: string;
  select: (name: string) => void;
}

const Ctx = createContext<WorkspaceState | null>(null);

let remembered = "";

export function WorkspaceProvider({ children }: { children: ReactNode }) {
  const { whoami } = useSession();
  const [picked, setPicked] = useState(remembered);

  const workspaces = useMemo(() => {
    const names = new Set<string>();
    for (const b of whoami?.bindings ?? []) {
      if (b.workspace) names.add(b.workspace);
    }
    return [...names].sort();
  }, [whoami]);

  const selected = workspaces.includes(picked) ? picked : (workspaces[0] ?? "");

  const value = useMemo<WorkspaceState>(
    () => ({
      workspaces,
      selected,
      select: (name: string) => {
        remembered = name;
        setPicked(name);
      },
    }),
    [workspaces, selected],
  );

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useWorkspace(): WorkspaceState {
  const v = useContext(Ctx);
  if (!v) throw new Error("useWorkspace outside WorkspaceProvider");
  return v;
}
