import { animate } from './vendor/player-ui.js';

const model = {
  data: null,
  user: '',
  connected: false,
  socket: null,
  accountOpen: false,
  pendingTable: '',
};

const app = document.querySelector('#app');
const toastEl = document.querySelector('#toast');

function format(value) {
  return new Intl.NumberFormat('zh-CN').format(value || 0);
}

function esc(value) {
  return String(value ?? '').replace(/[&<>'"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;',"'":'&#39;','"':'&quot;'}[c]));
}

function card(card, empty = false) {
  if (!card) {
    return empty
      ? '<span class="card empty" aria-hidden="true"></span>'
      : '<img class="card back card-art" src="/cards/back.svg" alt="" aria-hidden="true" draggable="false">';
  }
  const rankNames = {11:'jack',12:'queen',13:'king',14:'ace'};
  const ranks = {11:'J',12:'Q',13:'K',14:'A'};
  const suits = ['♣','♦','♥','♠'];
  const suitNames = ['clubs','diamonds','hearts','spades'];
  const file = `${suitNames[card.suit]}_${rankNames[card.rank] || card.rank}`;
  return `<img class="card card-art" src="/cards/${file}.svg" alt="${ranks[card.rank] || card.rank}${suits[card.suit]}" draggable="false">`;
}

let lastTableFrame = null;

function animateTable(table) {
  const previous = lastTableFrame;
  lastTableFrame = table ? {
    id: table.id,
    hand: table.hand_id,
    stage: table.stage,
    board: table.board?.length || 0,
    pot: table.pot,
    seats: table.seats,
    turn: table.turn,
  } : null;
  if (!table || window.matchMedia('(prefers-reduced-motion: reduce)').matches) return;

  const sameTable = previous?.id === table.id;
  app.querySelectorAll('[data-player-seat]').forEach(element => {
    const position = Number(element.dataset.playerSeat);
    const player = table.seats[position];
    const before = sameTable ? previous.seats[position] : null;
    if (before?.user_id !== player.user_id) {
      animate(element, {opacity: [0, player.folded ? 0.48 : 1], transform: ['translateY(8px)', 'translateY(0)']},
        {duration: 0.22, ease: 'easeOut'});
    } else if (player.folded && !before.folded) {
      animate(element, {opacity: [1, 0.48]}, {duration: 0.2, ease: 'easeOut'});
    } else if (table.stage !== 'waiting' && table.turn === position &&
        (previous.turn !== position || previous.stage !== table.stage || previous.hand !== table.hand_id)) {
      animate(element, {transform: ['scale(1)', 'scale(1.045)', 'scale(1)']},
        {duration: 0.28, ease: 'easeOut'});
    }
  });

  if (!sameTable || table.stage === 'waiting') return;

  const newHand = previous.stage === 'waiting' || previous.hand !== table.hand_id;
  if (newHand) {
    app.querySelectorAll('.poker-table .hole .card-art').forEach((element, index) => {
      animate(element, {opacity: [0, 1], transform: ['translateY(14px)', 'translateY(0)']},
        {duration: 0.24, delay: index * 0.018, ease: 'easeOut'});
    });
  }
  const firstNewCard = newHand ? 0 : previous.board;
  [...app.querySelectorAll('.board .card-art')].slice(firstNewCard).forEach((element, index) => {
    animate(element, {opacity: [0, 1], transform: ['rotateY(75deg)', 'rotateY(0deg)']},
      {duration: 0.28, delay: index * 0.055, ease: 'easeOut'});
  });
  if (table.pot > (newHand ? 0 : previous.pot)) animateBets(table, previous, newHand);
}

function chipCount(amount, blind) {
  return Math.min(18, Math.ceil(amount / Math.max(1, blind)));
}

function chipPile(count) {
  return `<span class="chip-pile">${'<i></i>'.repeat(count)}</span>`;
}

function animateBets(table, previous, newHand) {
  const stacks = app.querySelector('.pot-stacks');
  if (!stacks) return;
  const target = stacks.getBoundingClientRect();
  const potChips = [...stacks.querySelectorAll('i')];
  const priorCount = newHand ? 0 : chipCount(previous.pot, table.big_blind);
  const incoming = [];
  app.querySelectorAll('[data-player-seat]').forEach(element => {
    const position = Number(element.dataset.playerSeat);
    const player = table.seats[position];
    const before = previous.seats[position];
    const amount = newHand ? player.bet : before?.user_id === player.user_id ? before.stack - player.stack : 0;
    if (amount > 0) incoming.push({element, amount});
  });
  if (!incoming.length) return;

  const duration = 0.38;
  const delayStep = 0.07;
  const added = potChips.slice(priorCount);
  added.forEach((chip, index) => {
    const arrival = Math.min(incoming.length - 1, Math.floor(index * incoming.length / added.length));
    animate(chip, {opacity: [0, 1]}, {delay: duration - 0.06 + arrival * delayStep, duration: 0.1});
  });
  incoming.forEach(({element, amount}, index) => {
    const source = element.getBoundingClientRect();
    const x = source.left + source.width / 2 - (target.left + target.width / 2);
    const y = source.top + source.height / 2 - (target.top + target.height / 2);
    const flight = document.createElement('span');
    flight.className = 'chip-flight';
    flight.setAttribute('aria-hidden', 'true');
    flight.innerHTML = chipPile(Math.max(2, Math.min(6, chipCount(amount, table.big_blind))));
    stacks.append(flight);
    animate(flight, {
      opacity: [0, 1, 1, 0],
      transform: [`translate(${x}px, ${y}px)`, `translate(${x * 0.55}px, ${y * 0.55 - 18}px)`, 'translate(0, 0)', 'translate(0, 0)'],
    }, {duration, delay: index * delayStep, ease: 'easeOut'}).then(() => flight.remove());
  });
}

function seat(table, seat, position, displayPosition) {
  const mine = seat?.user_id === model.user;
  const slot = `seat seat-${displayPosition}${mine ? ' own-seat' : ''}`;
  if (!seat) {
    return `<div class="${slot}"><div class="empty-seat" role="img" aria-label="空座"></div></div>`;
  }
  const hole = seat.hole?.length
    ? seat.hole.map(c => card(c)).join('')
    : Array.from({length: seat.card_backs || 0}, () => card(null)).join('');
  return `<div class="${slot}">
    <div class="hole">${hole}</div>
    <div data-player-seat="${position}" class="player-seat ${table.turn === position ? 'turn' : ''} ${seat.folded ? 'folded' : ''}">
      <span class="seat-avatar" aria-hidden="true">${esc(Array.from(seat.name.trim())[0]?.toUpperCase() || '?')}</span>
      <div class="seat-info"><div class="player-name">${table.dealer === position ? '<span class="dealer">D</span>' : ''}${esc(seat.name)}${mine ? '（你）' : ''}${seat.all_in ? ' · 全下' : ''}</div>
      <span class="stack">${format(seat.stack)}</span>
      ${table.stage === 'waiting'
        ? `<div class="seat-ready${seat.ready ? ' is-ready' : ''}">${seat.ready ? '已准备' : '未准备'}</div>`
        : seat.bet ? `<div class="seat-bet">下注 ${format(seat.bet)}</div>` : ''}</div>
    </div>
  </div>`;
}

function actionDock(table) {
  const count = chipCount(table.pot, table.big_blind);
  const stacks = [0, 6, 12].map(offset => chipPile(Math.min(6, Math.max(0, count - offset)))).join('');
  const pot = `<div class="dock-pot"><span class="pot-stacks" aria-hidden="true">${stacks}</span><span>底池</span><strong>${format(table.pot)}</strong></div>`;
  const meSeat = table.seats.find(s => s?.user_id === model.user);
  const myPosition = table.seats.findIndex(s => s?.user_id === model.user);
  if (table.stage === 'waiting') {
    const players = table.seats.filter(Boolean);
    const ready = players.filter(seat => seat.ready).length;
    return `<div class="action-dock">${pot}
      <span class="turn-status">已准备 ${ready} / ${players.length}<span data-ready-countdown>${countdownLabel(table.ready_deadline)}</span></span>
      ${meSeat ? '<button class="btn subtle" data-action="leave">离桌结算</button>' : ''}
      <button class="btn primary" data-action="prepare" ${!meSeat || meSeat.ready ? 'disabled' : ''}>${meSeat?.ready ? '已准备' : '准备'}</button>
    </div>`;
  }
  if (table.turn !== myPosition || !meSeat) {
    return `<div class="action-dock">${pot}<span class="turn-status">${stageName(table.stage)} · 等待 ${esc(table.seats[table.turn]?.name || '其他玩家')} 行动</span>${turnClock(table.turn_deadline)}</div>`;
  }
  const toCall = Math.max(0, table.current_bet - meSeat.bet);
  const ceiling = betCeiling(table, meSeat);
  const minRaise = Math.max(table.current_bet + table.minimum_raise, table.big_blind);
  // Once the deepest opponent is all-in, no bigger bet can be called, so the
  // raise box disappears rather than offering chips that would come straight back.
  const canRaise = ceiling > table.current_bet && ceiling >= minRaise;
  const shove = Math.min(meSeat.bet + meSeat.stack, ceiling);
  const capped = meSeat.bet + meSeat.stack > ceiling;
  return `<div class="action-dock">${pot}
    <span class="turn-status">轮到你${turnClock(table.turn_deadline)}</span>
    <button class="btn danger" data-action="fold">弃牌</button>
    ${toCall === 0 ? '<button class="btn" data-action="check">过牌</button>' : `<button class="btn" data-action="call">跟注 ${format(Math.min(toCall, meSeat.stack))}</button>`}
    ${canRaise ? `<div class="raise-control"><input id="raiseAmount" type="number" min="${minRaise}" max="${shove}" value="${Math.min(shove, minRaise)}" aria-label="加注到"><button class="btn primary" data-action="raise">加注到</button></div>` : ''}
    ${shove > table.current_bet ? `<button class="btn subtle" data-action="all-in">${capped ? `有效全下 ${format(shove)}` : '全下'}</button>` : ''}
  </div>`;
}

// betCeiling mirrors the server rule: the most this player can put in before
// nobody is left to match it.
function betCeiling(table, meSeat) {
  return table.seats
    .filter(s => s && s.user_id !== meSeat.user_id && !s.folded)
    .reduce((cap, s) => Math.max(cap, s.bet + s.stack), meSeat.bet);
}

function pokerTable(table) {
  const myPosition = table.seats.findIndex(s => s?.user_id === model.user);
  // A room waiting for the next hand holds no cards at all; the last board is
  // only kept inside the settlement overlay.
  const board = table.stage === 'waiting' ? [] : [...(table.board || [])];
  while (board.length < 5) board.push(null);
  const result = table.stage === 'waiting' && table.last_result
    ? `<div class="result-note">${esc(table.last_result.summary)} · ${table.last_result.pots.map(p => `${p.winner_ids.map(id => winnerName(table, id)).join(' / ')} ${p.uncalled ? '退回' : ''}+${format(p.amount)}`).join('，')}${table.last_result.busted_ids?.length ? ` · ${table.last_result.busted_ids.length} 名玩家筹码输光，已离桌` : ''}</div>`
    : '';
  return `<main class="table-stage">
    <div class="poker-table" aria-label="牌桌">
      <div class="table-rim" aria-hidden="true"></div>
      ${board.length ? `<div class="board">${board.map(c => card(c, true)).join('')}</div>` : ''}
      ${table.seats.map((s, i) => seat(table, s, i, (i - myPosition + table.seats.length) % table.seats.length)).join('')}
    </div>
    ${result}
    ${actionDock(table)}
  </main>`;
}

function winnerName(table, id) {
  return table?.winner_names?.[id]
    || table?.seats?.find(s => s && s.user_id === id)?.name
    || '已离桌玩家';
}

function stageName(stage) {
  return ({waiting:'等待开局',preflop:'翻牌前',flop:'翻牌',turn:'转牌',river:'河牌'})[stage] || stage;
}

// The member's seat decides what they see: seated at a room means the table,
// otherwise the lobby is the entry point.
function seatedTable(tables) {
  return tables.find(t => (t.seats || []).some(s => s && s.user_id === model.user)) || null;
}

function roomCard(table, me) {
  const seats = table.seats || [];
  const occupied = seats.filter(Boolean).length;
  const total = seats.length || 6;
  const available = me?.chips || 0;
  let blocked = '';
  if (table.stage !== 'waiting') blocked = '牌局进行中，这一手结束后才能加入';
  else if (occupied >= total) blocked = '牌桌已满';
  else if (available <= 0) blocked = '账户没有可用筹码，请联系管理员分配';
  const busy = model.pendingTable === table.id;
  return `<wa-card class="room-card">
    <header class="room-card-head"><h3>${esc(table.name)}</h3><span class="room-stage ${esc(table.stage)}">${stageName(table.stage)}</span></header>
    <div class="room-metrics">
      <div><span>盲注</span><strong>${format(table.small_blind)} / ${format(table.big_blind)}</strong></div>
      <div><span>座位</span><strong>${occupied}/${total}</strong></div>
    </div>
    <div class="room-players">${seats.filter(Boolean).length
      ? seats.filter(Boolean).map(s => `<span class="room-chip">${esc(s.name)}</span>`).join('')
      : '<span class="room-none">还没有人入座</span>'}</div>
    <wa-button variant="brand" data-action="enter-room" data-table="${esc(table.id)}" ${blocked || busy ? 'disabled' : ''}>${busy ? '正在入座…' : '加入牌桌'}</wa-button>
  </wa-card>`;
}

function lobby(tables, me) {
  return `<main class="lobby">
    <div class="lobby-head">
      <div><h2>可加入的牌桌</h2></div>
      <div class="lobby-wallet"><span>可用筹码</span><strong>${format(me?.chips)}</strong></div>
    </div>
    ${tables.length
      ? `<div class="room-grid">${tables.map(t => roomCard(t, me)).join('')}</div>`
      : '<div class="empty-screen"><h2>还没有可用牌桌</h2><p>请让管理员创建牌桌。</p></div>'}
  </main>`;
}

function accountModal(me) {
  return `<div class="modal-overlay" data-overlay="account"><section class="modal-panel" role="dialog" aria-modal="true" aria-label="我的账户">
    <header class="modal-head"><h2>我的账户</h2><div><button class="btn subtle" data-action="logout">退出登录</button> <button class="btn subtle" data-action="close-account">关闭</button></div></header>
    <section class="balance-block"><h2 class="section-title">我的筹码</h2>
      <div class="account-metrics"><div><span>可用筹码</span><strong>${format(me?.chips)}</strong></div><div><span>在桌筹码</span><strong>${format(me?.in_play)}</strong></div></div>
    </section>
  </section></div>`;
}

function countdownLabel(autoStartAt) {
  if (!autoStartAt) return '';
  const left = Math.ceil((new Date(autoStartAt).getTime() - Date.now()) / 1000);
  return left > 0 ? ` · ${left} 秒后自动开局` : ' · 正在开局…';
}

function turnSecondsLeft(deadline) {
  if (!deadline) return null;
  return Math.ceil((new Date(deadline).getTime() - Date.now()) / 1000);
}

// The turn clock is redrawn every second from the deadline the server sent, so
// the seat never looks stuck and the room never boots a player by surprise.
function turnClock(deadline) {
  if (!deadline) return '';
  const left = turnSecondsLeft(deadline);
  const urgent = left !== null && left <= 10 ? ' urgent' : '';
  return `<span class="turn-clock${urgent}" data-turn-deadline="${esc(deadline)}">${turnClockLabel(left)}</span>`;
}

function turnClockLabel(left) {
  if (left === null) return '';
  return left > 0 ? `剩余 ${left}s` : '超时';
}

// The settlement overlay: the winner decides whether the winning hand is
// published. Closing the overlay returns to the ready controls.
// A hand won by a fold has no evaluated name, so label it by what happened to
// the cards instead of leaving "未摊牌" next to a revealed hand.
function settleHandLabel(reveal) {
  const name = reveal.hand_name || '';
  if (name && name !== '未摊牌') return name;
  return reveal.decision === 'show' ? '已亮牌' : '未摊牌';
}

function settleOverlay(table) {
  if (table.stage !== 'waiting' || !table.last_result || table.dismissed) return '';
  const result = table.last_result;
  const reveals = result.reveals || [];
  const mine = reveals.find(r => r.user_id === model.user) || null;
  const deciding = mine && mine.decision === 'pending' && (mine.hole || []).length > 0;
  const shown = reveals.filter(r => r.decision === 'show' && (r.hole || []).length > 0);
  const pending = reveals.some(r => r.decision === 'pending');
  const pots = (result.pots || []).map(p => `<div class="settle-pot${p.uncalled ? ' settle-uncalled' : ''}"><span>${p.uncalled ? '退回未跟注 · ' : ''}${p.winner_ids.map(id => winnerName(table, id)).join(' / ')}</span><em>${esc(p.uncalled ? '未进入底池' : (p.hand_name || ''))}</em><strong>+${format(p.amount)}</strong></div>`).join('');
  const outcome = (result.busted_ids || []).length
    ? `<p class="hint">${result.busted_ids.length} 名玩家筹码输光，已离桌</p>` : '';
  const decidePanel = deciding ? `<section class="settle-block">
      <h3>你的${esc(settleHandLabel(mine))}</h3>
      <div class="settle-cards">${mine.hole.map(c => card(c)).join('')}</div>
      <div class="settle-actions">
        <button class="btn primary" data-action="reveal-show">亮牌</button>
        <button class="btn subtle" data-action="reveal-muck">不亮牌</button>
      </div>
      <p class="hint">亮牌会把这一手展示给同桌所有人；不亮牌则只留在你这里。</p>
    </section>` : '';
  const shownPanel = shown.map(r => `<section class="settle-block">
      <h3>${esc(r.name || winnerName(table, r.user_id))} · ${esc(settleHandLabel(r))}</h3>
      <div class="settle-cards">${r.hole.map(c => card(c)).join('')}</div>
    </section>`).join('');
  const waiting = pending && !deciding ? '<p class="hint">等待赢家决定是否亮牌…</p>' : '';
  return `<div class="modal-overlay" data-overlay="settle"><section class="modal-panel settle-panel" role="dialog" aria-modal="true" aria-label="本手结算">
    <header class="modal-head"><h2>本手结算</h2><button class="table-link" data-hand-guide aria-haspopup="dialog">牌型大小</button><button class="btn subtle" data-action="dismiss-settle">关闭</button></header>
    <p class="settle-summary">${esc(result.summary)}</p>
    <div class="settle-pots">${pots}</div>
    ${outcome}${decidePanel}${shownPanel}${waiting}
    <footer class="settle-foot"><span data-ready-countdown>${countdownLabel(table.ready_deadline)}</span><button class="btn" data-action="dismiss-settle">知道了</button></footer>
  </section></div>`;
}

function render() {
  if (!model.data) {
    app.innerHTML = '<div class="empty-screen"><h2>正在打开牌桌</h2><p>读取座位状态…</p></div>';
    return;
  }
  const tables = model.data.tables || [];
  const seated = seatedTable(tables);
  const me = model.data.me;
  const displayName = me?.name || model.user;
  const initials = displayName.slice(0, 2).toUpperCase();
  const identityControl = `<div class="identity">
    <button class="table-link" data-hand-guide aria-haspopup="dialog">牌型大小</button>
    <button class="identity-btn" data-action="open-account" aria-haspopup="dialog" aria-label="查看我的账户">
      <span class="identity-avatar">${esc(initials)}</span><span class="identity-name">${esc(displayName)}</span>
    </button>
    <button class="btn subtle" data-action="logout">退出</button>
  </div>`;
  const body = seated
    ? `<div class="workspace">${pokerTable(seated)}</div>`
    : lobby(tables, me);
  const tableNav = seated ? `<div class="room-banner">
    <strong>${esc(seated.name)}</strong><span>${seated.seats.filter(Boolean).length} / ${seated.seats.length} 人在桌</span>
  </div><nav class="table-nav" aria-label="牌桌导航">
    <span aria-current="page">● 牌桌</span>
    <button class="table-link" data-hand-guide aria-haspopup="dialog">牌型大小</button>
    <button class="table-link" data-action="open-account" aria-haspopup="dialog">我的筹码</button>
    <button class="table-link" data-action="leave" ${seated.stage !== 'waiting' ? 'disabled' : ''}>离桌 ↗</button>
  </nav>` : identityControl;
  app.innerHTML = `<div class="shell${seated ? ' play-shell' : ''}"><header class="topbar">
    <div class="brand"><span class="brand-mark">A♠</span><div><h1>AI Poker</h1><p>无限注德州扑克</p></div></div>
    ${tableNav}
  </header>${body}</div>${seated ? settleOverlay(seated) : ''}${model.accountOpen ? accountModal(me) : ''}`;
  animateTable(seated);
}

// The front end can be hosted apart from the API: set window.POKER_API_BASE
// to the service origin. Empty means same-origin, which is the default and the
// only mode where the cookie session is sent without extra CORS work.
const apiBase = (window.POKER_API_BASE || '').replace(/\/$/, '');

async function api(path, options = {}) {
  const headers = {'Content-Type':'application/json', ...(options.headers || {})};
  const response = await fetch(apiBase + path, {credentials: apiBase ? 'include' : 'same-origin', ...options, headers});
  const body = await response.json().catch(() => ({}));
  if (!response.ok || body.ok === false) {
    const error = new Error(body.error || `请求失败 (${response.status})`);
    error.status = response.status;
    throw error;
  }
  return body;
}

async function load() {
  try {
    const wasSeated = model.data ? seatedTable(model.data.tables || []) : null;
    model.data = await api('/api/bootstrap');
    if (model.data.me?.id) {
      model.user = model.data.me.id;
    }
    render();
    // A member whose stack reached zero loses the seat at settlement, so tell
    // them why they dropped back to the lobby instead of leaving it unexplained.
    if (wasSeated && !seatedTable(model.data.tables || [])) {
      const table = (model.data.tables || []).find(t => t.id === wasSeated.id);
      if ((table?.last_result?.busted_ids || []).includes(model.user)) {
        toast('筹码输光，你已被移出牌桌');
      }
    }
    connect();
  } catch (error) {
    if (error.status === 401) {
      renderLogin();
      return;
    }
    toast(error.message, true);
  }
}

function renderLogin(register = false) {
  lastTableFrame = null;
  model.accountOpen = false;
  app.innerHTML = `<main class="login-screen"><section class="login-panel">
    <div class="brand login-brand"><span class="brand-mark">A♠</span><div><h1>AI Poker</h1><p>团队无限注德州扑克</p></div></div>
    <h2>${register ? '注册玩家账号' : '进入牌桌'}</h2>
    <p>${register ? '账号使用 2–32 位字母、数字、连字符或下划线。密码至少 8 位。' : '使用你的账号和密码登录。'}</p>
    <form class="form-stack" data-form="${register ? 'register' : 'login'}">
      <wa-input label="账号" name="user_id" autocomplete="username" maxlength="32" spellcheck="false" required></wa-input>
      <wa-input label="密码" name="passcode" type="password" autocomplete="${register ? 'new-password' : 'current-password'}" ${register ? 'minlength="8" maxlength="128"' : ''} required></wa-input>
      <wa-button variant="brand" type="submit">${register ? '注册并登录' : '登录'}</wa-button>
      <wa-button type="button" appearance="plain" data-auth-mode="${register ? 'login' : 'register'}">${register ? '返回登录' : '没有账号？注册'}</wa-button>
    </form>
  </section></main>`;
}

function connect() {
  if (model.socket && model.socket.readyState !== EventSource.CLOSED) return;
  const socket = new EventSource(apiBase + '/events', apiBase ? {withCredentials: true} : undefined);
  model.socket = socket;
  socket.addEventListener('open', () => { model.connected = true; render(); });
  socket.addEventListener('tables', () => load());
  socket.addEventListener('error', () => { model.connected = false; render(); });
}

function toast(message, error = false) {
  toastEl.textContent = message;
  toastEl.className = `show ${error ? 'error' : ''}`;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => toastEl.className = '', 2800);
}

// Closing the settlement overlay returns the member to the ready controls.
async function dismissSettle(table) {
  try {
    await api(`/api/tables/${table.id}/dismiss`, {method:'POST', body:'{}'});
  } catch (error) {
    toast(error.message, true);
  }
  await load();
}

setInterval(() => {
  const nodes = document.querySelectorAll('[data-turn-deadline]');
  nodes.forEach(node => {
    const left = turnSecondsLeft(node.dataset.turnDeadline);
    node.textContent = turnClockLabel(left);
    node.classList.toggle('urgent', left !== null && left <= 10);
  });
  if (!nodes.length) return;
  // Warn the player once when their own clock ran out and the room folded for
  // them, instead of letting the hand vanish without explanation.
  const table = seatedTable(model.data?.tables || []);
  if (!table || table.stage === 'waiting' || table.turn < 0) return;
  if (table.seats[table.turn]?.user_id !== model.user) return;
  const left = turnSecondsLeft(table.turn_deadline);
  const key = `${table.hand_id}:${table.turn}`;
  if (left !== null && left <= 0 && model.timeoutNotice !== key) {
    model.timeoutNotice = key;
    toast('行动超时，已自动弃牌', true);
  }
}, 1000);

setInterval(() => {
  const table = seatedTable(model.data?.tables || []);
  for (const node of document.querySelectorAll('[data-ready-countdown]')) {
    node.textContent = countdownLabel(table?.ready_deadline);
  }
}, 1000);

document.addEventListener('keydown', event => {
  if (event.key === 'Escape' && model.accountOpen) {
    model.accountOpen = false;
    render();
  }
});

app.addEventListener('click', async event => {
  if (event.target.closest('[data-hand-guide]')) {
    document.querySelector('#hand-guide').showModal();
    return;
  }
  const authMode = event.target.closest('[data-auth-mode]');
  if (authMode) {
    renderLogin(authMode.dataset.authMode === 'register');
    return;
  }
  if (event.target.dataset?.overlay === 'account') {
    model.accountOpen = false;
    render();
    return;
  }
  if (event.target.dataset?.overlay === 'settle') {
    const seated = seatedTable(model.data?.tables || []);
    if (seated) await dismissSettle(seated);
    return;
  }
  const button = event.target.closest('[data-action]');
  if (!button || button.disabled) return;
  const tables = model.data.tables || [];
  const action = button.dataset.action;
  const target = button.dataset.table;
  const table = tables.find(t => t.id === target) || seatedTable(tables) || tables[0];
  try {
    if (action === 'open-account') {
      model.accountOpen = true;
      render();
      return;
    } else if (action === 'close-account') {
      model.accountOpen = false;
      render();
      return;
    } else if (action === 'logout') {
      await api('/api/auth/logout', {method:'POST', body:'{}'});
      model.socket?.close();
      model.socket = null;
      model.data = null;
      model.accountOpen = false;
      renderLogin();
      return;
    } else if (action === 'enter-room') {
      model.pendingTable = table.id;
      render();
      try {
        await api(`/api/tables/${table.id}/join`, {method:'POST', body:'{}'});
        toast(`已加入「${table.name}」，系统已分配座位`);
      } finally {
        model.pendingTable = '';
      }
    } else if (action === 'leave') {
      await api(`/api/tables/${table.id}/leave`, {method:'POST', body:'{}'});
      toast('已离桌，筹码已结算回账户');
    } else if (action === 'prepare') {
      await api(`/api/tables/${table.id}/ready`, {method:'POST', body:'{}'});
    } else if (action === 'reveal-show' || action === 'reveal-muck') {
      const show = action === 'reveal-show';
      await api(`/api/tables/${table.id}/reveal`, {method:'POST', body:JSON.stringify({show})});
      toast(show ? '已亮牌' : '已保留手牌');
    } else if (action === 'dismiss-settle') {
      await dismissSettle(table);
      return;
    } else {
      const amount = action === 'raise' ? Number(document.querySelector('#raiseAmount')?.value || 0) : 0;
      await api(`/api/tables/${table.id}/actions`, {method:'POST', body:JSON.stringify({action: action === 'raise' ? 'raise' : action, amount})});
    }
    await load();
  } catch (error) {
    toast(error.message, true);
    // Re-render so optimistic states such as "正在入座…" never stick after a
    // rejected action.
    if (model.data) render();
  }
});

app.addEventListener('submit', async event => {
  event.preventDefault();
  const form = event.target;
  const mode = form.dataset.form;
  if ((mode !== 'login' && mode !== 'register') || form.dataset.submitting) return;
  const values = Object.fromEntries(new FormData(form));
  form.dataset.submitting = 'true';
  const submit = form.querySelector('[type="submit"]');
  submit.disabled = true;
  try {
    await api(`/api/auth/${mode}`, {method:'POST', body:JSON.stringify({
      user_id: values.user_id?.trim().toLowerCase(), passcode: values.passcode,
    })});
    toast(mode === 'register' ? '注册成功，已登录' : '已进入牌桌');
    await load();
  } catch (error) {
    toast(error.message, true);
  } finally {
    delete form.dataset.submitting;
    submit.disabled = false;
  }
});

async function init() {
  try {
    await load();
  } catch (error) {
    toast('无法连接牌桌服务', true);
  }
}

render();
init();

