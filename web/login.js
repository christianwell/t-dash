const form = document.getElementById('login-form')
const status = document.getElementById('login-status')
const submit = document.getElementById('login-submit')

form.addEventListener('submit', async (event) => {
  event.preventDefault()
  submit.disabled = true
  status.classList.remove('error')
  status.textContent = 'Logger ind …'
  try {
    const response = await fetch('/api/login', {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ username: form.username.value, password: form.password.value })
    })
    const data = await response.json().catch(() => ({}))
    if (!response.ok) throw new Error(data.error || `Serveren svarede ${response.status}`)
    form.password.value = ''
    const requested = new URLSearchParams(window.location.search).get('next') || ''
    const next = requested.startsWith('/oauth/authorize?') && !requested.startsWith('//') ? requested : '/'
    window.location.assign(next)
  } catch (error) {
    status.textContent = error.message
    status.classList.add('error')
    submit.disabled = false
    form.password.focus()
    form.password.select()
  }
})
