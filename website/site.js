'use strict';

for (const button of document.querySelectorAll('[data-copy]')) {
  button.addEventListener('click', async () => {
    const status = document.getElementById('copy-status');
    const code = document.getElementById(button.dataset.copy);
    status.textContent = '';
    try {
      await navigator.clipboard.writeText(code.textContent);
      status.textContent = 'Copied';
    } catch {
      const range = document.createRange();
      range.selectNodeContents(code);
      const selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
      status.textContent = 'Command selected. Copy it with your keyboard or context menu.';
    }
  });
}

const output = document.getElementById('output');
if (output) {
  const scenarios = {
    fix: [
      ['accent', '$ forge --demo'],
      ['info', '[tool] go test ./...'],
      ['error', 'FAIL: boundary condition'],
      ['checkpoint', '[checkpoint] Snapshot created'],
      ['info', '[edit] Apply targeted fix'],
      ['info', '[tool] go test ./...'],
      ['success', 'PASS: All packages (simulated)'],
    ],
    explore: [
      ['accent', '> Explore the codebase'],
      ['info', '[tool] list_dir'],
      ['info', '[tool] read_file'],
      ['', 'Core engine uses a typed Session interface.'],
      ['success', 'Exploration complete (simulated)'],
    ],
    undo: [
      ['accent', '> /undo'],
      ['checkpoint', '[checkpoint] Locate previous snapshot'],
      ['info', '[restore] Simulated rollback'],
      ['success', 'Previous state restored (simulated)'],
    ],
  };
  let selected = 'fix';
  let timer;
  const status = document.getElementById('demo-status');
  const run = document.getElementById('run');
  const buttons = document.querySelectorAll('[data-demo]');
  const motion = matchMedia('(prefers-reduced-motion: reduce)');

  function reset() {
    clearTimeout(timer);
    output.textContent = 'Ready. Select Run demo to begin.';
    status.textContent = 'Ready';
    run.removeAttribute('aria-disabled');
  }

  for (const button of buttons) {
    button.addEventListener('click', () => {
      selected = button.dataset.demo;
      for (const option of buttons) option.setAttribute('aria-pressed', String(option === button));
      reset();
    });
  }
  document.getElementById('reset').addEventListener('click', reset);
  run.addEventListener('click', () => {
    if (run.hasAttribute('aria-disabled')) return;
    output.textContent = '';
    run.setAttribute('aria-disabled', 'true');
    status.textContent = 'Running simulation';
    const lines = scenarios[selected];
    let index = 0;

    function appendLine() {
      const [style, line] = lines[index++];
      const span = document.createElement('span');
      span.className = style;
      span.textContent = line + '\n';
      output.append(span);
    }

    function step() {
      appendLine();
      output.scrollTop = output.scrollHeight;
      if (index < lines.length) {
        timer = setTimeout(step, 350);
      } else {
        run.removeAttribute('aria-disabled');
        status.textContent = 'Simulation complete';
      }
    }

    if (motion.matches) {
      while (index < lines.length - 1) appendLine();
    }
    step();
  });
}
