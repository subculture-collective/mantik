// Light and dark themes. The page follows the system setting until the
// toggle picks one; the choice is kept in this browser only.
import { useEffect, useState } from "react";

export type ThemeChoice = "system" | "light" | "dark";

const key = "mantik-theme";
const darkQuery = "(prefers-color-scheme: dark)";

export function storedTheme(): ThemeChoice {
  try {
    const v = localStorage.getItem(key);
    return v === "light" || v === "dark" ? v : "system";
  } catch {
    return "system";
  }
}

/** applyTheme sets data-theme on <html>, which the stylesheet reads. */
export function applyTheme(choice: ThemeChoice) {
  const dark = choice === "dark" || (choice === "system" && window.matchMedia?.(darkQuery).matches === true);
  document.documentElement.dataset.theme = dark ? "dark" : "light";
}

export function useTheme(): [ThemeChoice, (c: ThemeChoice) => void] {
  const [choice, setChoice] = useState(storedTheme);
  useEffect(() => {
    applyTheme(choice);
    try {
      if (choice === "system") localStorage.removeItem(key);
      else localStorage.setItem(key, choice);
    } catch {
      // Private windows may refuse storage; the choice lasts for this page.
    }
    if (choice !== "system" || !window.matchMedia) return;
    const media = window.matchMedia(darkQuery);
    const follow = () => applyTheme("system");
    media.addEventListener("change", follow);
    return () => media.removeEventListener("change", follow);
  }, [choice]);
  return [choice, setChoice];
}
