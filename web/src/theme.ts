export const themes = ["light", "dark", "contrast"] as const;
export type Theme = (typeof themes)[number];

export const defaultTheme: Theme = window.matchMedia?.("(prefers-color-scheme: dark)").matches
  ? "dark"
  : "light";

export function applyTheme(theme: Theme): void {
  document.documentElement.dataset.theme = theme;
}
