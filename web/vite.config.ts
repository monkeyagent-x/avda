import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
export default defineConfig({
  base: process.env.AVDA_WEB_BASE || "/",
  plugins: [react(), tailwindcss()],
  build: { rollupOptions: { output: { manualChunks: {
    "ui-primitives": ["@base-ui/react/button", "@base-ui/react/input", "@base-ui/react/checkbox", "@base-ui/react/radio", "@base-ui/react/radio-group", "@base-ui/react/select"],
    "feedback-motion": ["sonner", "framer-motion"],
  } } } },
  server: { proxy: { "/api": { target: "http://127.0.0.1:8787", changeOrigin: false } } },
});
