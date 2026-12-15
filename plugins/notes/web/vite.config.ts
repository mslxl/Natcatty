import { svelte } from "@sveltejs/vite-plugin-svelte";
import { defineConfig } from "vitest/config";
import { vditorPatch } from "./build/vditor-patch";

export default defineConfig(({ mode }) => ({
  root: ".",
  base: "./",
  resolve:
    mode === "test"
      ? {
          conditions: ["browser", "module", "development"],
        }
      : undefined,
  plugins: [vditorPatch(), svelte()],
  test: {
    setupFiles: ["./src/test/setup.ts"],
  },
  optimizeDeps: {
    exclude: ["vditor"],
  },
  build: {
    outDir: "../ui",
    emptyOutDir: true,
    assetsInlineLimit: 0,
    sourcemap: false,
    target: "es2020",
    cssCodeSplit: true,
    rollupOptions: {
      output: {
        entryFileNames: "assets/[name]-[hash].js",
        chunkFileNames: "assets/[name]-[hash].js",
        assetFileNames: "assets/[name]-[hash][extname]",
      },
    },
  },
}));
