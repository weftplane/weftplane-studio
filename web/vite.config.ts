import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";

// The dev server injects an inline react-refresh preamble and <style> tags,
// which the shipped strict policy would reject. Serve mode swaps in a relaxed
// policy; the built artifact keeps the strict meta from index.html.
const DEV_CSP =
  "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; " +
  "img-src 'self' data:; font-src 'self'; connect-src 'self' ws:; object-src 'none'";

function devCspOnly(): Plugin {
  return {
    name: "dev-csp-only",
    apply: "serve",
    transformIndexHtml(html) {
      return html.replace(/content="default-src 'none';[^"]*"/, `content="${DEV_CSP}"`);
    },
  };
}

export default defineConfig({
  plugins: [react(), devCspOnly()],
  server: {
    port: 5173,
    proxy: {
      "/auth": "http://localhost:9447",
      "/v1": "http://localhost:9447",
      "/csp-report": "http://localhost:9447",
    },
  },
  build: {
    sourcemap: false,
    rollupOptions: {
      output: {
        // Rolldown (vite 8) only accepts the function form.
        manualChunks(id: string) {
          if (id.includes("node_modules/react") || id.includes("node_modules/scheduler")) return "vendor";
          return undefined;
        },
      },
    },
  },
});
