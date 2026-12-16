import fs from "node:fs";
import path from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig, type Plugin } from "vite";

const mock = process.env.VITE_MOCK === "1";
const backend = process.env.PANDA_BACKEND ?? "http://localhost:2480";

function mockServer(): Plugin {
  return {
    name: "panda-mock-server",
    apply: "serve",
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const url = new URL(req.url ?? "/", "http://localhost");
        if (url.pathname === "/mockServiceWorker.js") {
          res.setHeader("Content-Type", "text/javascript");
          res.end(
            fs.readFileSync(
              path.resolve(import.meta.dirname, "node_modules/msw/lib/mockServiceWorker.js"),
            ),
          );
          return;
        }
        if (url.pathname === "/auth/login") {
          const target = new URL(url.searchParams.get("return_to") ?? "/", "http://localhost");
          target.searchParams.set("mock", "default");
          res.statusCode = 302;
          res.setHeader("Location", target.pathname + target.search);
          res.end();
          return;
        }
        next();
      });
    },
  };
}

export default defineConfig({
  base: "/",
  plugins: [react(), tailwindcss(), ...(mock ? [mockServer()] : [])],
  resolve: {
    alias: { "@": path.resolve(import.meta.dirname, "src") },
  },
  build: {
    outDir: "dist",
    emptyOutDir: true,
    rollupOptions: {
      output: {
        manualChunks(id) {
          if (!id.includes("node_modules")) return undefined;
          if (/[\\/]node_modules[\\/](react|react-dom|scheduler)[\\/]/.test(id)) return "react";
          if (id.includes("@tanstack")) return "tanstack";
          if (/radix|sonner|input-otp|lucide-react|next-themes/.test(id)) return "ui";
          return undefined;
        },
      },
    },
  },
  server: {
    proxy: mock
      ? undefined
      : {
          "/api": backend,
          "/auth": backend,
          "/authorize": backend,
          "/mcp": backend,
          "/.well-known": backend,
        },
  },
});
