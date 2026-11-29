import '@fontsource-variable/hanken-grotesk/wght.css'
import '@fontsource-variable/lora/wght.css'
import '@fontsource-variable/lora/wght-italic.css'
import './styles/tokens.css'
import './styles/app.css'
import './styles/governance.css'
import './styles/sharing.css'
import './styles/transforms.css'
import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { App } from './App'
import { applyTheme, readTheme } from './lib/theme'
import { reloadForNewBuild } from './lib/build'

applyTheme(readTheme())

// A file split off the build (a viewer, a page) that's gone after a deploy.
window.addEventListener('vite:preloadError', (e) => {
  if (reloadForNewBuild()) e.preventDefault()
})

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>,
)
