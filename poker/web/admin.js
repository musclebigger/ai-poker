const root = document.querySelector('#adminApp');
const toastEl = document.querySelector('#toast');
let state = null;

const fmt = value => new Intl.NumberFormat('zh-CN').format(value || 0);
const esc = value => String(value ?? '').replace(/[&<>'"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;',"'":'&#39;','"':'&quot;'}[c]));
const memberOptions = () => state.members.map(m => `<option value="${esc(m.id)}">${esc(m.name)}</option>`).join('');
const stageLabel = stage => ({
  waiting: '等待开局', preflop: '翻牌前', flop: '翻牌圈', turn: '转牌圈', river: '河牌圈',
}[stage] || stage);

function seatedChips(tables, userID) {
  return tables.reduce((total, table) => total + (table.seats || []).reduce((sum, seat) => (
    seat && seat.user_id === userID ? sum + (seat.stack || 0) + (seat.bet || 0) : sum
  ), 0), 0);
}

function toast(message, error = false) {
  toastEl.textContent = message;
  toastEl.className = `show ${error ? 'error' : ''}`;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => toastEl.className = '', 2600);
}

// Same knob as the player app: point the console at another origin when the
// front end is deployed separately, leave it empty for same-origin hosting.
const apiBase = (window.POKER_API_BASE || '').replace(/\/$/, '');

async function request(path, options = {}) {
  const response = await fetch(apiBase + path, {credentials: apiBase ? 'include' : 'same-origin', ...options, headers:{'Content-Type':'application/json', ...(options.headers || {})}});
  const body = await response.json().catch(() => ({}));
  if (!response.ok || body.ok === false) {
    const error = new Error(body.error || `请求失败 (${response.status})`);
    error.status = response.status;
    throw error;
  }
  return body;
}

function loginView() {
  state = null;
  root.innerHTML = `<main class="login-screen"><section class="login-panel admin-login">
    <div class="brand login-brand"><span class="brand-mark">A♠</span><div><h1>牌桌控制台</h1><p>与普通成员牌桌完全分离</p></div></div>
    <h2>管理员登录</h2><p>管理牌桌与筹码前需要重新验证。</p>
    <form class="form-stack" data-form="admin-login"><label for="adminSecret">管理员口令</label><input id="adminSecret" name="secret" type="password" autocomplete="current-password" required><button class="btn primary">进入控制台</button></form>
    <a class="back-link" href="/">返回普通成员牌桌</a>
  </section></main>`;
}

function render() {
  const pool = state.pool;
  const tables = Object.values(state.tables || {});
  const ledger = (state.ledger || []).slice(-30).reverse();
  root.innerHTML = `<div class="admin-shell">
    <header class="admin-topbar"><div class="brand"><span class="brand-mark">A♠</span><div><h1>牌桌控制台</h1><p>团队筹码池与牌桌管理</p></div></div><div class="admin-actions"><a href="/">普通成员牌桌</a><button class="btn subtle" data-action="admin-logout">退出管理</button></div></header>
    <section class="admin-metrics" aria-label="筹码池状态"><div><span>团队筹码池</span><strong>${fmt(pool.total)}</strong></div><div><span>尚未分配</span><strong>${fmt(pool.reserve)}</strong></div><div><span>已分配给成员</span><strong>${fmt(pool.total - pool.reserve)}</strong></div><div><span>牌桌数量</span><strong>${fmt(tables.length)}</strong></div></section>
    <main class="admin-workspace">
      <section class="admin-panel members-panel"><div class="panel-heading"><div><h2>团队成员</h2><p>SQLite 账号、筹码与登录口令</p></div><form class="inline-form" data-form="member"><input name="id" minlength="2" maxlength="32" pattern="[A-Za-z0-9_-]+" placeholder="登录账号" autocomplete="off" required><input name="name" maxlength="30" placeholder="显示名称" required><button class="btn">添加成员</button></form></div>
        <div class="admin-table"><div class="admin-row table-head"><span>成员 / 账号</span><span>可用筹码</span><span>在桌筹码</span><span>操作</span></div>${state.members.map(m => `<div class="admin-row"><strong>${esc(m.name)} <small>@${esc(m.id)}</small></strong><span>${fmt(m.available)}</span><span>${fmt(seatedChips(tables, m.id))}</span><span><button class="btn subtle danger" data-action="remove-member" data-id="${esc(m.id)}" data-name="${esc(m.name)}" data-amount="${esc(m.available)}">移除</button></span></div>`).join('')}</div>
        <div class="operation-grid">
          <form class="form-stack" data-form="allocate"><h3>从筹码池分配</h3><select name="user_id">${memberOptions()}</select><input name="amount" type="number" min="1" max="${pool.reserve}" placeholder="筹码数量" required><button class="btn primary">确认分配</button></form>
          <form class="form-stack" data-form="passcode"><h3>成员登录口令</h3><select name="user_id">${memberOptions()}</select><input name="passcode" type="password" minlength="8" placeholder="至少 8 个字符" required><button class="btn">更新口令</button></form>
        </div>
      </section>
      <section class="admin-panel"><div class="panel-heading"><div><h2>牌桌</h2><p>所有牌桌共享同一个守恒筹码池</p></div></div><div class="compact-list">${tables.length ? tables.map(t => {
        const seated = (t.seats || []).filter(Boolean).length;
        const busy = t.stage !== 'waiting';
        return `<div class="table-line"><div><strong>${esc(t.name)}</strong><span>${fmt(t.small_blind)} / ${fmt(t.big_blind)} · ${stageLabel(t.stage)} · ${seated} 人在桌</span></div><button class="btn subtle danger" data-action="remove-table" data-id="${esc(t.id)}" data-name="${esc(t.name)}" data-seated="${seated}"${busy ? ' disabled title="牌局进行中，结束后才能删除"' : ''}>删除</button></div>`;
      }).join('') : '<p class="hint">还没有牌桌。</p>'}</div>
        <form class="inline-form table-form" data-form="table"><input name="name" maxlength="30" placeholder="牌桌名称" required><input name="small_blind" type="number" min="1" placeholder="小盲" required><input name="big_blind" type="number" min="2" placeholder="大盲" required><button class="btn">创建牌桌</button></form>
      </section>
      <section class="admin-panel ledger-panel"><div class="panel-heading"><div><h2>审计流水</h2><p>最近 30 条筹码变更</p></div></div><div class="ledger-list">${ledger.map(e => `<div><time>${new Date(e.at).toLocaleString('zh-CN')}</time><span>${esc(e.kind)}</span><strong>${e.amount ? fmt(e.amount) : '—'}</strong><small>${esc(e.from)} → ${esc(e.to)}</small></div>`).join('')}</div></section>
    </main>
  </div>`;
}

async function load() {
  try {
    state = await request('/api/admin/state');
    render();
  } catch (error) {
    if (error.status === 401) loginView();
    else toast(error.message, true);
  }
}

root.addEventListener('submit', async event => {
  event.preventDefault();
  const form = event.target;
  const values = Object.fromEntries(new FormData(form));
  try {
    switch (form.dataset.form) {
      case 'admin-login':
        await request('/api/admin/login', {method:'POST', body:JSON.stringify({secret:values.secret})});
        toast('已进入管理控制台');
        break;
      case 'member':
        await request('/api/admin/members', {method:'POST', body:JSON.stringify({id:values.id, name:values.name})});
        toast('成员已添加');
        break;
      case 'allocate':
        await request('/api/admin/allocate', {method:'POST', body:JSON.stringify({user_id:values.user_id, amount:Number(values.amount)})});
        toast('筹码已分配');
        break;
      case 'passcode':
        await request('/api/admin/passcode', {method:'POST', body:JSON.stringify({user_id:values.user_id, passcode:values.passcode})});
        toast('成员口令已更新');
        break;
      case 'table':
        await request('/api/admin/tables', {method:'POST', body:JSON.stringify({name:values.name, small_blind:Number(values.small_blind), big_blind:Number(values.big_blind)})});
        toast('牌桌已创建');
        break;
    }
    await load();
  } catch (error) { toast(error.message, true); }
});

root.addEventListener('click', async event => {
  const button = event.target.closest('[data-action]');
  if (!button) return;
  try {
    if (button.dataset.action === 'admin-logout') {
      await request('/api/admin/logout', {method:'POST', body:'{}'});
      loginView();
    } else if (button.dataset.action === 'remove-member') {
      const id = button.dataset.id;
      const amount = Number(button.dataset.amount) || 0;
      if (!confirm(`确认移除成员「${button.dataset.name}」（@${id}）？\n其账户上的 ${fmt(amount)} 筹码将回收进团队筹码池，操作不可撤销。`)) return;
      await request(`/api/admin/members/${encodeURIComponent(id)}`, {method:'DELETE'});
      toast('成员已移除');
      await load();
    } else if (button.dataset.action === 'remove-table') {
      const seated = Number(button.dataset.seated) || 0;
      const refund = seated ? `\n桌上 ${seated} 名成员的筹码会先退回各自账户。` : '';
      if (!confirm(`确认删除牌桌「${button.dataset.name}」？${refund}\n删除后不可恢复。`)) return;
      await request(`/api/admin/tables/${encodeURIComponent(button.dataset.id)}`, {method:'DELETE'});
      toast('牌桌已删除');
      await load();
    }
  } catch (error) { toast(error.message, true); }
});

load();
