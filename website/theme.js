(() => {
  const root = document.documentElement;
  const system = matchMedia('(prefers-color-scheme: light)');
  const valid = ['system', 'light', 'dark'];
  let preference = 'system';
  try {
    const saved = localStorage.getItem('forge-theme');
    if (valid.includes(saved)) preference = saved;
  } catch {}

  function apply() {
    root.dataset.theme = preference === 'system' ? (system.matches ? 'light' : 'dark') : preference;
  }

  apply();
  system.addEventListener('change', apply);
  document.addEventListener('DOMContentLoaded', () => {
    const select = document.getElementById('theme');
    select.value = preference;
    select.addEventListener('change', () => {
      preference = select.value;
      apply();
      try {
        localStorage.setItem('forge-theme', preference);
      } catch {}
    });
  });
})();
