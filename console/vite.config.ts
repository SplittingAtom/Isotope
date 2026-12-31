import { readFileSync } from "node:fs";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import type { Plugin } from "vite";
import { defineConfig } from "vitest/config";

const fonts = ["inter", "outfit", "jetbrains-mono"];

/** The fonts may be passed on only together with their licence. */
const fontLicences: Plugin = {
  name: "font-licences",
  generateBundle() {
    for (const font of fonts) {
      const source = readFileSync(new URL(`node_modules/@fontsource-variable/${font}/LICENSE`, import.meta.url), "utf8");
      this.emitFile({ type: "asset", fileName: `licences/${font}.txt`, source });
    }
  },
};

export default defineConfig({
  plugins: [react(), tailwindcss(), fontLicences],
  build: {
    license: { fileName: "licences/libraries.md" },
    // The content security policy allows no data: addresses for scripts, styles and fonts.
    assetsInlineLimit: 0,
    chunkSizeWarningLimit: 1500,
  },
  // For "npm run dev", with an API server on this machine.
  server: { proxy: { "/api": process.env.ISOTOPE_API ?? "http://127.0.0.1:8080" } },
  test: { environment: "jsdom", setupFiles: "src/test-setup.ts", include: ["src/**/*.test.{ts,tsx}"] },
});
