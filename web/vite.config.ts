import path from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: { "@": path.resolve(__dirname, "./src") },
  },
  server: {
    port: 5173,
    proxy: {
      "/api": "http://127.0.0.1:52740",
      "/openapi.yaml": "http://127.0.0.1:52740",
      "/openapi.json": "http://127.0.0.1:52740",
    },
  },
  build: { outDir: "dist", emptyOutDir: true },
});
