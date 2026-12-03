import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { BrowserRouter } from "react-router-dom";
import { App } from "./App.js";
import { applyTheme, defaultTheme } from "./theme.js";
import { installMockFetch } from "./mocks/mockFetch.js";
import "./styles.css";

// Demo mode: serve the mock API surface in place of studio-api
// (VITE_STUDIO_MOCKS=1 npm run dev). Never enabled by default.
if (import.meta.env.VITE_STUDIO_MOCKS === "1") {
  installMockFetch();
}

applyTheme(defaultTheme);

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <BrowserRouter>
      <App />
    </BrowserRouter>
  </StrictMode>,
);
