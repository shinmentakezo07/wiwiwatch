import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    proxy: { '/api': 'http://localhost:8080' },
  },
  build: {
    // Embedded into the Go binary (internal/api/web/dist).
    outDir: '../internal/api/web/dist',
    emptyOutDir: true,
  },
})
