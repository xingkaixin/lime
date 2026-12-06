(() => {
  // Match MyGo's Mac platform rule for shortcut labels; exclude touch iPadOS for desktop download CTA.
  const mac = navigator.platform.startsWith("Mac")
  const desktopMac = mac && (navigator.maxTouchPoints || 0) <= 1
  const win = /Win/.test(navigator.platform)
  const os = desktopMac ? "macOS" : win ? "Windows" : ""
  const touchOnly = matchMedia("(hover: none) and (pointer: coarse)").matches
  const reducedMotion = matchMedia("(prefers-reduced-motion: reduce)")

  window.__limeEnv = { mac, win, os, touchOnly }

  // Empty passive touchstart enables :active feedback on iOS Safari.
  document.addEventListener("touchstart", () => {}, { passive: true })

  const root = document.documentElement
  const dark = matchMedia("(prefers-color-scheme: dark)")
  const isDark = () => (root.dataset.theme ? root.dataset.theme === "dark" : dark.matches)
  const syncThemeColor = (darkNow) => {
    const color = darkNow ? "#0d0f0b" : "#f4f5ef"
    const override = root.dataset.theme === "light" || root.dataset.theme === "dark"
    let dyn = document.querySelector('meta[name="theme-color"][data-dynamic]')
    if (override) {
      if (!dyn) {
        dyn = document.createElement("meta")
        dyn.name = "theme-color"
        dyn.setAttribute("data-dynamic", "1")
        const firstTheme = document.querySelector('meta[name="theme-color"]')
        if (firstTheme) firstTheme.before(dyn)
        else document.head.append(dyn)
      }
      dyn.content = color
    } else if (dyn) {
      dyn.remove()
    }
  }
  const syncTheme = () => {
    const darkNow = isDark()
    root.toggleAttribute("data-dark", darkNow)
    syncThemeColor(darkNow)
  }
  syncTheme()
  dark.addEventListener("change", syncTheme)
  document.getElementById("theme")?.addEventListener("click", () => {
    root.dataset.theme = isDark() ? "light" : "dark"
    try { localStorage.setItem("theme", root.dataset.theme) } catch {}
    syncTheme()
  })

  const bar = document.getElementById("foot-tabbar")
  if (!bar) return

  const items = [...bar.querySelectorAll(".tab-item")]
  const indicator = bar.querySelector(".tab-indicator")
  const setActive = (index) => {
    if (index < 0 || index >= items.length) return
    items.forEach((el, i) => {
      const on = i === index
      el.classList.toggle("active", on)
      if (on) el.setAttribute("aria-current", el.dataset.current || "true")
      else el.removeAttribute("aria-current")
    })
    if (indicator) indicator.style.transform = `translateX(${index * 100}%)`
  }

  const defaultIdx = Math.max(0, items.findIndex((el) => el.classList.contains("active")))
  let activeIdx = defaultIdx
  setActive(activeIdx)

  let folded = false
  let lockUntil = 0
  let pendingState = null
  let lockTimer = 0
  let lastY = Math.max(0, window.scrollY)
  let accDown = 0
  let accUp = 0

  const applyFold = (next) => {
    if (next === folded) {
      pendingState = null
      return
    }
    if (next && bar.contains(document.activeElement)) return
    const now = performance.now()
    if (!reducedMotion.matches && now < lockUntil) {
      pendingState = next
      return
    }
    folded = next
    bar.classList.toggle("folded", folded)
    pendingState = null
    if (!reducedMotion.matches) {
      lockUntil = now + 320
      clearTimeout(lockTimer)
      lockTimer = setTimeout(() => {
        if (pendingState !== null && pendingState !== folded) {
          const target = pendingState
          pendingState = null
          applyFold(target)
        }
      }, 330)
    }
  }

  // Update active tab on homepage sections while scrolling.
  const sectionTargets = items
    .map((el, i) => ({ i, hash: el.dataset.section || "" }))
    .filter((x) => x.hash)
    .map((x) => ({ i: x.i, el: document.getElementById(x.hash) }))
    .filter((x) => x.el)

  const syncSectionTab = () => {
    if (!sectionTargets.length) return
    const probe = window.scrollY + window.innerHeight * 0.5
    let next = defaultIdx
    for (const s of sectionTargets) {
      const top = s.el.getBoundingClientRect().top + window.scrollY
      if (probe >= top) next = s.i
    }
    if (next !== activeIdx) {
      activeIdx = next
      setActive(activeIdx)
    }
  }

  window.addEventListener("scroll", () => {
    const y = Math.max(0, window.scrollY)
    const maxY = Math.max(0, document.documentElement.scrollHeight - window.innerHeight)
    const dy = y - lastY
    lastY = y

    syncSectionTab()

    if (y <= 48) {
      accDown = 0
      accUp = 0
      applyFold(false)
      return
    }
    // Ignore large programmatic jumps (> 1 viewport) and overscroll bounce past bottom.
    if (Math.abs(dy) > window.innerHeight || y >= maxY - 8) {
      accDown = 0
      accUp = 0
      return
    }
    if (dy > 0) {
      accDown += dy
      accUp = 0
      if (accDown >= 8) {
        accDown = 0
        applyFold(true)
      }
    } else if (dy < 0) {
      accUp += -dy
      accDown = 0
      if (accUp >= 8) {
        accUp = 0
        applyFold(false)
      }
    }
  }, { passive: true })

  let foldedOnDown = false
  bar.addEventListener("pointerdown", () => { foldedOnDown = folded })
  bar.addEventListener("pointercancel", () => { foldedOnDown = false })
  bar.addEventListener("focusin", () => applyFold(false))

  bar.addEventListener("click", (e) => {
    const wasFolded = folded || (e.detail > 0 && foldedOnDown)
    foldedOnDown = false
    const item = e.target.closest(".tab-item")
    if (!item) return
    if (wasFolded) {
      e.preventDefault()
      applyFold(false)
      return
    }
    const idx = items.indexOf(item)
    if (item.dataset.top === "1") {
      e.preventDefault()
      activeIdx = idx
      setActive(activeIdx)
      window.scrollTo({ top: 0, behavior: reducedMotion.matches ? "auto" : "smooth" })
      return
    }
    if (item.getAttribute("href")?.startsWith("#")) {
      activeIdx = idx
      setActive(activeIdx)
      if (item.dataset.section === "download" && typeof window.umami?.track === "function") {
        window.umami.track("cta-download", { loc: "dock" })
      }
    }
  })
})()
