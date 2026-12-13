import { useState } from "react";

const themeStorageKey = "tab2api-theme";
type Theme = "dark" | "light";

function initialTheme(): Theme {
  try {
    return localStorage.getItem(themeStorageKey) === "dark" ? "dark" : "light";
  } catch {
    return "light";
  }
}

export function useTheme() {
  const [theme, setTheme] = useState(initialTheme);

  function toggleTheme() {
    const next = theme === "dark" ? "light" : "dark";
    setTheme(next);
    try {
      localStorage.setItem(themeStorageKey, next);
    } catch {
      // The current window still uses the selected theme when storage is unavailable.
    }
  }

  return { theme, toggleTheme };
}
