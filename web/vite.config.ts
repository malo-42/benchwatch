import { defineConfig } from "vitest/config";

// The dashboard is served by cmd/api from dist/, embedded with go:embed.
// In development, `npm run dev` serves it on :5173 and sends the API
// calls to cmd/api on :8080, so the session cookie works as in production.
export default defineConfig({
  build: {
    outDir: "dist",
    emptyOutDir: true,
    target: "es2022",
  },
  server: {
    port: 5173,
    strictPort: true,
    proxy: {
      "/api": "http://localhost:8080",
      "/auth": "http://localhost:8080",
    },
  },
  test: {
    include: ["src/**/*.test.ts"],
  },
});
