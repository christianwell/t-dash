const $ = (id) => document.getElementById(id)
const names = { clock: 'Ur og dato', weather: 'Vejret', agenda: 'Aftaler', tasks: 'Opgaver', note: 'Noter', music: 'Musik', activity: 'Projekter', spending: 'AI-forbrug', system: 'System' }
const symbols = { clock: '◷', weather: '☀', agenda: '▦', tasks: '✓', note: '≡', music: '♫', activity: '⌁', spending: '◈', system: '◉' }
const defaults = {
  clock: ['Automatisk hilsen'], weather: ['6°', 'Eksempelby · skyet'],
  agenda: ['Dialogmøde', 'Fælles aktivitet', '15 DEC', '28 JAN'], tasks: ['Skriv oplæg til mødet', 'Gennemgå noter', 'Send opfølgning'], note: ['Skriv en note', 'Den kan også vises med MCP'],
  music: ['Stille aftener', 'Demoartist · eksempel, ikke live'], activity: ['Ingen aktivitet', 'Ingen konto tilsluttet'],
  spending: ['Ingen data', 'Ingen konto tilsluttet'], system: ['Pi-test afventer', 'Ingen live-status']
}
const rowTop = [48, 432, 820], rowEnd = [405, 795, 994]
let layout, saved, revision, selected, previewUrl, previewTimer, previewSequence = 0, messageTimer, weatherStatusToken
let spotifyConnected = false, spotifyStatusToken, calendarConnected = false, calendarStatusToken, htmlLogin = false
const integrationStatusTokens = { hackatime: '', 'ai-usage': '' }
const undoStack = [], redoStack = []
let historyGroup = null

async function request(path, method = 'GET', body) {
  const res = await fetch(path, { method, credentials: 'same-origin', headers: body === undefined ? {} : { 'Content-Type': 'application/json' }, body: body === undefined ? undefined : JSON.stringify(body) })
  if (!res.ok) {
    const data = await res.json().catch(() => ({}))
    const error = new Error(data.error || `Serveren svarede ${res.status}`)
    error.status = res.status
    error.htmlLogin = res.headers.get('X-DashboardOS-HTML-Login') === 'true'
    throw error
  }
  return res
}

function notice(text, error = false) {
  const el = $('message')
  el.textContent = text
  el.classList.toggle('error', error)
  el.classList.add('visible')
  clearTimeout(messageTimer)
  messageTimer = setTimeout(() => el.classList.remove('visible'), 5200)
}

function clone(value) { return JSON.parse(JSON.stringify(value)) }
function chosen() { return layout?.widgets.find((item) => item.id === selected) }
function isDirty() { return JSON.stringify(layout) !== JSON.stringify(saved) }
function syncSave() { $('save').disabled = !isDirty(); $('save-bottom').disabled = !isDirty() }
function syncHistory() { $('undo').disabled = !undoStack.length; $('redo').disabled = !redoStack.length }

function remember(group = null) {
  if (group === null || group !== historyGroup) {
    undoStack.push({ layout: clone(layout), selected })
    if (undoStack.length > 50) undoStack.shift()
  }
  redoStack.length = 0
  historyGroup = group
  syncHistory()
}

function restore(source, destination) {
  if (!source.length) return
  destination.push({ layout: clone(layout), selected })
  const previous = source.pop()
  layout = previous.layout
  selected = previous.selected
  historyGroup = null
  syncHistory(); syncSave(); renderList(); renderHotspots(); showDetails(); schedulePreview()
}

function check(candidate) {
  let clocks = 0
  const cells = new Set(), ids = new Set()
  for (const w of candidate.widgets) {
    if (ids.has(w.id)) return 'To bokse har samme ID.'
    ids.add(w.id)
    if (w.type === 'clock') clocks++
    if (w.x < 0 || w.y < 0 || w.w < (w.type === 'clock' ? 6 : 4) || w.h < 1 || w.x + w.w > 12 || w.y + w.h > 3) return 'Boksen kan ikke være der. Prøv en anden størrelse eller placering.'
    if (['clock', 'weather'].includes(w.type) !== (w.y === 0) || (w.y === 0 && w.h !== 1)) return 'Ur og vejr skal være øverst; andre bokse skal stå nedenunder.'
    for (let y = w.y; y < w.y + w.h; y++) for (let x = w.x; x < w.x + w.w; x++) {
      const key = `${x}:${y}`
      if (cells.has(key)) return 'Boksene overlapper. Flyt eller gør en af dem smallere først.'
      cells.add(key)
    }
  }
  return clocks === 1 ? '' : 'Skærmen skal have ét ur.'
}

function change(mutator, keepFields = false, group = null) {
  const next = clone(layout)
  mutator(next)
  const issue = check(next)
  if (issue) { notice(issue, true); if (!keepFields) showDetails(); return false }
  if (JSON.stringify(next) === JSON.stringify(layout)) return true
  remember(group)
  layout = next
  syncSave()
  renderList()
  renderHotspots()
  if (!keepFields) showDetails()
  schedulePreview()
  return true
}

function box(w) {
  const cell = (1920 - 128 - 20 * 11) / 12
  return { x: 64 + w.x * (cell + 20), y: rowTop[w.y], width: w.w * cell + (w.w - 1) * 20, height: rowEnd[w.y + w.h - 1] - rowTop[w.y] }
}

function renderHotspots() {
  const container = $('hotspots')
  container.replaceChildren()
  for (const w of layout.widgets) {
    const rect = box(w), button = document.createElement('button')
    button.type = 'button'
    button.className = `hotspot${w.id === selected ? ' selected' : ''}`
    button.setAttribute('aria-label', `Vælg ${names[w.type]}`)
    button.style.left = `${rect.x / 1920 * 100}%`
    button.style.top = `${rect.y / 1080 * 100}%`
    button.style.width = `${rect.width / 1920 * 100}%`
    button.style.height = `${rect.height / 1080 * 100}%`
    button.addEventListener('click', () => select(w.id))
    button.addEventListener('pointerdown', (event) => {
      if (event.button !== 0 || event.pointerType === 'mouse' && event.detail > 1) return
      const startX = event.clientX, startY = event.clientY
      button.setPointerCapture(event.pointerId)
      button.addEventListener('pointerup', (up) => {
        const screen = $('screen').getBoundingClientRect()
        const dx = (up.clientX - startX) / screen.width * 1920
        const dy = (up.clientY - startY) / screen.height * 1080
        if (Math.hypot(dx, dy) < 12) { select(w.id); return }
        const x = Math.max(0, Math.min(12 - w.w, w.x + Math.round(dx / 151)))
        const y = Math.max(0, Math.min(3 - w.h, w.y + Math.round(dy / 390)))
        const moved = change((draft) => {
          const active = draft.widgets.find((item) => item.id === w.id)
          const other = draft.widgets.find((item) => item.id !== w.id && item.x === x && item.y === y && item.w === w.w && item.h === w.h)
          if (other) { other.x = active.x; other.y = active.y }
          active.x = x; active.y = y
        })
        if (moved) select(w.id)
      }, { once: true })
    })
    container.append(button)
  }
}

function renderList() {
  const list = $('widget-list')
  list.replaceChildren()
  $('count').textContent = `${layout.widgets.length} bokse`
  for (const w of layout.widgets) {
    const button = document.createElement('button'), badge = document.createElement('span'), title = document.createElement('span'), meta = document.createElement('span')
    button.type = 'button'
    button.className = `widget-item${w.id === selected ? ' selected' : ''}`
    badge.className = 'badge'; badge.textContent = symbols[w.type]
    title.className = 'name'; title.textContent = w.title || names[w.type]
    meta.className = 'meta'; meta.textContent = `R${w.y + 1} · ${w.w}/12`
    button.append(badge, title, meta)
    button.addEventListener('click', () => select(w.id))
    list.append(button)
  }
}

function select(id) { historyGroup = null; selected = id; renderList(); renderHotspots(); showDetails(); refreshWeatherStatus() }

async function refreshSpotifyStatus() {
  if (chosen()?.type !== 'music') return
  try {
    const res = await request('/api/spotify')
    const data = await res.json()
    if (chosen()?.type !== 'music') return
    const labels = { live: 'Spotify spiller nu', idle: 'Spotify er forbundet · intet spiller', loading: 'Henter musik fra Spotify …', offline: 'Spotify er offline · prøver igen', reauthorize: 'Spotify skal forbindes igen', disconnected: 'Musikboksen viser eksempeldata' }
    $('spotify-status').textContent = !data.configured ? 'Indsæt dit Spotify-klient-ID for at forbinde.' : labels[data.status]
    $('spotify-client-settings').hidden = !data.editable || !['disconnected', 'reauthorize'].includes(data.status)
    $('spotify-connect').hidden = !data.configured || !data.local || !['disconnected', 'reauthorize'].includes(data.status)
    $('spotify-disconnect').hidden = data.status === 'disconnected'
    spotifyConnected = data.status !== 'disconnected'
    $('lines').hidden = spotifyConnected
    const token = data.status + (data.track?.title || '') + (data.track?.artist || '') + (data.track?.artworkUrl || '') + Math.floor((data.track?.progressMs || 0) / 1000)
    if (spotifyStatusToken !== token) { spotifyStatusToken = token; schedulePreview() }
  } catch { $('spotify-status').textContent = 'Spotify-status kunne ikke hentes.' }
}

$('spotify-save-client').addEventListener('click', async () => {
  const clientId = $('spotify-client-id').value.trim()
  if (clientId.length !== 32) { notice('Klient-ID’et skal have 32 tegn.', true); return }
  $('spotify-save-client').disabled = true
  try {
    await request('/api/spotify', 'PUT', { clientId })
    $('spotify-client-id').value = ''
    await refreshSpotifyStatus()
    notice('Spotify-klient-ID’et er gemt privat på skærmen.')
  } catch (error) { notice(error.message, true) }
  finally { $('spotify-save-client').disabled = false }
})
$('spotify-client-id').addEventListener('keydown', (event) => { if (event.key === 'Enter') { event.preventDefault(); $('spotify-save-client').click() } })
$('spotify-connect').addEventListener('click', async () => {
  try {
    const res = await request('/api/spotify', 'POST')
    window.location.assign((await res.json()).url)
  } catch (error) { notice(error.message, true) }
})
$('spotify-disconnect').addEventListener('click', async () => {
  if (!confirm('Afbryd Spotify fra denne skærm?')) return
  try { await request('/api/spotify', 'DELETE'); await refreshSpotifyStatus() }
  catch (error) { notice(error.message, true) }
})
setInterval(refreshSpotifyStatus, 5000)

async function refreshCalendarStatus() {
  if (chosen()?.type !== 'agenda') return
  try {
    const res = await request('/api/calendar')
    const data = await res.json()
    if (chosen()?.type !== 'agenda') return
    const source = data.feedCount > 1 ? `${data.feedCount} kalendere` : 'Kalender'
    const labels = { live: `${source} · live`, stale: 'Gemte aftaler · mindst én kalender kunne ikke opdateres', offline: 'Kalenderen er offline · ingen gemte aftaler', loading: 'Henter kalender …', disconnected: 'Aftaleboksen viser eksempeldata' }
    $('calendar-status').textContent = labels[data.status]
    $('calendar-connect').textContent = data.status === 'disconnected' ? 'Forbind kalender' : 'Tilføj kalender'
    $('calendar-disconnect').hidden = data.status === 'disconnected'
    calendarConnected = data.status !== 'disconnected'
    $('lines').hidden = calendarConnected
    const token = data.status + JSON.stringify(data.events || [])
    if (calendarStatusToken !== token) { calendarStatusToken = token; schedulePreview() }
  } catch { $('calendar-status').textContent = 'Kalenderstatus kunne ikke hentes.' }
}

$('calendar-connect').addEventListener('click', async () => {
  const url = $('calendar-url').value.trim()
  if (!url) { notice('Indsæt først den private iCal-adresse.', true); return }
  $('calendar-connect').disabled = true
  $('calendar-status').textContent = 'Henter og kontrollerer kalender …'
  try {
    await request('/api/calendar', calendarConnected ? 'POST' : 'PUT', { url })
    $('calendar-url').value = ''
    await refreshCalendarStatus()
    notice('Kalenderen er forbundet. Aftalerne vises nu på skærmen.')
  } catch (error) { $('calendar-status').textContent = error.message }
  finally { $('calendar-connect').disabled = false }
})
$('calendar-url').addEventListener('keydown', (event) => { if (event.key === 'Enter') { event.preventDefault(); $('calendar-connect').click() } })
$('calendar-disconnect').addEventListener('click', async () => {
  if (!confirm('Afbryd alle kalendere og slet deres private adresser og gemte aftaler?')) return
  try { await request('/api/calendar', 'DELETE'); await refreshCalendarStatus() }
  catch (error) { notice(error.message, true) }
})
setInterval(refreshCalendarStatus, 20000)

const integrations = {
  hackatime: { widget: 'activity', label: 'Hackatime', disconnected: 'Indsæt API-nøglen fra dine Hackatime-indstillinger.' },
  'ai-usage': { widget: 'spending', label: 'AI Gateway', disconnected: 'Indsæt en standard AI Gateway API-nøgle.' }
}

let codexStatusToken = ''
async function refreshCodexStatus() {
  if (chosen()?.type !== 'spending') return
  try {
    const response = await request('/api/codex'), data = await response.json()
    if (chosen()?.type !== 'spending') return
    let text = 'Afventer automatisk Codex-synkronisering fra computeren.'
    if (data.status === 'offline') text = 'Codex-data er ikke tilgængelige. Tjek synkroniseringen på computeren.'
    if (data.status === 'stale') text = 'Codex · forældet. Computeren har ikke synkroniseret i over 15 minutter.'
    if (data.status === 'live') {
      const windowText = (window) => window ? `${window.windowDurationMins === 10080 ? 'Uge' : `${window.windowDurationMins / 60} timer`}: ${window.usedPercent}% brugt, nulstilles ${new Date(window.resetsAt).toLocaleString('da-DK', { timeZone: 'Europe/Copenhagen', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })}` : ''
      text = [windowText(data.reading.primary), windowText(data.reading.secondary)].filter(Boolean).join(' · ') + ' · LIVE'
    }
    $('codex-status').textContent = text
    const token = JSON.stringify(data)
    if (codexStatusToken !== token) { codexStatusToken = token; schedulePreview() }
  } catch { $('codex-status').textContent = 'Codex-status kunne ikke hentes.' }
}
setInterval(refreshCodexStatus, 15000)

function integrationLiveText(kind, data) {
  if (kind === 'hackatime') return data.active ? `${data.reading?.project || 'Projekt'} · kodning nu` : 'Hackatime er forbundet · live'
  return data.reading?.hasTokenPass ? 'Token Pass og Gateway-saldo · live' : 'AI Gateway-saldo · live · intet Token Pass'
}

async function refreshIntegrationStatus(kind) {
  const definition = integrations[kind]
  if (chosen()?.type !== definition.widget) return
  try {
    const res = await request(`/api/${kind}`)
    const payload = await res.json()
    if (chosen()?.type !== definition.widget) return
    const data = payload.data || {}
    const labels = {
      live: integrationLiveText(kind, data),
      stale: `${definition.label} · seneste data er gemt, men opdateringen mislykkedes`,
      offline: `${definition.label} er offline · prøver igen`,
      loading: `Henter fra ${definition.label} …`,
      reauthorize: `${definition.label} skal forbindes igen med en gyldig nøgle`,
      disconnected: definition.disconnected
    }
    $(`${kind}-status`).textContent = labels[data.status] || `${definition.label} afventer`
    $(`${kind}-disconnect`).hidden = !payload.configured
    const token = JSON.stringify(data)
    if (integrationStatusTokens[kind] !== token) { integrationStatusTokens[kind] = token; schedulePreview() }
  } catch { $(`${kind}-status`).textContent = `${definition.label}-status kunne ikke hentes.` }
}

for (const [kind, definition] of Object.entries(integrations)) {
  $(`${kind}-connect`).addEventListener('click', async () => {
    const token = $(`${kind}-token`).value.trim()
    if (token.length < 8) { notice('Indsæt først en gyldig nøgle.', true); return }
    $(`${kind}-connect`).disabled = true
    $(`${kind}-status`).textContent = `Kontrollerer ${definition.label} …`
    try {
      await request(`/api/${kind}`, 'PUT', { token })
      $(`${kind}-token`).value = ''
      await refreshIntegrationStatus(kind)
      notice(`${definition.label} er forbundet. Nøglen er gemt privat på skærmen.`)
    } catch (error) { $(`${kind}-status`).textContent = error.message }
    finally { $(`${kind}-connect`).disabled = false }
  })
  $(`${kind}-token`).addEventListener('keydown', (event) => { if (event.key === 'Enter') { event.preventDefault(); $(`${kind}-connect`).click() } })
  $(`${kind}-disconnect`).addEventListener('click', async () => {
    if (!confirm(`Afbryd ${definition.label} og slet den private nøgle og gemte data?`)) return
    try { await request(`/api/${kind}`, 'DELETE'); await refreshIntegrationStatus(kind) }
    catch (error) { notice(error.message, true) }
  })
  setInterval(() => refreshIntegrationStatus(kind), 15000)
}

function options(id, from, to, current, label) {
  const el = $(id)
  el.replaceChildren()
  for (let n = from; n <= to; n++) {
    const option = document.createElement('option')
    option.value = n; option.textContent = label(n)
    el.append(option)
  }
  el.value = String(current)
}

function showDetails() {
  const w = chosen()
  $('details').hidden = !w
  if (!w) return
  $('selected-name').textContent = w.title || names[w.type]
  $('selected-type').textContent = w.type.toUpperCase()
  $('title').value = w.title || ''
  $('title').disabled = w.type === 'clock' || w.type === 'weather'
  $('title').placeholder = names[w.type]
  $('remove').disabled = w.type === 'clock'
  $('remove').hidden = w.type === 'clock'
  $('accent').value = w.accent
  const lines = $('lines')
  lines.replaceChildren()
  $('calendar-settings').hidden = w.type !== 'agenda'
  $('weather-settings').hidden = w.type !== 'weather'
  $('spotify-settings').hidden = w.type !== 'music'
  $('activity-settings').hidden = w.type !== 'activity'
  $('usage-settings').hidden = w.type !== 'spending'
  $('system-settings').hidden = w.type !== 'system'
  if (w.type === 'agenda') refreshCalendarStatus()
  if (w.type === 'music') refreshSpotifyStatus()
  if (w.type === 'activity') refreshIntegrationStatus('hackatime')
  if (w.type === 'spending') { refreshIntegrationStatus('ai-usage'); refreshCodexStatus() }
  $('weather-demo').hidden = !w.weather
  $('weather-query').value = w.weather?.name || ''
  $('weather-results').replaceChildren()
  $('weather-status').textContent = w.weather ? 'Vejrdata opdateres efter du gemmer stedet.' : 'Eksempeldata vises, indtil du vælger og gemmer et sted.'
  lines.hidden = ['system', 'activity', 'spending'].includes(w.type) || w.type === 'agenda' && calendarConnected || w.type === 'weather' && !!w.weather || w.type === 'music' && spotifyConnected
  const lineCount = ['note', 'tasks'].includes(w.type) ? 5 : defaults[w.type].length
  for (let index = 0; index < lineCount; index++) {
    const fallback = defaults[w.type][index] || ''
    const label = document.createElement('label'), input = document.createElement('input')
    input.id = `line-${index}`
    input.maxLength = 80
    input.placeholder = fallback
    input.value = w.lines?.[index] || ''
    label.htmlFor = input.id
    label.textContent = w.type === 'clock' ? 'Hilsen' : w.type === 'weather' && index === 0 ? 'Temperatur' : w.type === 'agenda' ? ['Aftale 1', 'Aftale 2', 'Dato 1', 'Dato 2'][index] : `Tekst ${index + 1}`
    input.addEventListener('input', () => change((draft) => {
      const active = draft.widgets.find((item) => item.id === selected)
      active.lines ||= []
      active.lines[index] = input.value
    }, true, input.id))
    input.addEventListener('blur', () => { historyGroup = null })
    lines.append(label, input)
  }
  options('position-x', 0, 11, w.x, (n) => n + 1)
  options('position-y', w.type === 'clock' || w.type === 'weather' ? 0 : 1, w.type === 'clock' || w.type === 'weather' ? 0 : 2, w.y, (n) => n + 1)
  options('position-w', w.type === 'clock' ? 6 : 4, 12, w.w, (n) => `${n} kolonner`)
  options('position-h', 1, w.y === 2 || w.y === 0 ? 1 : 2, w.h, (n) => `${n} række${n > 1 ? 'r' : ''}`)
}

function schedulePreview() {
  clearTimeout(previewTimer)
  const seq = ++previewSequence
  $('preview-state').textContent = 'Opdaterer …'
  previewTimer = setTimeout(async () => {
    try {
      const res = await request('/api/preview', 'POST', layout)
      const blob = await res.blob()
      if (seq !== previewSequence) return
      const url = URL.createObjectURL(blob)
      $('preview').src = url
      if (previewUrl) URL.revokeObjectURL(previewUrl)
      previewUrl = url
      $('preview-state').textContent = isDirty() ? 'Ikke gemt endnu' : 'Skærmen er opdateret'
    } catch (error) { if (seq === previewSequence) notice(error.message, true) }
  }, 380)
}

async function load() {
  try {
    const res = await request('/api/layout')
    const data = await res.json()
    layout = data.layout; saved = clone(layout); revision = data.revision
    undoStack.length = 0; redoStack.length = 0; historyGroup = null; syncHistory()
    htmlLogin = !!data.htmlLogin
    $('logout').hidden = !htmlLogin
    $('pairing').hidden = true; $('app').hidden = false
    selected = layout.widgets.some((w) => w.id === selected) ? selected : layout.widgets.find((w) => w.type !== 'clock')?.id
    syncSave()
    renderList(); renderHotspots(); showDetails(); schedulePreview()
    refreshWeatherStatus()
    loadTVStatus()
    checkUpdate()
  } catch (error) {
    if (error.status === 401 && (htmlLogin || error.htmlLogin)) { window.location.assign('/login') }
    else if (error.status === 401) { $('app').hidden = true; $('pairing').hidden = false }
    else { $('pairing').hidden = false; notice(error.message, true) }
  }
}

$('logout').addEventListener('click', async () => {
  try { await request('/api/logout', 'POST', {}) } catch (error) { notice(error.message, true); return }
  window.location.assign('/login')
})

$('pair-form').addEventListener('submit', async (event) => {
  event.preventDefault()
  try {
    await request('/api/pair', 'POST', { code: $('code').value.trim() })
    $('code').value = ''
    await load()
  } catch (error) { notice(error.message, true) }
})

async function refreshWeatherStatus() {
  if (!layout) return
  const w = chosen()
  if (w?.type !== 'weather' || !w.weather) return
  if (JSON.stringify(w.weather) !== JSON.stringify(saved.widgets.find((item) => item.id === w.id)?.weather)) return
  try {
    const res = await request('/api/weather')
    const data = await res.json()
    if (selected !== w.id) return
    const labels = { live: 'Live vejr', stale: 'Seneste vejrdata · forbindelsen er afbrudt eller data er gamle', loading: 'Henter vejrdata …', error: 'Vejrtjenesten er utilgængelig · prøver igen' }
    $('weather-status').textContent = labels[data.status] || 'Vejr afventer'
    const token = data.status + (data.reading?.updatedAt || '')
    if (token !== weatherStatusToken) { weatherStatusToken = token; schedulePreview() }
  } catch { /* The preview still shows the last known state. */ }
}

$('weather-search').addEventListener('click', async () => {
  const id = selected, query = $('weather-query').value.trim()
  if (query.length < 2) { notice('Skriv mindst to tegn i stednavnet.', true); return }
  const results = $('weather-results')
  results.textContent = 'Finder steder …'
  $('weather-search').disabled = true
  try {
    const res = await request('/api/weather/locations?query=' + encodeURIComponent(query))
    const locations = await res.json()
    if (selected !== id) return
    results.replaceChildren()
    if (!locations.length) { results.textContent = 'Ingen steder fundet. Prøv et andet navn.'; return }
    for (const location of locations) {
      const button = document.createElement('button')
      button.type = 'button'
      button.textContent = location.name
      button.addEventListener('click', () => { change((draft) => { draft.widgets.find((w) => w.id === id).weather = location }); notice('Sted valgt. Gem for at hente live vejr.') })
      results.append(button)
    }
  } catch { if (selected === id) results.textContent = 'Steder kunne ikke hentes. Prøv igen.' }
  finally { $('weather-search').disabled = false }
})
$('weather-query').addEventListener('keydown', (event) => { if (event.key === 'Enter') { event.preventDefault(); $('weather-search').click() } })
$('weather-demo').addEventListener('click', () => change((draft) => { delete draft.widgets.find((w) => w.id === selected).weather }))
setInterval(refreshWeatherStatus, 20000)

let tvState, tvFormDirty = false
const tvControlIDs = ['tv-enabled', 'tv-on-time', 'tv-off-time', 'tv-keep-awake', 'tv-save', 'tv-pause', 'tv-power-on', 'tv-power-off']
for (const id of ['tv-enabled', 'tv-on-time', 'tv-off-time', 'tv-keep-awake']) $(id).addEventListener('input', () => { tvFormDirty = true })

function applyTVStatus(data) {
  tvState = data
  if (!tvFormDirty) {
    $('tv-enabled').checked = !!data.schedule?.enabled
    $('tv-on-time').value = data.schedule?.onTime || '07:00'
    $('tv-off-time').value = data.schedule?.offTime || '23:00'
    $('tv-keep-awake').checked = data.schedule?.keepAwake !== false
  }
  for (const id of tvControlIDs) $(id).disabled = !data.supported
  $('tv-pause').textContent = data.paused ? 'Fortsæt automatik' : 'Pause i 12 timer'
  const power = { on: 'TV: tændt', standby: 'TV: standby', transition: 'TV: skifter tilstand', unknown: 'TV: status ukendt' }[data.power] || 'TV: status ukendt'
  const details = [power]
  if (!data.supported) details.push('CEC er ikke konfigureret på denne enhed')
  else if (data.paused) details.push(`Automatik pauset til ${new Date(data.schedule.pausedUntil).toLocaleString('da-DK', { timeZone: 'Europe/Copenhagen', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })}`)
  else if (data.schedule?.enabled && data.nextActionAt) details.push(`${data.nextAction === 'on' ? 'Tænder' : 'Slukker'} ${new Date(data.nextActionAt).toLocaleString('da-DK', { timeZone: 'Europe/Copenhagen', weekday: 'short', hour: '2-digit', minute: '2-digit' })}`)
  else details.push('Automatik er slået fra')
  if (data.lastError) details.push(data.lastError)
  $('tv-status').textContent = details.join(' · ')
}

async function loadTVStatus() {
  try {
    const res = await request('/api/tv')
    applyTVStatus(await res.json())
  } catch { $('tv-status').textContent = 'TV-status kunne ikke hentes.' }
}

$('tv-save').addEventListener('click', async () => {
  const onTime = $('tv-on-time').value, offTime = $('tv-off-time').value
  if (!onTime || !offTime || onTime === offTime) { notice('Vælg to forskellige klokkeslæt.', true); return }
  $('tv-save').disabled = true
  try {
    const res = await request('/api/tv', 'PUT', { enabled: $('tv-enabled').checked, onTime, offTime, keepAwake: $('tv-keep-awake').checked })
    tvFormDirty = false
    applyTVStatus(await res.json())
    notice('TV-planen er gemt. Ændringer udføres inden for 30 sekunder.')
  } catch (error) { $('tv-status').textContent = error.message }
  finally { $('tv-save').disabled = !tvState?.supported }
})

async function tvAction(action) {
  if (action === 'off' && !confirm('Sluk TV’et nu? Automatikken pauses i 12 timer, så den ikke tænder det igen med det samme.')) return
  if (action === 'on' && !confirm('Tænd TV’et og vælg Pi’ens HDMI-kilde? Automatikken pauses i 12 timer.')) return
  const button = action === 'on' ? $('tv-power-on') : action === 'off' ? $('tv-power-off') : $('tv-pause')
  button.disabled = true
  try {
    const res = await request('/api/tv', 'POST', { action })
    applyTVStatus(await res.json())
    notice(action === 'resume' ? 'TV-automatikken er aktiv igen.' : action === 'pause' ? 'TV-automatikken er pauset i 12 timer.' : 'TV-kommandoen er sendt. Automatikken er pauset i 12 timer.')
  } catch (error) { $('tv-status').textContent = error.message }
  finally { button.disabled = !tvState?.supported }
}
$('tv-power-on').addEventListener('click', () => tvAction('on'))
$('tv-power-off').addEventListener('click', () => tvAction('off'))
$('tv-pause').addEventListener('click', () => tvAction(tvState?.paused ? 'resume' : 'pause'))
setInterval(loadTVStatus, 15000)

async function checkUpdate() {
  $('update-check').disabled = true
  $('update-install').hidden = true
  $('update-status').textContent = 'Tjekker signerede udgivelser …'
  try {
    const res = await request('/api/updates')
    const data = await res.json()
    if (!data.supported) $('update-status').textContent = 'Kan installeres på en Raspberry Pi med ARM. Denne forhåndsvisning kan ikke opdateres.'
    else if (!data.configured) $('update-status').textContent = 'Installer en offentlig signeringsnøgle på Pi’en for at aktivere sikre opdateringer.'
    else if (data.message) $('update-status').textContent = data.message
    else if (data.available && data.installable) {
      $('update-status').textContent = `Ny udgave ${data.latest} (installeret: ${data.current}).`
      $('update-install').hidden = false
    } else if (data.available) $('update-status').textContent = `${data.latest} findes, men kræver en administreret Pi-installation.`
    else $('update-status').textContent = `${data.current} er den nyeste udgave.`
  } catch { $('update-status').textContent = 'Udgivelser kunne ikke kontrolleres. Prøv igen.' }
  finally { $('update-check').disabled = false }
}
$('update-check').addEventListener('click', checkUpdate)
$('update-install').addEventListener('click', async () => {
  if (isDirty()) { notice('Gem eller fortryd dine ændringer før opdatering.', true); return }
  if (!confirm('Installer den signerede opdatering? Skærmen genstarter. Dit layout og den gamle udgave bevares.')) return
  $('update-install').disabled = true
  $('update-status').textContent = 'Henter og kontrollerer opdateringen …'
  try {
    await request('/api/updates', 'POST')
    $('update-status').textContent = 'Opdateringen er klar. Skærmen genstarter snart. Genindlæs siden og par igen bagefter.'
  } catch (error) {
    $('update-status').textContent = error.message
    $('update-install').disabled = false
  }
})

for (const key of ['x', 'y', 'w', 'h']) $('position-' + key).addEventListener('change', (event) => {
  change((draft) => { draft.widgets.find((item) => item.id === selected)[key] = Number(event.target.value) })
})
$('title').addEventListener('input', (event) => change((draft) => { draft.widgets.find((w) => w.id === selected).title = event.target.value }, true, 'title'))
$('title').addEventListener('blur', () => { historyGroup = null })
$('accent').addEventListener('input', (event) => change((draft) => { draft.widgets.find((w) => w.id === selected).accent = event.target.value }, true, 'accent'))
$('accent').addEventListener('change', () => { historyGroup = null })
for (const swatch of document.querySelectorAll('.swatches button')) swatch.addEventListener('click', () => change((draft) => { draft.widgets.find((w) => w.id === selected).accent = swatch.dataset.color }))
$('undo').addEventListener('click', () => restore(undoStack, redoStack))
$('redo').addEventListener('click', () => restore(redoStack, undoStack))
$('remove').addEventListener('click', () => {
  const w = chosen()
  if (w?.type === 'clock') return
  change((draft) => { draft.widgets = draft.widgets.filter((item) => item.id !== selected) })
  selected = layout.widgets.find((item) => item.type !== 'clock')?.id
  renderList(); renderHotspots(); showDetails()
})
$('add').addEventListener('click', () => {
  const type = $('add-type').value, rows = type === 'weather' ? [0] : [1, 2]
  for (const y of rows) for (let x = 0; x <= 8; x++) {
    const widget = { id: `${type}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 7)}`, type, x, y, w: 4, h: 1, accent: '#93efbc' }
    const next = clone(layout); next.widgets.push(widget)
    if (!check(next)) { remember(); layout = next; selected = widget.id; syncSave(); renderList(); renderHotspots(); showDetails(); schedulePreview(); return }
  }
  notice('Der er ikke plads. Fjern eller gør en anden boks smallere først.', true)
})
$('save').addEventListener('click', async () => {
  const submitted = clone(layout)
  $('save').disabled = true; $('save-bottom').disabled = true
  try {
    const res = await request('/api/layout', 'PUT', { layout: submitted, revision })
    const data = await res.json()
    revision = data.revision; saved = submitted
    historyGroup = null
    syncSave()
    refreshWeatherStatus()
    notice('Gemt. TV-skærmen opdateres om et øjeblik.')
  } catch (error) { syncSave(); notice(error.message, true) }
})
$('save-bottom').addEventListener('click', () => $('save').click())
$('reload').addEventListener('click', () => { if (isDirty() && !confirm('Kassér ændringer, der ikke er gemt?')) return; load() })
$('reset').addEventListener('click', async () => {
  if (!confirm('Gendan standardlayoutet? Det gemmes først på TV’et, når du trykker Gem.')) return
  try {
    const res = await request('/api/default')
    const next = await res.json()
    if (JSON.stringify(next) !== JSON.stringify(layout)) remember()
    layout = next; selected = layout.widgets.find((w) => w.type !== 'clock')?.id
    syncSave(); renderList(); renderHotspots(); showDetails(); schedulePreview()
  } catch (error) { notice(error.message, true) }
})
$('export').addEventListener('click', () => {
  const url = URL.createObjectURL(new Blob([JSON.stringify(layout, null, 2) + '\n'], { type: 'application/json' }))
  const anchor = document.createElement('a'); anchor.href = url; anchor.download = 'dashboardos-layout.json'; anchor.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
})
window.addEventListener('beforeunload', (event) => { if (layout && isDirty()) { event.preventDefault(); event.returnValue = '' } })
load()
