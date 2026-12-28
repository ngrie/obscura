import { appendFileSync, readFileSync, writeFileSync } from 'node:fs'
import { fileURLToPath, URL } from 'node:url'
import tailwindcss from '@tailwindcss/vite'
import vue from '@vitejs/plugin-vue'
import { defineConfig, type Plugin } from 'vite'

const outDir = fileURLToPath(new URL('../internal/web/dist', import.meta.url))

// emptyOutDir also deletes the committed .gitkeep that lets the Go embed
// directive compile without a frontend build.
function keepGitkeep(): Plugin {
  return {
    name: 'obscura:keep-gitkeep',
    apply: 'build',
    closeBundle() {
      writeFileSync(`${outDir}/.gitkeep`, '')
    },
  }
}

const licenseFile = 'third-party-licenses.txt'
// build.license only covers JavaScript. These reach the build through CSS.
const cssPackages = ['@fontsource-variable/inter', 'tailwindcss', 'tw-animate-css']

function addCssLicenses(): Plugin {
  return {
    name: 'obscura:css-licenses',
    apply: 'build',
    closeBundle() {
      for (const name of cssPackages) {
        const text = readFileSync(
          new URL(`./node_modules/${name}/LICENSE`, import.meta.url),
          'utf8',
        )
        appendFileSync(`${outDir}/${licenseFile}`, `\n## ${name}\n\n${text.trim()}\n`)
      }
    },
  }
}

export default defineConfig({
  plugins: [vue(), tailwindcss(), keepGitkeep(), addCssLicenses()],
  define: {
    __VUE_I18N_LEGACY_API__: false,
    __INTLIFY_PROD_DEVTOOLS__: false,
  },
  resolve: {
    alias: { '@': fileURLToPath(new URL('./src', import.meta.url)) },
  },
  build: {
    outDir,
    emptyOutDir: true,
    license: { fileName: licenseFile },
  },
  server: {
    port: 5173,
    strictPort: true,
    proxy: {
      // The backend compares the browser's Origin header with
      // OBSCURA_ORIGIN, so it must reach the backend unchanged.
      '/api': { target: 'http://localhost:8080', changeOrigin: false },
    },
  },
})
