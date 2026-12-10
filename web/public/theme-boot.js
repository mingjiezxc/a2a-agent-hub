;(function () {
  try {
    var stored = window.localStorage.getItem('a2a.theme')
    var dark =
      stored === 'dark' ||
      ((!stored || stored === 'system') &&
        window.matchMedia('(prefers-color-scheme: dark)').matches)
    document.documentElement.classList.toggle('dark', dark)
    document.documentElement.dataset.theme = dark ? 'dark' : 'light'
  } catch (error) {
    /* theme is best-effort before the bundle loads */
  }
})()
