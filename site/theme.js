(function () {
  const systemDark = window.matchMedia('(prefers-color-scheme: dark)');
  const valid = ['light', 'dark'];
  const labels = {
    zh: '切换和纸 / 墨色主题',
    en: 'Toggle Washi / Sumi theme',
    ja: '和紙 / 墨テーマを切り替え'
  };
  let saved;
  try {
    saved = [localStorage.getItem('hoshi-theme'), localStorage.getItem('hanashi-theme')]
      .find(v => valid.includes(v));
  } catch {}

  function applyTheme() {
    // Default to calm Washi light unless user explicitly chose dark or prefers dark.
    const theme = saved || (systemDark.matches ? 'dark' : 'light');
    document.documentElement.dataset.theme = theme;
    const meta = document.querySelector('meta[name="theme-color"]');
    if (meta) meta.content = theme === 'dark' ? '#141311' : '#f7f5f0';
    const btn = document.querySelector('#theme');
    if (btn) {
      btn.setAttribute('aria-pressed', String(theme === 'dark'));
      btn.textContent = theme === 'dark' ? '○' : '●';
    }
  }

  applyTheme();
  systemDark.addEventListener('change', applyTheme);
  document.addEventListener('DOMContentLoaded', () => {
    applyTheme();
    const btn = document.querySelector('#theme');
    if (!btn) return;
    const lang = (document.documentElement.lang || 'zh').split('-')[0];
    btn.setAttribute('aria-label', labels[lang] || labels.zh);
    btn.title = labels[lang] || labels.zh;
    btn.addEventListener('click', () => {
      saved = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark';
      try { localStorage.setItem('hoshi-theme', saved); } catch {}
      applyTheme();
    });
  });
})();
