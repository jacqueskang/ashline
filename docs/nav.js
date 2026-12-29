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

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', bindBurgers, { once: true });
  } else {
    bindBurgers();
  }
})();
