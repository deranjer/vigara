const terminal = new Terminal({
  cursorBlink: true, fontSize: 13, scrollback: 1500,
  theme: { background: '#0b0d10', foreground: '#d8dee9' }
})
const fit = new FitAddon.FitAddon()
terminal.loadAddon(fit)
terminal.open(document.getElementById('console'))
terminal.onData(data => AndroidTerminal.input(data))
terminal.onResize(({cols, rows}) => AndroidTerminal.resize(cols, rows))
window.addEventListener('resize', () => fit.fit())
fit.fit()
AndroidTerminal.ready(terminal.cols, terminal.rows)
window.output = data => terminal.write(Uint8Array.from(atob(data), c => c.charCodeAt(0)))
