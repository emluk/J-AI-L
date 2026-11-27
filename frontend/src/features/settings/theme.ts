import { useStore } from "../../stores/app";
import type { Settings } from "../../api/types";

export function applyTheme(pref: Settings["theme"]) {
  const dark = pref === "dark" || (pref === "system" && window.matchMedia("(prefers-color-scheme: dark)").matches);
  document.documentElement.classList.toggle("dark", dark);
  useStore.setState({ theme: dark ? "dark" : "light" });
}
