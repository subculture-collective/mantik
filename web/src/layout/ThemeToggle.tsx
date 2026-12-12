import { Monitor, Moon, Sun } from "lucide-react";
import { Button } from "@/components/ui/button";
import { useTheme, type ThemeChoice } from "@/lib/theme";

const next: Record<ThemeChoice, ThemeChoice> = { system: "light", light: "dark", dark: "system" };
const words: Record<ThemeChoice, string> = { system: "as the system", light: "light", dark: "dark" };

/** ThemeToggle steps through the system setting, light and dark. */
export function ThemeToggle() {
  const [choice, setChoice] = useTheme();
  const Icon = choice === "light" ? Sun : choice === "dark" ? Moon : Monitor;
  const label = `Theme: ${words[choice]}. Switch to ${words[next[choice]]}.`;
  return (
    <Button variant="ghost" size="icon" className="hover:bg-bar-active/20 hover:text-bar-foreground" aria-label={label} title={label} onClick={() => setChoice(next[choice])}>
      <Icon aria-hidden />
    </Button>
  );
}
