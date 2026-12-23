package main

// pageTemplate is the look of every page the gateway shows itself, in the colours of the logo.
// Everything is inline: the page is served from the application's own domain.
// Arguments: title, extra tags for the head, text.
const pageTemplate = `<!doctype html>
<html lang="ru">
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>%[1]s</title>
<style>body{margin:0;min-height:100vh;display:grid;place-content:center;justify-items:center;text-align:center;padding:24px;box-sizing:border-box;background:#0c1a26;color:#fff;font:16px/1.5 system-ui,sans-serif}h1{margin:24px 0 8px;font-size:28px}p{margin:0;color:#b9cbd3}.bar{display:none;width:220px;height:4px;margin-top:28px;border-radius:4px;overflow:hidden;background:#1d3440}.bar::after{content:'';display:block;width:40%%;height:100%%;background:#2ff5b4;animation:run 1.2s ease-in-out infinite alternate}@keyframes run{to{transform:translateX(150%%)}}@media (prefers-reduced-motion:reduce){.bar::after{animation:none;width:100%%}}</style>
%[2]s
<svg xmlns="http://www.w3.org/2000/svg" width="140" viewBox="16 48 708 584"><path d="M147 466A128 128 0 0 1 178 214Q193 214 208 219A168 168 0 0 1 532 219Q547 214 562 214A128 128 0 0 1 593 466" fill="none" stroke="#05d395" stroke-width="54"/><path fill="#fff" d="M195 292 360 204Q372 199 384 204L546 292 487 324 372 265 258 324Z"/><path fill="#fff" d="M180 316 240 349V478L247 492 352 552V624L192 527Q180 519 180 505Z"/><path fill="#fff" d="M564 316 504 349V478L497 492 392 552V624L552 527Q564 519 564 505Z"/><path fill="#0d3b3e" d="M372 300 468 355V472L372 528 276 472V355Z"/><path d="M296 453 372 385 446 453" fill="none" stroke="#2ff5b4" stroke-width="24"/><g fill="#2ff5b4"><circle cx="372" cy="385" r="36"/><circle cx="296" cy="453" r="34"/><circle cx="446" cy="453" r="34"/></g></svg>
<h1>%[1]s</h1>
<p>%[3]s</p>
<span class="bar"></span>
`
