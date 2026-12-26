import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { api, setAccessToken, setUnauthenticatedHandler } from "../api/client.js";
import type { SessionTokens, Whoami } from "../api/types.js";

interface AuthConfig {
  pickupEnabled: boolean;
}

interface SessionState {
  status: "boot" | "anon" | "authed";
  whoami: Whoami | null;
  login: (token: string) => Promise<void>;
  logout: () => Promise<void>;
}

const Ctx = createContext<SessionState | null>(null);

// The session surface is memory-only: the access token rides the
// Authorization header and expires server-side (15-minute TTL). No refresh
// or restore route exists — at expiry the next call 401s and the UI lands
// on the login screen; the timer below just flips it proactively.
let authConfig: AuthConfig = { pickupEnabled: true };

function loadAuthConfig(): void {
  fetch("/auth/config")
    .then((r) => (r.ok ? r.json() : null))
    .then((doc: AuthConfig | null) => {
      if (doc) authConfig = doc;
    })
    .catch(() => undefined);
}

export function SessionProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<SessionState["status"]>("anon");
  const [whoami, setWhoami] = useState<Whoami | null>(null);
  const expiryTimer = useRef<number | undefined>(undefined);

  const armExpiry = useCallback((expiresAt: string) => {
    window.clearTimeout(expiryTimer.current);
    const ttl = Date.parse(expiresAt) - Date.now();
    if (ttl <= 0) return;
    expiryTimer.current = window.setTimeout(() => {
      setAccessToken(null);
      setWhoami(null);
      setStatus("anon");
    }, ttl);
  }, []);

  const loadWhoami = useCallback(async (): Promise<boolean> => {
    try {
      const doc = await api<Whoami>("/v1/whoami", { noAuthRetry: true });
      setWhoami(doc);
      return true;
    } catch {
      return false;
    }
  }, []);

  useEffect(() => {
    loadAuthConfig();
    // A mid-session 401 is terminal: drop to the login screen rather than retry.
    setUnauthenticatedHandler(async () => {
      window.clearTimeout(expiryTimer.current);
      setAccessToken(null);
      setWhoami(null);
      setStatus("anon");
      return false;
    });
    return () => window.clearTimeout(expiryTimer.current);
  }, []);

  const login = useCallback(
    async (token: string) => {
      const doc = await api<SessionTokens>("/auth/login", {
        method: "POST",
        body: { token },
        noAuthRetry: true,
      });
      setAccessToken(doc.accessToken);
      armExpiry(doc.expiresAt);
      const ok = await loadWhoami();
      setStatus(ok ? "authed" : "anon");
      if (!ok) throw new Error("whoami failed after login");
    },
    [armExpiry, loadWhoami],
  );

  const logout = useCallback(async () => {
    try {
      await api("/auth/logout", { method: "POST", noAuthRetry: true });
    } finally {
      window.clearTimeout(expiryTimer.current);
      setAccessToken(null);
      setWhoami(null);
      setStatus("anon");
    }
  }, []);

  const value = useMemo<SessionState>(
    () => ({ status, whoami, login, logout }),
    [status, whoami, login, logout],
  );

  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

export function useSession(): SessionState {
  const v = useContext(Ctx);
  if (!v) throw new Error("useSession outside SessionProvider");
  return v;
}
