import { fileURLToPath } from "node:url";

import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vitest/config";

export default defineConfig({
  base: "./",
  plugins: [react(), tailwindcss()],
  server: {
    port: 5180,
    proxy: {
      "/api": {
        target: "http://127.0.0.1:7337",
        changeOrigin: false,
      },
    },
  },
  build: {
    outDir: fileURLToPath(
      new URL("../internal/web/static/dist", import.meta.url),
    ),
    emptyOutDir: true,
    sourcemap: false,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes("node_modules")) return undefined;
          if (/node_modules\/(react|react-dom|scheduler)\//.test(id)) {
            return "vendor-react";
          }
          if (
            /node_modules\/(motion|framer-motion|motion-dom|motion-utils)\//.test(
              id,
            )
          ) {
            return "vendor-motion";
          }
          if (/node_modules\/@dnd-kit\//.test(id)) {
            return "vendor-dnd";
          }
          if (
            /node_modules\/(react-resizable-panels|tailwind-merge|zustand|clsx)\//.test(
              id,
            )
          ) {
            return "vendor-ui";
          }
          return undefined;
        },
      },
    },
  },
  test: {
    environment: "jsdom",
    include: ["src/**/*.test.ts", "src/**/*.test.tsx"],
  },
});
