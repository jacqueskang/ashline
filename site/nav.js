(() => {
  'use strict';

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
    bindBurgers();
    bindCopyButtons();
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', init, { once: true });
  } else {
    init();
  }
})();
