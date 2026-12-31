(() => {
  'use strict';

  const ASHLINE_VERSION = 'v0.8.0';
  const REPO_URL = 'https://github.com/jacqueskang/ashline';
  const INTEL_URL = 'https://jacqueskang.github.io/ashline/intel/v1/models.json';

  const NAV_ITEMS = [
    { id: 'home', label: 'Home', path: '' },
    { id: 'local', label: 'Local &amp; Dev', path: 'local/' },
    { id: 'production', label: 'Production', path: 'production/' },
    { id: 'models', label: 'Simulator', path: 'models/' },
    { id: 'compare', label: 'Compare', path: 'compare/' },
  ];

  const BRAND_SVG =
    '<svg class="brand-mark" viewBox="0 0 32 32" fill="none" aria-hidden="true">' +
    '<path d="M14 4.5L8.5 16v4.5l3.7 4 1.8-3.2-2.6-3.1 4.8-9.4L14 4.5Z" fill="#e8834a" />' +
    '<path d="M12.2 24.5h3.6l3.7-4-2.7-2.3-2.8 3.1-1.8 3.2Z" fill="#c9642d" />' +
    '<path d="M16.6 10.2l-1.9 3.4 2.1 4.6 2.7 2.3V16l-2.9-5.8Z" fill="#e8834a" />' +
    '<rect x="7" y="27" width="14" height="2.4" rx="0.5" fill="#e6edf3" />' +
    '<rect x="20.4" y="10.2" width="3" height="3" transform="rotate(45 21.9 11.7)" fill="#e6edf3" />' +
    '<rect x="18.2" y="5.6" width="2.2" height="2.2" transform="rotate(45 19.3 6.7)" fill="#e6edf3" opacity="0.9" />' +
    '<rect x="22.8" y="3.4" width="1.7" height="1.7" transform="rotate(45 23.65 4.25)" fill="#e6edf3" opacity="0.75" />' +
    '</svg>';

  const GITHUB_SVG =
    '<svg width="15" height="15" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">' +
    '<path d="M8 0C3.58 0 0 3.58 0 8c0 3.54 2.29 6.53 5.47 7.59.4.07.55-.17.55-.38 0-.19-.01-.82-.01-1.49-2.01.37-2.53-.49-2.69-.94-.09-.23-.48-.94-.82-1.13-.28-.15-.68-.52-.01-.53.63-.01 1.08.58 1.23.82.72 1.21 1.87.87 2.33.66.07-.52.28-.87.51-1.07-1.78-.2-3.64-.89-3.64-3.95 0-.87.31-1.59.82-2.15-.08-.2-.36-1.02.08-2.12 0 0 .67-.21 2.2.82.64-.18 1.32-.27 2-.27s1.36.09 2 .27c1.53-1.04 2.2-.82 2.2-.82.44 1.1.16 1.92.08 2.12.51.56.82 1.27.82 2.15 0 3.07-1.87 3.75-3.65 3.95.29.25.54.73.54 1.48 0 1.07-.01 1.93-.01 2.2 0 .21.15.46.55.38A8.01 8.01 0 0 0 16 8c0-4.42-3.58-8-8-8Z" />' +
    '</svg>';

  function hrefFor(base, path) {
    return path ? base + path : base;
  }

  function renderHeader() {
    const header = document.querySelector('header.ash-header[data-active]');
    if (!header) return;
    const active = header.dataset.active;
    const base = header.dataset.base || './';
    const links = NAV_ITEMS.map((item) => {
      const isActive = item.id === active;
      const cls = isActive ? 'navbar-item is-active' : 'navbar-item';
      const aria = isActive ? ' aria-current="page"' : '';
      const href = isActive ? './' : hrefFor(base, item.path);
      return `<a class="${cls}" href="${href}"${aria}>${item.label}</a>`;
    }).join('');

    header.innerHTML =
      `<nav class="navbar container" role="navigation" aria-label="Primary">` +
      `<div class="navbar-brand">` +
      `<a class="navbar-item brand" href="${base}" aria-label="Ashline home">${BRAND_SVG}<span>Ashline</span><span class="pill-ver">${ASHLINE_VERSION}</span></a>` +
      `<button type="button" class="navbar-burger" aria-label="Toggle navigation" aria-expanded="false" data-target="ashNavMenu">` +
      `<span aria-hidden="true"></span><span aria-hidden="true"></span><span aria-hidden="true"></span><span aria-hidden="true"></span>` +
      `</button></div>` +
      `<div id="ashNavMenu" class="navbar-menu"><div class="navbar-end">${links}` +
      `<a class="navbar-item nav-gh-link" href="${REPO_URL}">${GITHUB_SVG}<span>GitHub</span></a>` +
      `</div></div></nav>`;
  }

  function renderFooter() {
    const footer = document.querySelector('footer[data-base]');
    if (!footer) return;
    const base = footer.dataset.base || './';
    const note = footer.dataset.note || 'github.com/jacqueskang/ashline';
    footer.innerHTML =
      `<div class="container"><div class="footer-grid">` +
      `<div><div class="footer-title">Ashline</div>` +
      `<p style="margin: 0; max-width: 340px;">Local-first AI cost attribution &amp; optimization for small and mid-size AI product teams. Open source under Apache-2.0.</p></div>` +
      `<div><div class="footer-title">Project</div><ul class="footer-list">` +
      `<li><a href="${hrefFor(base, '')}">Home</a></li>` +
      `<li><a href="${hrefFor(base, 'local/')}">Local &amp; Dev Guide</a></li>` +
      `<li><a href="${hrefFor(base, 'production/')}">Production Guide</a></li>` +
      `<li><a href="${hrefFor(base, 'models/')}">Savings Simulator</a></li>` +
      `<li><a href="${hrefFor(base, 'compare/')}">Model Comparison</a></li>` +
      `<li><a href="${REPO_URL}/releases/tag/${ASHLINE_VERSION}">Releases (${ASHLINE_VERSION})</a></li>` +
      `<li><a href="${INTEL_URL}">Daily Model Intel API</a></li>` +
      `</ul></div>` +
      `<div><div class="footer-title">Docs &amp; Trust</div><ul class="footer-list">` +
      `<li><a href="${REPO_URL}">GitHub Repository</a></li>` +
      `<li><a href="${REPO_URL}/blob/main/docs/rules.md">Rules Reference</a></li>` +
      `<li><a href="${REPO_URL}/issues/2">Roadmap Feedback (Issue #2)</a></li>` +
      `<li><a href="${REPO_URL}/blob/main/SECURITY.md">Security Policy</a></li>` +
      `<li><a href="${REPO_URL}/blob/main/LICENSE">Apache-2.0 License</a></li>` +
      `</ul></div></div>` +
      `<div class="footer-bottom"><span>0 trackers · 0 cookies · Local-first</span><span>${note}</span></div>` +
      `</div>`;
  }

  function bindBurgers() {
    document.querySelectorAll('.navbar-burger[data-target]').forEach((burger) => {
      const target = document.getElementById(burger.dataset.target);
      if (!target) return;
      burger.addEventListener('click', () => {
        const active = burger.classList.toggle('is-active');
        target.classList.toggle('is-active', active);
        burger.setAttribute('aria-expanded', String(active));
      });
    });
  }

  function bindCopyButtons() {
    document.querySelectorAll('.mini-copy[data-copy-el], .mini-copy[data-copy-text]').forEach((btn) => {
      if (btn.dataset.copyBound) return;
      btn.dataset.copyBound = '1';
      btn.addEventListener('click', () => {
        const text = btn.dataset.copyText || (document.getElementById(btn.dataset.copyEl)?.textContent || '');
        if (!text.trim() || !navigator.clipboard) return;
        const orig = btn.textContent;
        navigator.clipboard.writeText(text.trim()).then(() => {
          btn.textContent = 'Copied';
          btn.classList.add('copied');
          setTimeout(() => { btn.textContent = orig; btn.classList.remove('copied'); }, 1500);
        });
      });
    });
  }

  function init() {
    renderHeader();
    renderFooter();
    bindBurgers();
    bindCopyButtons();
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init, { once: true });
  } else {
    init();
  }
})();
