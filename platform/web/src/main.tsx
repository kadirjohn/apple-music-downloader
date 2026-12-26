import React from 'react'
import ReactDOM from 'react-dom/client'
import { BrowserRouter } from 'react-router-dom'
import { App } from './App'
import { AuthProvider } from './auth/AuthContext'
import './styles/app.css'

// A tab left open across an update asks for a script that no longer exists. Loading the page
// again gets the new one; twice in a row would mean something else is wrong.
window.addEventListener('vite:preloadError', (event) => {
  const last = Number(sessionStorage.getItem('amdl-reloaded') ?? 0)
  if (Date.now() - last < 20_000) return
  event.preventDefault()
  sessionStorage.setItem('amdl-reloaded', String(Date.now()))
  location.reload()
})

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <BrowserRouter>
      <AuthProvider>
        <App />
      </AuthProvider>
    </BrowserRouter>
  </React.StrictMode>,
)
