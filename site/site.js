'use strict';

let announcement = 0;
function announce(text) {
  const id = ++announcement;
  const live = document.getElementById('live');
  live.textContent = text;
  return () => { if (id === announcement) live.textContent = ''; };
}

// All demo state is local to this page. Nothing here reaches Rimokon or a real TV.
function demoRemote() {
  const demo = document.querySelector('#demo');
  demo.querySelector('.handset').inert = false;
  demo.querySelector('.hint').hidden = false;
  const button = key => demo.querySelector('[data-key="' + key + '"]');
  const osd = demo.querySelector('.osd');
  const scrub = demo.querySelector('.scrub');
  const duration = 5 * 60;
  let at = 84, volume = 28, muted = false, on = true, playing = false;
  let timer, messageTimer;
  function label(key, text, icon) {
    const el = button(key);
    el.setAttribute('aria-label', text);
    if (icon) el.querySelector('use').setAttribute('href', '#' + icon);
  }
  function update() {
    demo.classList.toggle('off', !on);
    demo.classList.toggle('playing', playing);
    label('power', on ? 'Turn off the TV' : 'Turn on the TV');
    label('toggle', playing ? 'Pause' : 'Play', playing ? 'pause' : 'play');
    label('sound', muted ? 'Unmute' : 'Mute', muted ? 'mute' : 'sound');
    for (const control of demo.querySelectorAll('button')) {
      control.disabled = !on && control !== button('power');
    }
    if (!playing) {
      clearInterval(timer);
      timer = undefined;
    } else if (!timer) {
      timer = setInterval(() => {
        at = (at + 1) % duration;
        drawTime();
      }, 1000);
    }
    scrub.hidden = !on;
    drawTime();
  }
  function drawTime() {
    // The ferry crosses as the film plays
    demo.style.setProperty('--at', at / duration);
    demo.querySelector('#v-at').textContent = clock();
    demo.querySelector('#v-vol').textContent = volume;
  }
  function clock() {
    return Math.floor(at / 60) + ':' + String(at % 60).padStart(2, '0');
  }
  function act(key) {
    if (!on && key !== 'power') return;
    let command, text;
    switch (key) {
      case 'power':
        on = !on;
        playing = false;
        if (!on && demo.contains(document.activeElement)) button('power').focus();
        command = on ? 'on' : 'off';
        text = on ? 'TV on' : 'TV off';
        break;
      case 'toggle':
        playing = !playing;
        command = playing ? 'cast resume' : 'cast pause';
        text = playing ? 'Playing' : 'Paused';
        break;
      case 'up':
      case 'down':
        volume = Math.max(0, Math.min(100, volume + (key === 'up' ? 2 : -2)));
        command = 'vol ' + volume;
        text = 'Volume ' + volume + (muted ? ', muted' : '');
        break;
      case 'sound':
        muted = !muted;
        command = muted ? 'mute' : 'unmute';
        text = muted ? 'Muted' : 'Volume ' + volume;
        break;
      case 'forward':
      case 'back':
        at = Math.max(0, Math.min(duration, at + (key === 'forward' ? 10 : -10)));
        command = 'cast seek ' + (key === 'forward' ? '+10' : '-10');
        text = clock() + ' of 5:00';
        break;
    }
    update();
    document.querySelector('#command').textContent = 'rimokon ' + command;
    announce(text);
    clearTimeout(messageTimer);
    osd.textContent = text;
    osd.hidden = !on;
    messageTimer = setTimeout(() => { osd.hidden = true; }, 1800);
  }
  demo.addEventListener('click', event => {
    const key = event.target.closest('[data-key]')?.dataset.key;
    if (key) act(key);
  });
  demo.addEventListener('keydown', event => {
    if (event.metaKey || event.ctrlKey || event.altKey) return;
    const keys = {ArrowLeft:'back', ArrowRight:'forward', ArrowUp:'up', ArrowDown:'down', m:'sound', p:'power'};
    if (Object.hasOwn(keys, event.key)) {
      event.preventDefault();
      if (!event.repeat || event.key.startsWith('Arrow')) act(keys[event.key]);
    }
  });
}

function navigation() {
  const menu = document.querySelector('.menu');
  const nav = document.querySelector('#nav');
  function expand(open) {
    menu.setAttribute('aria-expanded', String(open));
    nav.classList.toggle('visible', open);
    // In the mobile layout the links appear below the button, but precede it in the DOM.
    if (open) nav.querySelector('a').focus();
  }
  menu.hidden = false;
  document.querySelector('.mast').classList.add('ready');
  menu.addEventListener('click', () => expand(!nav.classList.contains('visible')));
  nav.addEventListener('click', () => expand(false));
  document.addEventListener('keydown', event => {
    if (event.key === 'Escape' && nav.classList.contains('visible')) {
      expand(false);
      menu.focus();
    }
  });
}

function recording() {
  const image = document.querySelector('#remote-gif');
  const still = image.getAttribute('src');
  const button = document.querySelector('#gif-toggle');
  button.hidden = false;
  function play(moving) {
    button.textContent = moving ? 'Pause the recording' : 'Play the recording';
    button.setAttribute('aria-pressed', String(moving));
    image.src = moving ? image.dataset.anim : still;
  }
  button.addEventListener('click', () => play(button.getAttribute('aria-pressed') !== 'true'));
  return () => { if (button.getAttribute('aria-pressed') === 'true') play(false); };
}

function choices() {
  const stopRecording = recording();
  const groups = document.querySelectorAll('[data-switch]');
  const install = document.querySelector('.methods');
  const isLinux = /Linux/.test(navigator.userAgent) && !/Android/.test(navigator.userAgent);
  function show(group, value) {
    group.dataset.value = value;
    for (const button of group.querySelectorAll('[data-show]')) {
      const panel = document.getElementById(button.dataset.show);
      const selected = button.dataset.show === value;
      panel.hidden = !selected;
      button.setAttribute('aria-controls', panel.id);
      button.setAttribute('aria-pressed', String(selected));
    }
    if (group.classList.contains('remotes') && value !== 'omarchy') stopRecording();
  }
  for (const group of groups) {
    const first = group.querySelector('[aria-pressed=true]');
    show(group, group === install && isLinux ? 'get-aur' : first.dataset.show);
    group.querySelector('.switcher').addEventListener('click', event => {
      const button = event.target.closest('[data-show]');
      if (button) show(group, button.dataset.show);
    });
    group.classList.add('ready');
  }
  // Preserve links to individual clients, commands and hidden setup details.
  function reveal() {
    const target = document.getElementById(location.hash.slice(1));
    if (!target) return;
    let changed = false;
    const group = target.closest('[data-switch]');
    const panel = target.closest('article,figure,.display-demo > p');
    if (panel && group && panel.hidden) {
      show(group, panel.id);
      changed = true;
    }
    const details = target.closest('details');
    if (details && !details.open) {
      details.open = true;
      changed = true;
    }
    if (changed) target.scrollIntoView();
  }
  window.addEventListener('hashchange', reveal);
  reveal();
}

function clipboard() {
  for (const button of document.querySelectorAll('[data-copy]')) {
    const code = document.getElementById(button.dataset.copy);
    let timer;
    button.hidden = false;
    const label = button, name = button.textContent;
    button.addEventListener('click', async () => {
      clearTimeout(timer);
      let clearAnnouncement;
      try {
        await navigator.clipboard.writeText(code.textContent);
        label.textContent = 'Copied';
        clearAnnouncement = announce('Copied to the clipboard');
      } catch {
        window.getSelection().selectAllChildren(code);
        label.textContent = 'Selected';
        clearAnnouncement = announce('Text selected. Use your keyboard to copy it.');
      }
      clearTimeout(timer);
      timer = setTimeout(() => { label.textContent = name; clearAnnouncement(); }, 2000);
    });
  }
}

function compatibility() {
  const region = document.querySelector('.tbl');
  const mark = () => {
    if (region.scrollHeight > region.clientHeight || region.scrollWidth > region.clientWidth) {
      region.tabIndex = 0;
    } else {
      region.removeAttribute('tabindex');
    }
  };
  document.querySelector('.pick').addEventListener('change', () => {
    region.scrollTo(0, 0);
    mark();
  });
  window.addEventListener('resize', mark);
  mark();
}

demoRemote();
navigation();
choices();
clipboard();
compatibility();
