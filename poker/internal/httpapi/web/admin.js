const root = document.querySelector('#adminApp');
const toastEl = document.querySelector('#toast');
let state = null;

const fmt = value => new Intl.NumberFormat('zh-CN').format(value || 0);
const esc = value => String(value ?? '').replace(/[&<>'"]/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;',"'":'&#39;','"':'&quot;'}[c]));
const memberOptions = () => state.members.map(m => `<option value="${esc(m.id)}">${esc(m.name)}</option>`).join('');

function toast(message, error = false) {
  toastEl.textContent = message;
  toastEl.className = `show ${error ? 'error' : ''}`;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => toastEl.className = '', 2600);
}

async function request(path, options = {}) {
  const response = await fetch(path, {credentials:'same-origin', ...options, headers:{'Content-Type':'application/json', ...(options.headers || {})}});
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
    <div class="brand login-brand"><span class="brand-mark">A♠</span><div><h1>额度控制台</h1><p>与普通成员牌桌完全分离</p></div></div>
    <h2>管理员登录</h2><p>管理真实 One API 额度前需要重新验证。</p>
    <form class="form-stack" data-form="admin-login"><label for="adminSecret">管理员口令</label><input id="adminSecret" name="secret" type="password" autocomplete="current-password" required><button class="btn primary">进入控制台</button></form>
    <a class="back-link" href="/">返回普通成员牌桌</a>
  </section></main>`;
}

function render() {
  const pool = state.pool;
  const allocated = pool.total - pool.reserve - pool.issued;
  const orders = Object.values(state.redemptions || {}).sort((a,b) => new Date(b.created_at) - new Date(a.created_at));
  const tables = Object.values(state.tables || {});
  const ledger = (state.ledger || []).slice(-30).reverse();
  root.innerHTML = `<div class="admin-shell">
    <header class="admin-topbar"><div class="brand"><span class="brand-mark">A♠</span><div><h1>额度控制台</h1><p>企业 Token 池与 One API 发放</p></div></div><div class="admin-actions"><a href="/">普通成员牌桌</a><button class="btn subtle" data-action="admin-logout">退出管理</button></div></header>
    <section class="admin-metrics" aria-label="额度池状态"><div><span>团队总池</span><strong>${fmt(pool.total)}</strong></div><div><span>尚未分配</span><strong>${fmt(pool.reserve)}</strong></div><div><span>成员与牌桌</span><strong>${fmt(allocated)}</strong></div><div><span>已发放 One API</span><strong>${fmt(pool.issued)}</strong></div></section>
    <main class="admin-workspace">
      <section class="admin-panel members-panel"><div class="panel-heading"><div><h2>团队成员</h2><p>分配额度、绑定真实账户与设置登录口令</p></div><form class="inline-form" data-form="member"><input name="name" maxlength="30" placeholder="成员名称" required><button class="btn">添加成员</button></form></div>
        <div class="admin-table"><div class="admin-row table-head"><span>成员</span><span>待发额度</span><span>One API 用户</span></div>${state.members.map(m => `<div class="admin-row"><strong>${esc(m.name)}</strong><span>${fmt(m.available)}</span><span>${m.one_api_user_id ? `#${m.one_api_user_id}` : '未绑定'}</span></div>`).join('')}</div>
        <div class="operation-grid">
          <form class="form-stack" data-form="allocate"><h3>从储备分配</h3><select name="user_id">${memberOptions()}</select><input name="amount" type="number" min="1" max="${pool.reserve}" placeholder="额度" required><button class="btn primary">确认分配</button></form>
          <form class="form-stack" data-form="bind"><h3>绑定 One API</h3><select name="user_id">${memberOptions()}</select><input name="one_api_user_id" type="number" min="1" placeholder="One API 用户 ID" required><button class="btn">验证并绑定</button></form>
          <form class="form-stack" data-form="passcode"><h3>成员登录口令</h3><select name="user_id">${memberOptions()}</select><input name="passcode" type="password" minlength="8" placeholder="至少 8 个字符" required><button class="btn">更新口令</button></form>
        </div>
      </section>
      <section class="admin-panel"><div class="panel-heading"><div><h2>牌桌</h2><p>所有牌桌共享同一个守恒额度池</p></div></div><div class="compact-list">${tables.map(t => `<div><strong>${esc(t.name)}</strong><span>${fmt(t.small_blind)} / ${fmt(t.big_blind)} · ${t.stage}</span></div>`).join('')}</div>
        <form class="inline-form table-form" data-form="table"><input name="name" maxlength="30" placeholder="牌桌名称" required><input name="small_blind" type="number" min="1" placeholder="小盲" required><input name="big_blind" type="number" min="2" placeholder="大盲" required><button class="btn">创建牌桌</button></form>
      </section>
      <section class="admin-panel"><div class="panel-heading"><div><h2>兑换订单</h2><p>网络结果不明确的订单必须人工核对 One API 日志</p></div></div><div class="compact-list">${orders.length ? orders.map(o => `<div><strong>${esc(o.user_id)} · ${fmt(o.amount)}</strong><span class="status ${esc(o.status)}">${esc(o.status)}</span>${o.status === 'needs_review' ? `<span class="resolution"><button class="btn subtle" data-action="resolve" data-id="${esc(o.id)}" data-resolution="issued">确认已发</button><button class="btn subtle danger" data-action="resolve" data-id="${esc(o.id)}" data-resolution="refund">退回余额</button></span>` : ''}</div>`).join('') : '<p class="hint">暂无兑换订单。</p>'}</div></section>
      <section class="admin-panel ledger-panel"><div class="panel-heading"><div><h2>审计流水</h2><p>最近 30 条额度变更</p></div></div><div class="ledger-list">${ledger.map(e => `<div><time>${new Date(e.at).toLocaleString('zh-CN')}</time><span>${esc(e.kind)}</span><strong>${e.amount ? fmt(e.amount) : '—'}</strong><small>${esc(e.from)} → ${esc(e.to)}</small></div>`).join('')}</div></section>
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
        await request('/api/admin/members', {method:'POST', body:JSON.stringify({name:values.name})});
        toast('成员已添加');
        break;
      case 'allocate':
        await request('/api/admin/allocate', {method:'POST', body:JSON.stringify({user_id:values.user_id, amount:Number(values.amount)})});
        toast('额度已分配');
        break;
      case 'bind':
        await request('/api/admin/bind-one-api', {method:'POST', body:JSON.stringify({user_id:values.user_id, one_api_user_id:Number(values.one_api_user_id)})});
        toast('One API 用户已验证并绑定');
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
    } else if (button.dataset.action === 'resolve') {
      await request(`/api/admin/redemptions/${encodeURIComponent(button.dataset.id)}/resolve`, {method:'POST', body:JSON.stringify({resolution:button.dataset.resolution})});
      toast('异常订单已处理');
      await load();
    }
  } catch (error) { toast(error.message, true); }
});

load();
