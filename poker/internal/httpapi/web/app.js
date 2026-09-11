const model = {
  data: null,
  user: localStorage.getItem('ai-poker-user') || 'alice',
  connected: false,
  socket: null,
  joinSeat: null,
  authMode: 'demo',
  authMembers: [],
  tableId: localStorage.getItem('ai-poker-table') || '',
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
  if (!card) return `<span class="card ${empty ? 'empty' : 'back'}" aria-hidden="true"></span>`;
  const ranks = {11:'J',12:'Q',13:'K',14:'A'};
  const suits = ['♣','♦','♥','♠'];
  const red = card.suit === 1 || card.suit === 2;
  return `<span class="card ${red ? 'red' : ''}" aria-label="${ranks[card.rank] || card.rank}${suits[card.suit]}">${ranks[card.rank] || card.rank}${suits[card.suit]}</span>`;
}

function seat(table, seat, position) {
  if (!seat) {
    return `<div class="seat seat-${position}"><div class="empty-seat"><button data-action="join" data-seat="${position}">坐这里</button></div></div>`;
  }
  const hole = seat.hole?.length
    ? seat.hole.map(c => card(c)).join('')
    : Array.from({length: seat.card_backs || 0}, () => card(null)).join('');
  return `<div class="seat seat-${position}">
    <div class="hole">${hole}</div>
    <div class="player-seat ${table.turn === position ? 'turn' : ''} ${seat.folded ? 'folded' : ''}">
      <div class="player-name">${table.dealer === position ? '<span class="dealer">D</span>' : ''}${esc(seat.name)}${seat.all_in ? ' · 全下' : ''}</div>
      <span class="stack">${format(seat.stack)}</span>
      ${seat.bet ? `<div class="seat-bet">下注 ${format(seat.bet)}</div>` : ''}
    </div>
  </div>`;
}

function poolHeader(pool) {
  const live = pool.total - pool.reserve - pool.issued;
  const pct = n => pool.total ? Math.max(0, n / pool.total * 100) : 0;
  return `<div class="pool-meter">
    <div class="pool-line"><span>团队 Token 池</span><strong>${format(pool.total)}</strong></div>
    <div class="meter" aria-label="团队额度构成">
      <i class="reserve" style="width:${pct(pool.reserve)}%"></i>
      <i class="live" style="width:${pct(live)}%"></i>
      <i class="issued" style="width:${pct(pool.issued)}%"></i>
    </div>
    <div class="meter-key"><span class="key-reserve">储备 ${format(pool.reserve)}</span><span class="key-live">牌局权益 ${format(live)}</span><span class="key-issued">已发放 ${format(pool.issued)}</span></div>
  </div>`;
}

function actionDock(table) {
  const meSeat = table.seats.find(s => s?.user_id === model.user);
  const myPosition = table.seats.findIndex(s => s?.user_id === model.user);
  if (table.stage === 'waiting') {
    const occupied = table.seats.filter(Boolean).length;
    const joinForm = model.joinSeat !== null && !meSeat
      ? `<div class="raise-control"><input id="buyInAmount" type="number" min="${table.big_blind * 20}" max="${model.data.me?.available || 0}" value="${Math.min(model.data.me?.available || 0, table.big_blind * 20)}" aria-label="买入额度"><button class="btn primary" data-action="confirm-join">确认入座</button><button class="btn subtle" data-action="cancel-join">取消</button></div>`
      : '';
    return `<div class="action-dock">
      ${joinForm}
      ${meSeat ? '<button class="btn subtle" data-action="leave">离桌</button>' : ''}
      <button class="btn primary" data-action="start" ${occupied < 2 ? 'disabled' : ''}>开始下一手</button>
    </div>`;
  }
  if (table.turn !== myPosition || !meSeat) return '';
  const toCall = Math.max(0, table.current_bet - meSeat.bet);
  const minRaise = Math.max(table.current_bet + table.minimum_raise, table.big_blind);
  return `<div class="action-dock">
    <button class="btn danger" data-action="fold">弃牌</button>
    ${toCall === 0 ? '<button class="btn" data-action="check">过牌</button>' : `<button class="btn" data-action="call">跟注 ${format(Math.min(toCall, meSeat.stack))}</button>`}
    <div class="raise-control"><input id="raiseAmount" type="number" min="${minRaise}" max="${meSeat.bet + meSeat.stack}" value="${Math.min(meSeat.bet + meSeat.stack, minRaise)}" aria-label="加注到"><button class="btn primary" data-action="raise">加注到</button></div>
    <button class="btn subtle" data-action="all-in">全下</button>
  </div>`;
}

function pokerTable(table) {
  const board = [...(table.board || [])];
  while (board.length < 5) board.push(null);
  const result = table.stage === 'waiting' && table.last_result
    ? `<div class="result-note">${esc(table.last_result.summary)} · ${table.last_result.pots.map(p => `${p.winner_ids.map(winnerName).join(' / ')} +${format(p.amount)}`).join('，')}</div>`
    : '';
  return `<main class="table-stage">
    <div class="table-header"><div><h2>${esc(table.name)}</h2><p>${format(table.small_blind)} / ${format(table.big_blind)} · ${stageName(table.stage)}</p>${result}</div><span class="connection ${model.connected ? 'online' : ''}">${model.connected ? '实时连接' : '正在连接'}</span></div>
    <div class="poker-table">
      <div class="board">${board.map(c => card(c, true)).join('')}</div>
      <div class="pot">底池<strong>${format(table.pot)}</strong></div>
      ${table.seats.map((s, i) => seat(table, s, i)).join('')}
    </div>
    ${actionDock(table)}
  </main>`;
}

function winnerName(id) {
  return model.data.members.find(m => m.id === id)?.name || id;
}

function stageName(stage) {
  return ({waiting:'等待开局',preflop:'翻牌前',flop:'翻牌',turn:'转牌',river:'河牌'})[stage] || stage;
}

function statusName(status) {
  return ({
    pending: '发放中',
    issued: '已发放',
    simulated: '本地模拟',
    needs_review: '待人工核对',
    rejected: '已退回',
  })[status] || status;
}

function leftRail(members) {
  return `<aside class="rail left"><h2 class="section-title">团队席位</h2><div class="member-list">${members.map(m => `<div class="member ${m.id === model.user ? 'is-me' : ''}"><span class="avatar">${esc(m.name.slice(0, 2).toUpperCase())}</span><div><strong>${esc(m.name)}</strong><small>${m.id === model.user ? `${format(model.data.me?.available)} 我的待发额度` : '团队成员'}</small></div></div>`).join('')}</div></aside>`;
}

function rightRail(me, orders) {
  const mine = orders.filter(o => o.user_id === model.user).slice(-5).reverse();
  return `<aside class="rail right">
    <section class="balance-block"><h2 class="section-title">我的待发额度</h2><strong>${format(me?.available)}</strong><span>${me?.one_api_user_id ? `已绑定 One API 用户 #${me.one_api_user_id}` : '尚未绑定 One API 账户'}</span>
      <form class="form-stack" data-form="redeem"><label for="redeemAmount">发放到真实 API 额度</label><input id="redeemAmount" name="amount" type="number" min="1" max="${me?.available || 0}" placeholder="输入额度"><button class="btn primary" ${!me?.one_api_user_id || !me?.available ? 'disabled' : ''}>兑换真实 Token</button><p class="hint">发放成功后不可返回牌桌。</p></form>
    </section>
    <section class="orders"><h2 class="section-title">最近兑换</h2>${mine.length ? mine.map(o => `<div class="order"><strong><span>${format(o.amount)}</span><span class="status ${esc(o.status)}">${statusName(o.status)}</span></strong><div class="hint">${new Date(o.created_at).toLocaleString('zh-CN')}</div></div>`).join('') : '<p class="hint">还没有兑换记录。</p>'}</section>
  </aside>`;
}

function render() {
  if (!model.data) {
    app.innerHTML = '<div class="empty-screen"><h2>正在打开团队牌桌</h2><p>读取额度账本与座位状态…</p></div>';
    return;
  }
  let table = model.data.tables.find(t => t.id === model.tableId) || model.data.tables[0];
  if (table && table.id !== model.tableId) {
    model.tableId = table.id;
    localStorage.setItem('ai-poker-table', table.id);
  }
  const members = model.data.members;
  const tablePicker = model.data.tables.length > 1
    ? `<select id="tablePicker" aria-label="当前牌桌">${model.data.tables.map(t => `<option value="${esc(t.id)}" ${t.id === model.tableId ? 'selected' : ''}>${esc(t.name)}</option>`).join('')}</select>`
    : '';
  const identityControl = model.authMode === 'passcode'
    ? `<div class="identity"><span>${esc(model.data.me?.name || model.user)}</span><button class="btn subtle" data-action="logout">退出</button></div>`
    : `<div class="identity"><label for="identity">当前成员</label><select id="identity">${members.map(m => `<option value="${esc(m.id)}" ${m.id === model.user ? 'selected' : ''}>${esc(m.name)}</option>`).join('')}</select></div>`;
  app.innerHTML = `<div class="shell"><header class="topbar">
    <div class="brand"><span class="brand-mark">A♠</span><div><h1>AI Poker</h1><p>把胜负结算成真实模型额度</p></div></div>
    ${poolHeader(model.data.pool)}
    ${identityControl}
  </header>${tablePicker}<div class="workspace">${leftRail(members)}${table ? pokerTable(table) : '<main class="table-stage"><div class="empty-screen"><h2>还没有牌桌</h2><p>请让管理员创建团队牌桌。</p></div></main>'}${rightRail(model.data.me, model.data.redemptions)}</div></div>`;
}

async function api(path, options = {}) {
  const headers = {'Content-Type':'application/json', 'X-User-ID': model.user, ...(options.headers || {})};
  const response = await fetch(path, {...options, headers});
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
    model.data = await api(`/api/bootstrap?user=${encodeURIComponent(model.user)}`);
    // In passcode mode the signed server session is authoritative. A stale
    // localStorage value (or a spoofed X-User-ID header) must never drive the
    // UI's balance, seat actions, or redemption filtering.
    if (model.authMode === 'passcode' && model.data.me?.id) {
      model.user = model.data.me.id;
      localStorage.setItem('ai-poker-user', model.user);
    }
    if (!model.data.me && model.data.members.length) {
      model.user = model.data.members[0].id;
      localStorage.setItem('ai-poker-user', model.user);
      model.data = await api(`/api/bootstrap?user=${encodeURIComponent(model.user)}`);
    }
    render();
    connect();
  } catch (error) {
    if (error.status === 401 && model.authMode === 'passcode') {
      renderLogin();
      return;
    }
    toast(error.message, true);
  }
}

function renderLogin() {
  app.innerHTML = `<main class="login-screen"><section class="login-panel">
    <div class="brand login-brand"><span class="brand-mark">A♠</span><div><h1>AI Poker</h1><p>团队真实模型额度牌桌</p></div></div>
    <h2>进入团队牌桌</h2><p>使用管理员为你设置的团队口令。</p>
    <form class="form-stack" data-form="login"><label for="loginMember">成员</label><select id="loginMember" name="user_id">${model.authMembers.map(m => `<option value="${esc(m.id)}">${esc(m.name)}</option>`).join('')}</select><label for="loginPasscode">团队口令</label><input id="loginPasscode" name="passcode" type="password" autocomplete="current-password" required><button class="btn primary">登录</button></form>
  </section></main>`;
}

function connect() {
  if (model.socket && model.socket.readyState !== EventSource.CLOSED) return;
  const socket = new EventSource(`/events?user=${encodeURIComponent(model.user)}`);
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

app.addEventListener('change', event => {
  if (event.target.id === 'identity') {
    model.user = event.target.value;
    localStorage.setItem('ai-poker-user', model.user);
    model.socket?.close();
    model.socket = null;
    load();
  }
  if (event.target.id === 'tablePicker') {
    model.tableId = event.target.value;
    localStorage.setItem('ai-poker-table', model.tableId);
    render();
  }
});

app.addEventListener('click', async event => {
  const button = event.target.closest('[data-action]');
  if (!button) return;
  const table = model.data.tables.find(t => t.id === model.tableId) || model.data.tables[0];
  const action = button.dataset.action;
  try {
    if (action === 'logout') {
      await api('/api/auth/logout', {method:'POST', body:'{}'});
      model.socket?.close();
      model.socket = null;
      model.data = null;
      renderLogin();
      return;
    } else if (action === 'join') {
      model.joinSeat = Number(button.dataset.seat);
      render();
      return;
    } else if (action === 'cancel-join') {
      model.joinSeat = null;
      render();
      return;
    } else if (action === 'confirm-join') {
      const buyIn = Number(document.querySelector('#buyInAmount')?.value || 0);
      await api(`/api/tables/${table.id}/join`, {method:'POST', body:JSON.stringify({position:model.joinSeat, buy_in:buyIn})});
      model.joinSeat = null;
    } else if (action === 'leave') {
      await api(`/api/tables/${table.id}/leave`, {method:'POST', body:'{}'});
    } else if (action === 'start') {
      await api(`/api/tables/${table.id}/start`, {method:'POST', body:'{}'});
    } else {
      const amount = action === 'raise' ? Number(document.querySelector('#raiseAmount')?.value || 0) : 0;
      await api(`/api/tables/${table.id}/actions`, {method:'POST', body:JSON.stringify({action: action === 'raise' ? 'raise' : action, amount})});
    }
    await load();
  } catch (error) { toast(error.message, true); }
});

app.addEventListener('submit', async event => {
  event.preventDefault();
  const form = event.target;
  const values = Object.fromEntries(new FormData(form));
  try {
    if (form.dataset.form === 'redeem') {
      await api('/api/redemptions', {method:'POST', body:JSON.stringify({amount:Number(values.amount)})});
      toast('兑换订单已处理');
    } else if (form.dataset.form === 'login') {
      model.user = values.user_id;
      localStorage.setItem('ai-poker-user', model.user);
      await api('/api/auth/login', {method:'POST', body:JSON.stringify({user_id:values.user_id, passcode:values.passcode})});
      toast('已进入团队牌桌');
    }
    await load();
  } catch (error) { toast(error.message, true); }
});

async function init() {
  try {
    const response = await fetch('/api/auth/config');
    const config = await response.json();
    model.authMode = config.mode || 'demo';
    model.authMembers = config.members || [];
    if (!model.authMembers.some(m => m.id === model.user) && model.authMembers.length) {
      model.user = model.authMembers[0].id;
    }
    await load();
  } catch (error) {
    toast('无法连接 AI Poker 服务', true);
  }
}

render();
init();
