import { writeFileSync } from "node:fs";
import { resolve } from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

// The build goes straight into the Go package that embeds it (see
// docs/reference/web-app.md). Emptying that directory removes the
// .gitkeep that keeps it in Git, so put it back.
const outDir = resolve(import.meta.dirname, "../internal/web/dist");

export default defineConfig({
  plugins: [
    react(),
    tailwindcss(),
    {
      name: "keep-dist-gitkeep",
      apply: "build",
      closeBundle() {
        writeFileSync(resolve(outDir, ".gitkeep"), "");
      },
    },
  ],
  resolve: { alias: { "@": resolve(import.meta.dirname, "src") } },
  build: { outDir, emptyOutDir: true },
  server: {
    // `pnpm dev` forwards the service routes to a running `mantik web`.
    proxy: { "/v1": "http://127.0.0.1:40881" },
  },
  test: {
    environment: "jsdom",
    include: ["src/**/*.test.{ts,tsx}"],
  },
});
