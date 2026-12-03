import { useState, type FormEvent } from "react";
import { useNavigate } from "react-router-dom";
import { Problem } from "../api/client.js";
import { ProblemBanner } from "../components/ProblemBanner.js";
import { useSession } from "../state/session.jsx";

export function LoginPage() {
  const { status, login } = useSession();
  const navigate = useNavigate();
  const [token, setToken] = useState("");
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<Problem | null>(null);

  if (status === "authed") {
    navigate("/", { replace: true });
    return null;
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true);
    setProblem(null);
    try {
      await login(token.trim());
      navigate("/", { replace: true });
    } catch (err) {
      setProblem(
        err instanceof Problem
          ? err
          : new Problem(0, "login-failed", err instanceof Error ? err.message : "Login failed"),
      );
    } finally {
      setBusy(false);
    }
  }

  return (
    <main id="main" className="login-main">
      <h1>Sign in to Weftplane Studio</h1>
      <form className="login-form" onSubmit={submit}>
        <h2>Core session pickup</h2>
        <p className="muted">
          Paste a Core-issued access token (15-minute TTL, obtained from Core directly or your
          identity provider). The token is held in memory only — it is never written to
          localStorage and never placed in a URL. Authorization is enforced server-side; this
          surface only renders outcomes.
        </p>
        <label htmlFor="pickup-token">Access token</label>
        <textarea
          id="pickup-token"
          rows={4}
          value={token}
          onChange={(e) => setToken(e.target.value)}
          autoComplete="off"
          spellCheck={false}
          required
        />
        <div className="login-actions">
          <button type="submit" disabled={busy || !token.trim()}>
            Sign in
          </button>
        </div>
      </form>
      {problem ? <ProblemBanner problem={problem} /> : null}
    </main>
  );
}
