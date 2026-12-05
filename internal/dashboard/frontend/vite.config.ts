import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
export default defineConfig({
  plugins: [react()],
  server: {
    proxy: {
      "/admin/api": { target: "https://127.0.0.1:8444", secure: false },
    },
  },
});
