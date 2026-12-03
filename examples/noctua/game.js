(() => {
  'use strict';
  const $ = (id) => document.getElementById(id);
  const specimens = window.NOCTUA_SPECIMENS;
  const byId = new Map(
    specimens.map((specimen, i) => [specimen.id, { ...specimen, number: i + 1 }]),
  );
  const rarityNames = ['普通', '稀有', '史诗', '传说'];
  const sequence = ['一', '二', '三', '四', '五'];
  const touchMode = matchMedia('(hover: none)');
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');
  const icon = (name, classes = 'icon') =>
    `<svg class="${classes}" aria-hidden="true"><use href="#i-${name}"/></svg>`;
  const pad = (value, digits = 2) => String(value).padStart(digits, '0');
  const clamp = (value) => Math.max(0, Math.min(1, value));
  const wait = (ms) => new Promise((resolve) => setTimeout(resolve, reduced.matches ? 0 : ms));
  const stage = $('stage'),
    board = $('workbench'),
    action = $('action');
  const seal = $('seal-zone'),
    deck = $('deck'),
    mount = $('deck-position'),
    turner = $('deck-turner');
  const foil = new window.NoctuaFoil(stage, $('foil'), $('pack-fallback'));
  let phase = 'sealed',
    view = 'bench',
    filter = 'all',
    index = 0,
    gesture = null;

  // One independent journal entry per pack. A refresh or a second tab cannot
  // award the same card twice: its position in the pack is the receipt.
  const PREFIX = 'noctua.v1.',
    PACK = PREFIX + 'pack.';
  const records = new Map();
  function storageFailed() {
    $('save-label').textContent = '本次收藏仅在当前页面保留';
  }
  function validPack(record) {
    return (
      record &&
      typeof record.id === 'string' &&
      Number.isFinite(record.started) &&
      Array.isArray(record.cards) &&
      record.cards.length === 5 &&
      new Set(record.cards).size === 5 &&
      record.cards.every((id) => byId.has(id)) &&
      Number.isInteger(record.seen) &&
      record.seen >= 0 &&
      record.seen <= 5 &&
      Array.isArray(record.newCards)
    );
  }
  function parsePack(raw) {
    try {
      const record = JSON.parse(raw);
      return validPack(record) ? record : null;
    } catch {
      return null;
    }
  }
  function readPreference(key, fallback) {
    try {
      return localStorage.getItem(PREFIX + key) ?? fallback;
    } catch {
      return fallback;
    }
  }
  try {
    for (let i = 0; i < localStorage.length; i++) {
      const key = localStorage.key(i);
      if (!key?.startsWith(PACK)) continue;
      const record = parsePack(localStorage.getItem(key));
      if (record) records.set(record.id, record);
    }
  } catch {
    storageFailed();
  }
  function rememberSession(id) {
    try {
      sessionStorage.setItem(PREFIX + 'workbench', id);
    } catch {
      /* local journal still works */
    }
  }
  function restoreSession() {
    try {
      const id = sessionStorage.getItem(PREFIX + 'workbench');
      if (id === 'sealed') return null;
      if (records.has(id)) return records.get(id);
    } catch {
      /* use the last unfinished pack */
    }
    return (
      [...records.values()].filter((r) => !r.done).sort((a, b) => b.started - a.started)[0] || null
    );
  }
  let active = restoreSession();
  function writePack(record) {
    records.set(record.id, record);
    try {
      const previous = parsePack(localStorage.getItem(PACK + record.id));
      if (previous) {
        record.seen = Math.max(record.seen, previous.seen);
        record.done ||= previous.done;
      }
      localStorage.setItem(PACK + record.id, JSON.stringify(record));
    } catch {
      storageFailed();
    }
    rememberSession(record.id);
  }
  function collection() {
    const counts = new Map();
    for (const record of records.values()) {
      for (const id of record.cards.slice(0, record.seen))
        counts.set(id, (counts.get(id) || 0) + 1);
    }
    return counts;
  }
  function drawPack() {
    const remaining = [...byId.values()],
      cards = [],
      counts = collection();
    const randoms = crypto.getRandomValues(new Uint32Array(10));
    for (let i = 0; i < 5; i++) {
      const weights = (i === 4 ? [0, 70, 25, 5] : [54, 32, 12, 2]).map((w, r) =>
        remaining.some((s) => s.rarity === r) ? w : 0,
      );
      let pick = (randoms[2 * i] / 4294967296) * weights.reduce((a, b) => a + b);
      const tier = weights.findIndex((weight) => (pick -= weight) < 0);
      const available = remaining.filter((s) => s.rarity === tier);
      const specimen = available[Math.floor((randoms[2 * i + 1] / 4294967296) * available.length)];
      cards.push(specimen.id);
      remaining.splice(remaining.indexOf(specimen), 1);
    }
    const id =
      crypto.randomUUID?.() ||
      Array.from(crypto.getRandomValues(new Uint32Array(4)), (n) => n.toString(16)).join('-');
    return {
      id,
      started: Date.now(),
      cards,
      seen: 0,
      done: false,
      newCards: cards.filter((id) => !counts.has(id)),
    };
  }

  // All sound is synthesized locally, and the audio context starts on a gesture.
  let soundOn = readPreference('sound', 'on') === 'on',
    audio = null,
    noiseBuffer = null;
  function unlockSound() {
    if (!soundOn) return;
    try {
      const Context = window.AudioContext || window.webkitAudioContext;
      if (!Context) return;
      audio ||= new Context();
      if (audio.state === 'suspended') audio.resume().catch(() => {});
    } catch {
      /* audio is optional */
    }
  }
  function tone(hz, delay, length, gain, type = 'sine') {
    if (!soundOn || !audio || audio.state !== 'running') return;
    const t = audio.currentTime + delay,
      osc = audio.createOscillator(),
      volume = audio.createGain();
    osc.type = type;
    osc.frequency.setValueAtTime(hz, t);
    volume.gain.setValueAtTime(0.0001, t);
    volume.gain.exponentialRampToValueAtTime(gain, t + 0.014);
    volume.gain.exponentialRampToValueAtTime(0.0001, t + length);
    osc.connect(volume).connect(audio.destination);
    osc.start(t);
    osc.stop(t + length + 0.02);
    osc.onended = () => {
      osc.disconnect();
      volume.disconnect();
    };
  }
  function rustle(duration = 0.28, gain = 0.055, hz = 2200) {
    if (!soundOn || !audio || audio.state !== 'running') return;
    if (!noiseBuffer) {
      noiseBuffer = audio.createBuffer(1, audio.sampleRate, audio.sampleRate);
      const samples = noiseBuffer.getChannelData(0);
      for (let i = 0; i < samples.length; i++)
        samples[i] = (Math.random() * 2 - 1) * (0.58 + 0.42 * Math.sin(i * 0.009) ** 2);
    }
    const t = audio.currentTime,
      buffer = audio.createBufferSource(),
      band = audio.createBiquadFilter(),
      volume = audio.createGain();
    buffer.buffer = noiseBuffer;
    band.type = 'bandpass';
    band.frequency.setValueAtTime(hz, t);
    band.Q.value = 0.8;
    band.frequency.exponentialRampToValueAtTime(hz * 0.53, t + duration);
    volume.gain.setValueAtTime(0.0001, t);
    volume.gain.exponentialRampToValueAtTime(gain, t + 0.014);
    volume.gain.exponentialRampToValueAtTime(0.0001, t + duration);
    buffer.connect(band).connect(volume).connect(audio.destination);
    buffer.start(t, Math.random() * 0.22, duration);
    buffer.onended = () => {
      buffer.disconnect();
      band.disconnect();
      volume.disconnect();
    };
  }
  function chime(rarity) {
    const notes = [1, 1.25, 1.5, 2, 2.5].slice(0, 2 + rarity);
    notes.forEach((factor, i) =>
      tone(350 * factor, i * 0.075, 0.42 + rarity * 0.12, 0.042 / (1 + i * 0.25)),
    );
  }
  function soundLabel() {
    $('sound').setAttribute('aria-pressed', String(soundOn));
    $('sound').innerHTML =
      icon(soundOn ? 'sound' : 'muted') + `<span>音效${soundOn ? '开' : '关'}</span>`;
  }
  $('sound').addEventListener('click', () => {
    soundOn = !soundOn;
    soundLabel();
    try {
      localStorage.setItem(PREFIX + 'sound', soundOn ? 'on' : 'off');
    } catch {
      /* preference is optional */
    }
    if (soundOn) {
      unlockSound();
      tone(520, 0.02, 0.2, 0.025);
    } else if (audio) {
      audio.suspend().catch(() => {});
    }
  });

  function ink(s) {
    return `--ink:${s.ink};--ground:${s.ground}`;
  }
  function rarity(s) {
    return `<span class="rarity"><span aria-hidden="true" class="rarity-mark">${'<i></i>'.repeat(s.rarity + 1)}</span>${rarityNames[s.rarity]}</span>`;
  }
  function image(s) {
    return `<img src="assets/specimens/${s.id}.webp" alt="" draggable="false">`;
  }
  function front(s) {
    return `<span class="card-front" data-rarity="${s.rarity}" style="${ink(s)}"><span class="card-engraving" aria-hidden="true"></span><span class="print-header"><b>NOCTUA</b><small>Nº ${pad(s.number, 3)}</small></span><span class="specimen-art">${image(s)}</span><span class="print-type"><strong>${s.name}</strong><em lang="la">${s.latin}</em><span class="print-rule">${rarity(s)}</span></span></span>`;
  }
  function back() {
    return `<span class="card-back"><span class="card-back-dial"></span><span class="back-name">NOCTUA</span>${icon('moth', 'back-moth')}<span class="back-series">THE NOCTURNE ATLAS</span></span>`;
  }
  function featureTile(s) {
    return `<button class="specimen-tile" type="button" data-specimen="${s.id}" style="${ink(s)}"><span class="tile-art">${image(s)}</span><span class="tile-info">${rarity(s)}<strong class="tile-name">${s.name}</strong><span class="latin" lang="la">${s.latin}</span></span><span class="tile-no">Nº ${pad(s.number, 3)}</span>${icon('diag', 'icon tile-go')}</button>`;
  }
  $('featured-grid').innerHTML = ['moon', 'sunset', 'emperor']
    .map((id) => featureTile(byId.get(id)))
    .join('');
  deck.querySelector('.deck-pile').innerHTML = back();
  function paintArchive() {
    const counts = collection();
    $('owned-count').textContent = pad(counts.size);
    $('pack-count').textContent = `已拆 ${records.size} 包`;
    const visible = [...byId.values()]
      .reverse()
      .filter((s) => filter === 'all' || counts.has(s.id) === (filter === 'owned'));
    $('archive-grid').innerHTML = visible
      .map((s) => {
        const owned = counts.get(s.id) || 0;
        return `<button class="archive-item" data-specimen="${s.id}" style="${ink(s)}">${rarity(s)}<span class="tile-no">Nº ${pad(s.number, 3)}</span><span class="archive-art">${image(s)}</span><strong class="archive-name">${s.name}</strong><span class="latin" lang="la">${s.latin}</span><span class="ownership ${owned ? '' : 'is-missing'}">${owned ? `已收藏 × ${owned}` : '待收集'}</span></button>`;
      })
      .join('');
    $('empty').hidden = visible.length > 0;
    $('empty').querySelector('p').textContent =
      filter === 'owned' ? '第一格还空着，去拆开你的第一包吧。' : '这十二枚标本，你已经集齐了。';
    document
      .querySelectorAll('[data-filter]')
      .forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.filter === filter)));
  }
  function setView(next, resetFilter = false) {
    view = next;
    if (resetFilter) filter = 'all';
    $('bench-view').hidden = next !== 'bench';
    $('archive-view').hidden = next !== 'archive';
    $('nav-bench').setAttribute('aria-pressed', String(next === 'bench'));
    $('nav-archive').setAttribute('aria-pressed', String(next === 'archive'));
    foil.show(next === 'bench' && ['sealed', 'dragging', 'settling', 'arriving', 'opening'].includes(phase));
    if (next === 'archive') paintArchive();
    else foil.resize();
    window.scrollTo({ top: 0, behavior: 'instant' });
  }
  $('nav-archive').onclick = () => setView('archive');
  $('see-all').onclick = () => {
    setView('archive', true);
    $('nav-archive').focus({ preventScroll: true });
  };
  for (const id of ['brand', 'nav-bench']) $(id).onclick = () => setView('bench');
  $('empty').querySelector('button').onclick = () => {
    setView('bench');
    action.focus({ preventScroll: true });
  };
  document.querySelector('.filters').onclick = (event) => {
    const btn = event.target.closest('[data-filter]');
    if (btn) {
      filter = btn.dataset.filter;
      paintArchive();
    }
  };

  const modal = $('modal');
  function openModal(markup) {
    $('modal-content').innerHTML = markup;
    modal.showModal();
    foil.pause(true);
  }
  function showDetail(id) {
    const s = byId.get(id);
    if (!s) return;
    const count = collection().get(id) || 0;
    openModal(
      `<div class="detail-layout"><div class="detail-art" aria-hidden="true">${front(s)}</div><div style="${ink(s)}"><div class="detail-number">SPECIMEN Nº ${pad(s.number, 3)}</div>${rarity(s)}<h2 id="modal-title">${s.name}</h2><p class="latin" lang="la">${s.latin}</p><p class="detail-note">${s.note}</p><p class="detail-count">${count ? `已收藏 ${count} 张` : '尚未收集'}</p></div></div>`,
    );
  }
  document.addEventListener('click', (event) => {
    const tile = event.target.closest('button[data-specimen]');
    if (tile) showDetail(tile.dataset.specimen);
  });
  $('help').onclick = () =>
    openModal(
      `<h2 id="modal-title">玩法手记</h2><ol class="help-list"><li><strong>撕开封口</strong><p>按住卡包顶部向右拖动，也可以直接点击「撕开卡包」。</p></li><li><strong>逐张翻看</strong><p>点击卡叠或按空格键翻牌。移动指针可倾斜卡面，触屏上横滑也能抽出下一张。</p></li><li><strong>收入藏品册</strong><p>每包五张，包内标本各不相同。最后一张至少为稀有，已揭晓的卡片自动收藏。</p></li></ol><p class="help-tail">进度随当前浏览器保存。中途刷新，仍可继续这一包。</p>`,
    );
  modal.querySelector('.modal-close').onclick = () => modal.close();
  modal.addEventListener('click', (e) => {
    if (e.target === modal) modal.close();
  });
  modal.addEventListener('close', () => foil.pause(false));

  function setPhase(next) {
    phase = next;
    board.dataset.phase = next;
  }
  function status(text) {
    $('stage-status').textContent = text;
  }
  function hint(name, text) {
    $('stage-hint').innerHTML = icon(name) + `<span>${text}</span>`;
  }
  function button(label, disabled = false, symbol = 'cards') {
    action.disabled = disabled;
    action.innerHTML = icon(symbol) + `<span>${label}</span>` + icon('arrow', 'icon arrow');
  }
  function copy(kicker, edition, title, english, description) {
    $('hero-kicker').textContent = kicker;
    $('hero-edition').textContent = edition;
    $('hero-title').textContent = title;
    $('hero-english').textContent = english;
    $('hero-description').textContent = description;
  }
  function stats(first, firstLabel, second, secondLabel) {
    $('reveal-dots').hidden = true;
    $('set-stats').hidden = false;
    $('set-stats').innerHTML =
      `<div><strong>${pad(first)}</strong><span>${firstLabel}</span></div><i></i><div><strong>${pad(second)}</strong><span>${secondLabel}</span></div>`;
  }
  function dots(seen) {
    $('set-stats').hidden = true;
    $('reveal-dots').hidden = false;
    $('reveal-dots').innerHTML =
      Array.from(
        { length: 5 },
        (_, i) => `<b aria-hidden="true" class="${i < seen ? 'lit' : ''}"></b>`,
      ).join('') + `<span>已揭晓 ${seen} / 5</span>`;
  }
  function announce(text) {
    $('announcer').textContent = text;
  }
  function sealed() {
    setPhase('sealed');
    delete board.dataset.rarity;
    active = null;
    index = 0;
    gesture = null;
    rememberSession('sealed');
    seal.hidden = false;
    mount.hidden = true;
    $('fan').hidden = true;
    $('fan').replaceChildren();
    foil.set(0);
    foil.show(view === 'bench');
    copy(
      '系列 01',
      'VOL. I · LEPIDOPTERA',
      '夜翅秘典',
      'The Nocturne Atlas',
      '沿着烫金封口，向右撕开卡包。',
    );
    $('hero-description').append(
      document.createElement('br'),
      '逐张翻开，让鳞翅标本落入你的藏品册。',
    );
    stats(5, '每包卡数', 12, '系列藏品');
    button('撕开卡包', false, 'pack');
    status('待拆封');
    hint('hand', '沿卡包封口向右拖动');
  }
  function prepareCard(position, faceUp = false) {
    index = position;
    turner.replaceChildren();
    turner.classList.toggle('flipped', faceUp);
    turner.innerHTML = back() + front(byId.get(active.cards[index]));
    mount.classList.toggle('last-card', index === 4);
    mount.hidden = false;
    deck.style.setProperty('--tilt-x', '-4deg');
    deck.style.setProperty('--tilt-y', '1deg');
    deck.style.setProperty('--glint', '50%');
  }
  function ready() {
    setPhase('ready');
    seal.hidden = true;
    foil.show(false);
    prepareCard(0);
    deck.disabled = false;
    copy(
      '系列 01',
      'THE SPECIMEN DECK',
      '静候揭晓',
      'The First Reveal',
      '封口已经打开。翻过第一张卡片，看看哪位夜行访客落在了你的手心。',
    );
    dots(0);
    button('翻开第一张');
    deck.setAttribute('aria-label', '翻开第一张卡片');
    status('已拆封');
    hint('cards', '点击卡叠或按空格翻牌');
  }
  function cardCopy(s) {
    board.dataset.rarity = String(s.rarity);
    board.style.setProperty('--specimen-hue', s.ink);
    copy(
      rarityNames[s.rarity] + '标本',
      `SPECIMEN Nº ${pad(s.number, 3)}`,
      s.name,
      s.latin,
      s.note,
    );
    status(active.newCards.includes(s.id) ? '首次收集' : '重复收藏');
    dots(index + 1);
  }
  function revealed() {
    setPhase('revealed');
    const s = byId.get(active.cards[index]);
    cardCopy(s);
    deck.disabled = false;
    const label = index === 4 ? '查看本包珍藏' : '抽出下一张';
    button(label);
    deck.setAttribute('aria-label', label);
    hint(
      index === 4 ? 'book' : 'hand',
      index === 4
        ? '五张标本均已收入藏品册'
        : touchMode.matches
          ? '轻点或横滑卡片，揭晓下一张'
          : '移动指针查看卡面光泽',
    );
  }
  function summary(save = true) {
    delete board.dataset.rarity;
    setPhase('summary');
    if (save) {
      active.done = true;
      writePack(active);
    }
    foil.show(false);
    seal.hidden = true;
    mount.hidden = true;
    copy(
      '开包完成',
      'PACK RECAP',
      '本包珍藏',
      'Collected After Dark',
      `五张标本卡已收入藏品册，其中 ${active.newCards.length} 种是首次收集。`,
    );
    stats(active.newCards.length, '新增种类', collection().size, '已集种类');
    button('再拆一包', false, 'pack');
    status('收藏完成');
    hint('book', '点击卡片可查看标本详情');
    const fan = $('fan');
    fan.hidden = false;
    fan.innerHTML = active.cards
      .map((id, i) => {
        const s = byId.get(id),
          n = i - 2;
        return `<button type="button" class="fan-item" data-specimen="${id}" aria-label="查看${s.name}" style="--spread:${n * 48}%;--rise:${Math.abs(n) * 4}%;--angle:${n * 8}deg;--order:${i + 1}">${front(s)}</button>`;
      })
      .join('');
    if (save) {
      [...fan.children].forEach((el, i) =>
        el.animate(
          [
            { opacity: 0, translate: '0 24px' },
            { opacity: 1, translate: '0 0' },
          ],
          {
            duration: reduced.matches ? 1 : 430,
            delay: reduced.matches ? 0 : i * 55,
            fill: 'backwards',
            easing: 'ease-out',
          },
        ),
      );
      announce(`本包完成，五张已入册，新增 ${active.newCards.length} 种标本。`);
    }
  }
  function restorePack() {
    foil.show(false);
    seal.hidden = true;
    $('fan').hidden = true;
    if (active.done) summary(false);
    else if (active.seen) {
      prepareCard(active.seen - 1, true);
      revealed();
    } else ready();
  }

  function tween(duration, update) {
    if (reduced.matches || duration <= 0) {
      update(1);
      return Promise.resolve();
    }
    return new Promise((resolve) => {
      const start = performance.now();
      function step(now) {
        const t = clamp((now - start) / duration);
        update(t);
        if (t < 1) requestAnimationFrame(step);
        else resolve();
      }
      requestAnimationFrame(step);
    });
  }
  function animate(element, frames, time, easing = 'cubic-bezier(.22,.7,.22,1)') {
    const effect = element.animate(frames, {
      duration: reduced.matches ? 1 : time,
      easing,
      fill: 'both',
    });
    return effect.finished.catch(() => {}).then(() => effect);
  }
  function burst(color, count, x = 0.5, y = 0.5, wide = false) {
    if (reduced.matches || view !== 'bench') return;
    const fragment = document.createDocumentFragment();
    for (let i = 0; i < count; i++) {
      const p = document.createElement('i'),
        angle = Math.random() * Math.PI * 2;
      const travel = (wide ? 45 : 15) + Math.random() * (wide ? 112 : 58);
      p.className = 'spark-particle';
      p.style.cssText = `left:${(x + (Math.random() - 0.5) * 0.06) * 100}%;top:${(y + (Math.random() - 0.5) * 0.09) * 100}%;--s:${1 + Math.random() * 2.8}px;--dx:${Math.cos(angle) * travel}px;--dy:${Math.sin(angle) * travel - 17}px;--p-color:${color};--life:${0.45 + Math.random() * 0.65}s`;
      p.addEventListener('animationend', () => p.remove(), { once: true });
      fragment.append(p);
    }
    $('particles').append(fragment);
  }
  async function openPack(from = 0) {
    if (!['sealed', 'dragging'].includes(phase)) return;
    setPhase('opening');
    gesture = null;
    seal.hidden = true;
    button('正在拆封', true, 'pack');
    status('封口撕开中');
    hint('hand', '封条正在展开');
    unlockSound();
    active = drawPack();
    writePack(active);
    rustle(0.45, 0.11, 3300);
    let flecks = 0;
    await tween(650 * (1 - from), (t) => {
      const progress = from + (1 - from) * (1 - (1 - t) ** 1.45);
      foil.set(progress);
      if (Math.floor(progress * 5) > flecks) {
        flecks = Math.floor(progress * 5);
        burst('#ded4a8', 3, 0.32 + progress * 0.36, 0.18);
      }
    });
    prepareCard(0);
    deck.disabled = true;
    rustle(0.33, 0.085, 1600);
    const extraction = animate(
      mount,
      [
        { transform: 'translate(-50%,-42%) rotate(5deg) scale(.93)' },
        { transform: 'translate(-49%,-59%) rotate(-2deg) scale(.99)', offset: 0.58 },
        { transform: 'translate(-50%,-50%) rotate(0) scale(1)' },
      ],
      800,
    );
    await tween(770, (t) => foil.set(1, t * t * (3 - 2 * t)));
    (await extraction).cancel();
    ready();
    syncAdvancedPack();
    announce('卡包已拆开。点击卡叠，翻开第一张。');
  }
  async function reveal() {
    if (!['ready', 'drawing'].includes(phase)) return;
    setPhase('flipping');
    deck.disabled = true;
    button('正在翻牌', true);
    status(`第 ${index + 1} 张`);
    unlockSound();
    rustle(0.16, 0.052, 2100);
    const specimen = byId.get(active.cards[index]);
    const flip = animate(
      turner,
      [
        { transform: 'rotateY(0deg) translateZ(0)' },
        { transform: 'rotateY(88deg) translateZ(15px) rotateZ(-2deg)', offset: 0.42 },
        { transform: 'rotateY(185deg) translateZ(1px)', offset: 0.84 },
        { transform: 'rotateY(180deg) translateZ(0)' },
      ],
      780,
      'cubic-bezier(.38,.07,.16,1)',
    );
    await wait(290);
    active.seen = Math.max(active.seen, index + 1);
    writePack(active);
    cardCopy(specimen);
    chime(specimen.rarity);
    burst(specimen.ink, 8 + specimen.rarity * 9, 0.5, 0.48, true);
    if (view === 'archive') paintArchive();
    const effect = await flip;
    turner.classList.add('flipped');
    effect.cancel();
    revealed();
    syncAdvancedPack();
    announce(`第${sequence[index]}张，${rarityNames[specimen.rarity]}标本，${specimen.name}。`);
  }
  async function drawNext(direction = -1) {
    if (phase !== 'revealed') return;
    if (index === 4) {
      summary();
      return;
    }
    setPhase('drawing');
    deck.disabled = true;
    button('正在抽卡', true);
    unlockSound();
    rustle(0.23, 0.065, 2500);
    const slide = await animate(
      turner,
      [
        { opacity: 1, transform: 'rotateY(180deg)' },
        {
          opacity: 0.9,
          offset: 0.5,
          transform: `translate3d(${direction * 27}%, -9%, 20px) rotateZ(${direction * 9}deg) rotateY(173deg)`,
        },
        {
          opacity: 0,
          transform: `translate3d(${direction * 67}%, -13%, 24px) rotateZ(${direction * 17}deg) rotateY(158deg)`,
        },
      ],
      340,
    );
    prepareCard(index + 1);
    slide.cancel();
    await wait(80);
    await reveal();
  }
  async function nextPack() {
    sealed();
    setPhase('arriving');
    seal.hidden = true;
    button('正在换包', true, 'pack');
    status('新包就位');
    const wrapper = $('pack-fallback').hidden ? $('foil') : $('pack-fallback');
    const lift = await animate(
      wrapper,
      [
        { opacity: 0, translate: '0 16px' },
        { opacity: 1, translate: '0 0' },
      ],
      280,
    );
    lift.cancel();
    setPhase('sealed');
    await openPack();
  }
  function advance(direction = -1) {
    unlockSound();
    if (phase === 'sealed') void openPack();
    else if (phase === 'ready') void reveal();
    else if (phase === 'revealed') void drawNext(direction);
    else if (phase === 'summary') void nextPack();
  }
  action.onclick = () => advance();
  let swipe = null,
    suppressDeckClickUntil = 0;
  function releaseCard() {
    swipe = null;
    turner.classList.remove('held');
    turner.style.removeProperty('--pull');
    turner.style.removeProperty('--roll');
  }
  deck.addEventListener('pointerdown', (e) => {
    if (!e.isPrimary || e.button !== 0 || !['ready', 'revealed'].includes(phase)) return;
    swipe = { id: e.pointerId, x: e.clientX, y: e.clientY };
    deck.setPointerCapture(e.pointerId);
    turner.classList.add('held');
    unlockSound();
  });
  deck.addEventListener('pointermove', (e) => {
    if (!swipe || e.pointerId !== swipe.id || reduced.matches) return;
    const px = e.clientX - swipe.x;
    turner.style.setProperty('--pull', `${Math.max(-65, Math.min(65, px * 0.55))}px`);
    turner.style.setProperty('--roll', `${Math.max(-8, Math.min(8, px * 0.07))}deg`);
    if (e.pointerType === 'touch')
      deck.style.setProperty('--glint', `${clamp(0.5 - px / 170) * 100}%`);
  });
  deck.addEventListener('pointercancel', releaseCard);
  deck.addEventListener('lostpointercapture', releaseCard);
  deck.addEventListener('pointerup', (e) => {
    if (!swipe || swipe.id !== e.pointerId) return;
    const dx = e.clientX - swipe.x,
      dy = e.clientY - swipe.y;
    releaseCard();
    if (Math.max(Math.abs(dx), Math.abs(dy)) > 8) {
      suppressDeckClickUntil = performance.now() + 450;
      if (Math.abs(dx) > 38 && Math.abs(dy) < 60) advance(Math.sign(dx));
    } else suppressDeckClickUntil = 0;
  });
  deck.onclick = () => {
    if (performance.now() >= suppressDeckClickUntil) advance();
  };
  function settleTear(from) {
    setPhase('settling');
    seal.hidden = false;
    button('撕开卡包', true, 'pack');
    void tween(230, (t) => foil.set(from * (1 - t) ** 2)).then(() => {
      setPhase('sealed');
      button('撕开卡包', false, 'pack');
      status('待拆封');
    });
  }
  seal.addEventListener('pointerdown', (e) => {
    if (phase !== 'sealed' || !e.isPrimary || e.button !== 0) return;
    e.preventDefault();
    unlockSound();
    setPhase('dragging');
    seal.setPointerCapture(e.pointerId);
    gesture = { id: e.pointerId, x: e.clientX, y: e.clientY, progress: 0, lastTick: 0, moved: 0 };
    status('拖动撕封');
  });
  seal.addEventListener('pointermove', (e) => {
    if (!gesture || e.pointerId !== gesture.id) return;
    const delta = e.clientX - gesture.x;
    gesture.moved = Math.max(gesture.moved, Math.hypot(delta, e.clientY - gesture.y));
    gesture.progress = clamp(delta / (seal.offsetWidth * 0.83));
    foil.set(gesture.progress);
    const tick = Math.floor(gesture.progress * 7);
    if (tick > gesture.lastTick) {
      rustle(0.08, 0.045, 2700);
      gesture.lastTick = tick;
    }
    if (gesture.progress >= 0.99) void openPack(gesture.progress);
  });
  function releaseSeal(e, cancelled) {
    if (!gesture || e.pointerId !== gesture.id) return;
    const { progress, moved } = gesture;
    gesture = null;
    if (!cancelled && (progress >= 0.6 || moved < 6)) void openPack(progress);
    else settleTear(progress);
  }
  seal.addEventListener('pointerup', (e) => releaseSeal(e, false));
  seal.addEventListener('pointercancel', (e) => releaseSeal(e, true));
  seal.addEventListener('lostpointercapture', (e) => releaseSeal(e, true));
  seal.addEventListener('click', (e) => {
    e.stopPropagation();
    if (e.detail === 0 && phase === 'sealed') advance();
  });
  stage.addEventListener('click', (e) => {
    if (phase !== 'sealed' || e.target.closest('button')) return;
    const b = stage.getBoundingClientRect(),
      x = Math.abs(e.clientX - b.left - b.width / 2),
      y = Math.abs(e.clientY - b.top - b.height / 2);
    if (x < foil.state.height * 0.35 && y < foil.state.height * 0.49) advance();
  });
  stage.addEventListener('pointermove', (e) => {
    if (e.pointerType === 'touch' || reduced.matches) return;
    const b = stage.getBoundingClientRect(),
      x = clamp((e.clientX - b.left) / b.width) * 2 - 1,
      y = clamp((e.clientY - b.top) / b.height) * 2 - 1;
    foil.pointer(x, y);
    deck.style.setProperty('--tilt-x', `${x * 13}deg`);
    deck.style.setProperty('--tilt-y', `${-y * 9}deg`);
    deck.style.setProperty('--glint', `${50 - x * 48}%`);
  });
  stage.addEventListener('pointerleave', () => {
    foil.pointer(0, 0);
    deck.style.setProperty('--tilt-x', '-4deg');
    deck.style.setProperty('--tilt-y', '1deg');
    deck.style.setProperty('--glint', '50%');
  });
  document.addEventListener('keydown', (e) => {
    if (
      view !== 'bench' ||
      modal.open ||
      e.repeat ||
      e.code !== 'Space' ||
      e.altKey ||
      e.ctrlKey ||
      e.metaKey
    )
      return;
    if (
      e.target.closest('a,button,input,select,textarea') &&
      !e.target.closest('#action,#deck,#seal-zone')
    )
      return;
    e.preventDefault();
    advance();
  });
  function syncAdvancedPack() {
    if (!active || !['ready', 'revealed'].includes(phase)) return;
    const latest = records.get(active.id);
    if (!latest) return;
    active = latest;
    if (active.done || active.seen > (phase === 'ready' ? 0 : index + 1)) restorePack();
  }
  window.addEventListener('storage', (e) => {
    if (!e.key?.startsWith(PACK)) return;
    const record = parsePack(e.newValue);
    if (record) {
      records.set(record.id, record);
      syncAdvancedPack();
      if (view === 'archive') paintArchive();
    }
  });
  soundLabel();
  if (active) restorePack();
  else sealed();
})();
