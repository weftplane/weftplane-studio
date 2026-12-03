import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from "react";
import { createDraft, getDraft, getRevision, listCatalog, listDrafts, saveRevision } from "../api/studio.js";
import { Problem } from "../api/client.js";
import type {
  ArtifactKind,
  CatalogEntry,
  Digest,
  Draft,
  DraftValues,
  RevisionBody,
} from "../api/types.js";
import { encodeValueEntry, parseValueEntry, type ValueType } from "../lib/values.js";
import { useWorkspace } from "./workspace.jsx";

interface DraftState {
  draft: Draft | null;
  // Working copy of the definition: the latest revision's body, edited in
  // memory. The Draft record itself carries no definition members — every
  // save forks a new immutable revision and the response becomes the new
  // working copy.
  body: RevisionBody | null;
  loading: boolean;
  saving: boolean;
  problem: Problem | null;
  addFromCatalog: (entry: CatalogEntry) => void;
  removePiece: (kind: ArtifactKind, name: string) => void;
  hasPiece: (kind: ArtifactKind, name: string) => boolean;
  setName: (name: string) => void;
  setInstructions: (text: string) => void;
  setValue: (key: string, value: string) => void;
  addValue: (key: string, type: ValueType, value: string) => void;
  removeValue: (key: string) => void;
  catalogEntry: (kind: ArtifactKind, name: string) => CatalogEntry | undefined;
  save: () => Promise<RevisionBody | null>;
  reload: () => Promise<void>;
}

const Ctx = createContext<DraftState | null>(null);

type ReferralListKey = "tools" | "skills" | "prompts" | "subAgents";

function listFor(kind: ArtifactKind): ReferralListKey {
  switch (kind) {
    case "tool":
    case "mcp": // mcp referrals ride the tools list of the definition
      return "tools";
    case "skill":
      return "skills";
    case "prompt":
      return "prompts";
    case "subAgent":
      return "subAgents";
  }
}

export function DraftProvider({ children }: { children: ReactNode }) {
  const { selected } = useWorkspace();
  const [draft, setDraft] = useState<Draft | null>(null);
  const [body, setBody] = useState<RevisionBody | null>(null);
  const [catalog, setCatalog] = useState<CatalogEntry[]>([]);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [problem, setProblem] = useState<Problem | null>(null);

  const reload = useCallback(async () => {
    setLoading(true);
    try {
      const doc = await listDrafts(selected);
      setProblem(null);
      const next = doc.items[0] ?? null;
      setDraft(next);
      if (next && next.revision >= 1) {
        setBody(await getRevision(selected, next.id, next.revision));
      } else {
        setBody(null);
      }
      if (catalog.length === 0) {
        try {
          setCatalog((await listCatalog(selected)).items);
        } catch {
          // Curation badges are decorative; a catalog outage must not block editing.
        }
      }
    } catch (err) {
      setProblem(err instanceof Problem ? err : new Problem(0, "draft-load", String(err)));
    } finally {
      setLoading(false);
    }
  }, [selected, catalog.length]);

  useEffect(() => {
    if (selected) void reload();
  }, [selected, reload]);

  const mutate = useCallback((fn: (b: RevisionBody) => RevisionBody) => {
    setBody((b) => (b ? fn(b) : b));
  }, []);

  const addFromCatalog = useCallback(
    (entry: CatalogEntry) => {
      mutate((b) => {
        if (!entry.latest) return b;
        const listKey = listFor(entry.kind);
        const list = b.base[listKey] as { name: string }[];
        if (list.some((r) => r.name === entry.name)) return b;
        const referral: { kind: ArtifactKind; name: string; digest: Digest } = {
          kind: entry.kind,
          name: entry.name,
          digest: entry.latest.digest,
        };
        return {
          ...b,
          base: { ...b.base, [listKey]: [...list, referral] },
          pieces: [
            ...b.pieces,
            {
              kind: entry.kind,
              name: entry.name,
              digest: entry.latest.digest,
              resolved_at: new Date().toISOString(),
              policy_state: entry.latest.policy_state,
            },
          ],
        };
      });
    },
    [mutate],
  );

  const removePiece = useCallback(
    (kind: ArtifactKind, name: string) => {
      mutate((b) => {
        const listKey = listFor(kind);
        return {
          ...b,
          base: { ...b.base, [listKey]: (b.base[listKey] as { name: string }[]).filter((r) => r.name !== name) },
          pieces: b.pieces.filter((p) => !(p.kind === kind && p.name === name)),
        };
      });
    },
    [mutate],
  );

  const hasPiece = useCallback(
    (kind: ArtifactKind, name: string) => Boolean(body?.pieces.some((p) => p.kind === kind && p.name === name)),
    [body],
  );

  const setName = useCallback(
    (name: string) => {
      setDraft((d) => (d ? { ...d, name } : d));
      mutate((b) => ({ ...b, name }));
    },
    [mutate],
  );

  const setInstructions = useCallback(
    (text: string) => mutate((b) => ({ ...b, base: { ...b.base, instructions: { inline: text } } })),
    [mutate],
  );

  const setValue = useCallback(
    (key: string, value: string) =>
      mutate((b) => {
        const existing = b.values[key];
        const type = existing !== undefined ? parseValueEntry(key, existing).type : "plain";
        return { ...b, values: { ...b.values, [key]: encodeValueEntry({ key, type, value }) } };
      }),
    [mutate],
  );

  const addValue = useCallback(
    (key: string, type: ValueType, value: string) =>
      mutate((b) => ({ ...b, values: { ...b.values, [key]: encodeValueEntry({ key, type, value }) } })),
    [mutate],
  );

  const removeValue = useCallback(
    (key: string) =>
      mutate((b) => {
        const values: DraftValues = { ...b.values };
        delete values[key];
        return { ...b, values };
      }),
    [mutate],
  );

  const catalogEntry = useCallback(
    (kind: ArtifactKind, name: string) => catalog.find((e) => e.kind === kind && e.name === name),
    [catalog],
  );

  const save = useCallback(async (): Promise<RevisionBody | null> => {
    if (!draft || !body) return null;
    setSaving(true);
    setProblem(null);
    try {
      const next = await saveRevision(selected, draft.id, {
        name: draft.name,
        base: body.base,
        values: body.values,
      });
      setBody(next);
      const doc = await getDraft(selected, draft.id);
      setDraft(doc);
      return next;
    } catch (err) {
      setProblem(err instanceof Problem ? err : new Problem(0, "draft-save", String(err)));
      return null;
    } finally {
      setSaving(false);
    }
  }, [draft, body, selected]);

  const value = useMemo<DraftState>(
    () => ({
      draft,
      body,
      loading,
      saving,
      problem,
      addFromCatalog,
      removePiece,
      hasPiece,
      setName,
      setInstructions,
      setValue,
      addValue,
      removeValue,
      catalogEntry,
      save,
      reload,
    }),
    [draft, body, loading, saving, problem, addFromCatalog, removePiece, hasPiece, setName, setInstructions, setValue, addValue, removeValue, catalogEntry, save, reload],
  );

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useDraft(): DraftState {
  const v = useContext(Ctx);
  if (!v) throw new Error("useDraft outside DraftProvider");
  return v;
}

export { createDraft };
