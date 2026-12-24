import { defineConfig } from "vite";

// Builds the host page the browser tests load (host/) into dist-host/, which e2e/ui-host serves.
export default defineConfig({
  root: new URL("./host", import.meta.url).pathname,
  base: "/",
  build: { outDir: new URL("./dist-host", import.meta.url).pathname, emptyOutDir: true },
});
