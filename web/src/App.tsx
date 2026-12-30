import { Navigate, Route, Routes } from "react-router-dom";
import { CatalogPage } from "./routes/Catalog.js";
import { ComposePage } from "./routes/Compose.js";
import { EvalSetsPage } from "./routes/EvalSets.js";
import { LoginPage } from "./routes/Login.js";
import { RevisionsPage } from "./routes/Revisions.js";
import { RunsPage } from "./routes/Runs.js";
import { WorkflowsPage } from "./routes/Workflows.js";
import { DraftProvider } from "./state/draft.jsx";
import { SessionProvider, useSession } from "./state/session.jsx";
import { WorkspaceProvider, useWorkspace } from "./state/workspace.jsx";

function Shell({ children }: { children: React.ReactNode }) {
  const { whoami, logout } = useSession();
  const workspace = useWorkspace();
  return (
    <div className="shell">
      <a href="#main" className="skip-link">
        Skip to content
      </a>
      <header className="topbar">
        <span className="brand">
          weftplane <span className="brand-sub">studio</span>
        </span>
        <label htmlFor="ws-picker" className="visually-hidden">
          Workspace
        </label>
        <select
          id="ws-picker"
          value={workspace.selected}
          onChange={(e) => workspace.select(e.target.value)}
          disabled={workspace.workspaces.length === 0}
        >
          {workspace.workspaces.length === 0 ? <option value="">no workspaces visible</option> : null}
          {workspace.workspaces.map((w) => (
            <option key={w.id} value={w.id}>
              {w.name}
            </option>
          ))}
        </select>
        <nav aria-label="Primary">
          <a href="/catalog">Catalog</a>
          <a href="/compose">Compose</a>
          <a href="/revisions">Revisions</a>
          <a href="/eval-sets">Eval sets</a>
          <a href="/runs">Runs</a>
          <a href="/workflows">Workflows</a>
        </nav>
        <div className="topbar-right">
          <span className="muted">{whoami?.principal?.displayName || whoami?.principal?.email}</span>
          <button type="button" onClick={() => void logout()}>
            Sign out
          </button>
        </div>
      </header>
      <main id="main">{children}</main>
    </div>
  );
}

function Guarded({ children }: { children: React.ReactNode }) {
  const { status } = useSession();
  if (status === "anon") return <Navigate to="/login" replace />;
  if (status === "boot") {
    return (
      <div className="boot">
        <p aria-live="polite">Restoring session…</p>
      </div>
    );
  }
  return (
    <WorkspaceProvider>
      <DraftProvider>
        <Shell>{children}</Shell>
      </DraftProvider>
    </WorkspaceProvider>
  );
}

export function App() {
  return (
    <SessionProvider>
      <Routes>
        <Route path="/login" element={<LoginPage />} />
        <Route
          path="/catalog"
          element={
            <Guarded>
              <CatalogPage />
            </Guarded>
          }
        />
        <Route
          path="/compose"
          element={
            <Guarded>
              <ComposePage />
            </Guarded>
          }
        />
        <Route
          path="/revisions"
          element={
            <Guarded>
              <RevisionsPage />
            </Guarded>
          }
        />
        <Route
          path="/eval-sets"
          element={
            <Guarded>
              <EvalSetsPage />
            </Guarded>
          }
        />
        <Route
          path="/runs"
          element={
            <Guarded>
              <RunsPage />
            </Guarded>
          }
        />
        <Route
          path="/workflows"
          element={
            <Guarded>
              <WorkflowsPage />
            </Guarded>
          }
        />
        <Route path="*" element={<Navigate to="/catalog" replace />} />
      </Routes>
    </SessionProvider>
  );
}
